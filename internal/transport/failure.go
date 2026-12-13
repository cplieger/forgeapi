package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/ssrf/v2"
)

// Retryable is the one rule behind [Failure.Retryable]: another attempt
// may succeed after a transport failure, a throttle or a deferral, and on a
// status httpclient.IsRetryableStatus accepts.
func Retryable(kind codes.Kind, status int) bool {
	switch kind {
	case codes.KindTransient, codes.KindRateLimited, codes.KindDeferred:
		return true
	case codes.KindUnknown, codes.KindUnauthorized, codes.KindForbidden, codes.KindNotFound,
		codes.KindNotMergeable, codes.KindConflict, codes.KindUpstream, codes.KindMoved, codes.KindUnsupported:
	}
	return httpclient.IsRetryableStatus(status)
}

// failureOf classifies a failure that reached no status by what another attempt
// can change, and words it as [reasonOf] does. A proxy's own failure is its
// [proxyFailures] entry. A TLS verdict ([httpclient.CauseTLS]: a certificate, a
// fatal alert or a plain-HTTP answer) and an address check's refusal need a
// changed connection; everything else the network did may pass on its own. A
// refusal's words come from its kind, never its text, which names the host,
// address or port refused.
func failureOf(err error) (code string, kind codes.Kind, reason string) {
	if pe, ok := errors.AsType[*ssrf.ProxyError](err); ok {
		pf := proxyFailureOf(pe, err)
		return pf.code, pf.kind, pf.words
	}
	if httpclient.CauseOf(err) == httpclient.CauseTLS {
		return codes.TLSRefused, codes.KindUpstream, reasonOf(err)
	}
	if se, ok := errors.AsType[*ssrf.Error](err); ok && se.Kind != ssrf.KindDNSFailed {
		switch se.Kind {
		case ssrf.KindNonPublicIP, ssrf.KindPolicyDenied:
			return codes.PrivateAddressRefused, codes.KindUpstream, "the address dialled is outside this connection's address policy"
		case ssrf.KindBadPort:
			return codes.RedirectPortRefused, codes.KindUpstream, "the port dialled is outside this connection's allowlist"
		default:
			return "", codes.KindUpstream, "the address check refused the address dialled"
		}
	}
	return codes.Unreachable, codes.KindTransient, reasonOf(err)
}

// transportError maps a failure that never reached a status, in [failureOf]'s own
// words. The operation's ended context answers its sentinel; a live context's is a
// dial timeout, unreachable. A hook refusal with no previous attempt answers library
// text, its error in Refusal; a *Failure from below the call a copy keeping its code
// and move; a [SourceRefusal] the source's, Source true and its status. A write whose
// latest attempt was written and read no answer, or a mint whose call ended after
// that, is [codes.OutcomeUnknown], the context's error in Refusal where it ended.
func (c *Conn) transportError(ctx context.Context, req *Request, err error, started time.Time) error {
	wrote := triesOf(ctx).lost()
	lost := req.mutates() && wrote
	if ctxErr := ctx.Err(); ctxErr != nil && contextSentinel(err) != nil {
		// A bare sentinel carries no dispatch, which a mint's caller decides by.
		if lost || wrote && req.Exchange == ExchangeMint {
			fe := c.fail(req.Op, codes.OutcomeUnknown, codes.KindTransient, 0, own("the call ended after the request was sent: "+ctxErr.Error()))
			outcomeUnknown(fe)
			fe.Refusal = ctxErr
			c.log(ctx, req, exchange(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
			return fe
		}
		if w := triesOf(ctx).watched(); w != nil && !wrote {
			w.ended.Store(true)
		}
		c.log(ctx, req, exchange(req), 0, "", "", codes.KindUnknown, nil, started, own(ctxErr.Error()), true)
		return ctxErr
	}
	if refused, ok := errors.AsType[*refusedAttemptError](err); ok {
		fe := c.fail(req.Op, codes.AttemptRefused, codes.KindUnknown, 0, own(textAttemptRefused))
		fe.Refusal = refused.err
		c.log(ctx, req, exchange(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
		return fe
	}
	if refusal, ok := errors.AsType[*SourceRefusal](err); ok {
		fe := refusal.Failure
		fe.Op, fe.Refusal = req.Op, refusal.Refusal
		fe.Source = true
		return c.below(ctx, req, &fe, started)
	}
	if below, ok := errors.AsType[*Failure](err); ok {
		fe := *below
		return c.below(ctx, req, &fe, started)
	}
	code, kind, cause := failureOf(err)
	switch {
	case lost:
		cause = "lost the answer from the forge: " + cause
	case code == codes.Unreachable:
		cause = "cannot reach the forge: " + cause
	}
	said := own(cause)
	fe := c.fail(req.Op, code, kind, 0, said)
	fe.TimedOut = timedOut(err)
	fe.Unsent = unsentCause(err, code, wrote)
	if lost {
		outcomeUnknown(fe)
	}
	c.log(ctx, req, exchange(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, said, true)
	return fe
}

// timedOut reports whether err is an attempt that ended at a time bound of
// its own below HTTP, at the proxy or the forge, as [reasonOf] reads it.
func timedOut(err error) bool {
	if pe, ok := errors.AsType[*ssrf.ProxyError](err); ok {
		return pe.Reason == ssrf.ProxyTimeout
	}
	return httpclient.CauseOf(httpclient.LogSafeError(err)) == httpclient.CauseTimeout
}

// reasonOf is why a request or a body read failed below HTTP, in words from a
// closed set: a proxy failure's [proxyFailures] words, the class
// [httpclient.CauseOf] names, else one of namedFailures, else transportFailure.
// A rendering outside the set is never passed on, since a
// reader's or a dialer's own error carries both socket addresses. CauseOf reads
// the reduced error because a *url.Error above a cause that is not a net.Error
// hides that cause's timeout from it.
func reasonOf(err error) string {
	if pe, ok := errors.AsType[*ssrf.ProxyError](err); ok {
		return proxyFailureOf(pe, err).words
	}
	reduced := httpclient.LogSafeError(err)
	switch httpclient.CauseOf(reduced) {
	case httpclient.CauseDNS:
		return "the host name did not resolve"
	case httpclient.CauseRefused:
		return "nothing accepted the connection"
	case httpclient.CauseReset:
		return "the connection was closed or reset"
	case httpclient.CauseTimeout:
		return "the attempt timed out"
	default:
		if class := reduced.Error(); slices.Contains(namedFailures, class) {
			return class
		}
		return transportFailure
	}
}

// namedFailures are the renderings of [httpclient.LogSafeError] that reasonOf
// passes on whole: fixed classes, each naming no operand.
var namedFailures = []string{
	"malformed HTTP response",
	"malformed response header",
	"tls: certificate signed by unknown authority",
	"tls: certificate is not valid for the host",
	"tls: certificate is not valid",
	http.ErrSchemeMismatch.Error(),
}

// transportFailure is reasonOf's words for a failure no named class covers.
const transportFailure = "transport failure"

// proxyFailure is how a proxy's own failure is answered.
type proxyFailure struct {
	code, words string
	kind        codes.Kind
}

// proxyFailures answers each reason ssrf names: the proxy's answer or the proxy
// setting as [codes.ProxyRefused], and what may pass on its own as
// [codes.Unreachable]. A reason missing here is the latter.
var proxyFailures = map[ssrf.ProxyReason]proxyFailure{
	ssrf.ProxyFuncFailed:       {codes.ProxyRefused, "the proxy URL could not be built", codes.KindUpstream},
	ssrf.ProxyInvalidURL:       {codes.ProxyRefused, "the proxy URL is malformed", codes.KindUpstream},
	ssrf.ProxySchemeRefused:    {codes.ProxyRefused, "the proxy URL's scheme is refused", codes.KindUpstream},
	ssrf.ProxyFixedHostInvalid: {codes.ProxyRefused, "a host the proxy is asked for by name is refused", codes.KindUpstream},
	ssrf.ProxyTLSFailed:        {codes.ProxyRefused, "the proxy's TLS handshake failed", codes.KindUpstream},
	ssrf.ProxyAuthRequired:     {codes.ProxyRefused, "the proxy asked for credentials or refused the ones sent", codes.KindUpstream},
	ssrf.ProxyRefused:          {codes.ProxyRefused, "the proxy refused the tunnel", codes.KindUpstream},
	ssrf.ProxyBadResponse:      {codes.ProxyRefused, "the proxy's answer to the tunnel request was malformed", codes.KindUpstream},
	ssrf.ProxyLookupFailed:     {codes.Unreachable, "the proxy's host name did not resolve", codes.KindTransient},
	ssrf.ProxyDialFailed:       {codes.Unreachable, "nothing accepted the connection at the proxy", codes.KindTransient},
	ssrf.ProxyTimeout:          {codes.Unreachable, "the proxy did not answer in time", codes.KindTransient},
	ssrf.ProxyClosed:           {codes.Unreachable, "the proxy closed the connection", codes.KindTransient},
	ssrf.ProxyUnavailable:      {codes.Unreachable, "the proxy could not reach the forge", codes.KindTransient},
}

// proxyFailureOf is pe's [proxyFailures] entry, err the error holding it. A
// proxy TLS handshake that ends with no TLS verdict is the proxy hanging up.
func proxyFailureOf(pe *ssrf.ProxyError, err error) proxyFailure {
	reason := pe.Reason
	if reason == ssrf.ProxyTLSFailed && httpclient.CauseOf(err) != httpclient.CauseTLS {
		reason = ssrf.ProxyClosed
	}
	if pf, named := proxyFailures[reason]; named {
		return pf
	}
	return proxyFailure{codes.Unreachable, transportFailure, codes.KindTransient}
}

// unsentCause reports whether err, classified as code by [failureOf], failed
// before any of the request could reach the instance's HTTP layer, wrote
// whether the attempt's headers were written. A TLS verdict counts even after
// the write, and any failed dial counts, a reset at the dial included; a reset
// after the dial, a proxy that closed the connection and any other failure may
// pass by the next request, so they never count.
func unsentCause(err error, code string, wrote bool) bool {
	if code == codes.TLSRefused {
		return true
	}
	if wrote {
		return false
	}
	if pe, ok := errors.AsType[*ssrf.ProxyError](err); ok {
		switch pe.Reason {
		case ssrf.ProxyLookupFailed, ssrf.ProxyDialFailed, ssrf.ProxyTimeout, ssrf.ProxyUnavailable:
			return true
		default:
			return false
		}
	}
	switch code {
	case codes.PrivateAddressRefused, codes.RedirectPortRefused, "":
		return true
	case codes.Unreachable:
		switch httpclient.CauseOf(httpclient.LogSafeError(err)) {
		case httpclient.CauseDNS, httpclient.CauseRefused, httpclient.CauseTimeout:
			return true
		default:
			op, ok := errors.AsType[*net.OpError](err)
			return ok && op.Op == "dial"
		}
	}
	return false
}

// outcomeUnknown marks fe a write the forge may have acted on, which the
// library never sends again ([codes.OutcomeUnknown]).
func outcomeUnknown(fe *Failure) {
	fe.Code, fe.Kind, fe.Retryable = codes.OutcomeUnknown, codes.KindTransient, false
}

// mayHaveActed reports a write answered status, which can follow an executed
// write unless it is a 4xx the request does not read as its answer, as
// [resultOf] reads an answer whose body was not read.
func mayHaveActed(req *Request, status int) bool {
	return req.mutates() && (status/100 != 4 || slices.Contains(req.Answers, status))
}

// below answers fe, a failure built beneath the call, with the request's
// operation and a diagnostic id where it carries none. Its line logs status 0
// for a source's failure, whose status answers the source's own request: this
// request was not sent.
func (c *Conn) below(ctx context.Context, req *Request, fe *Failure, started time.Time) *Failure {
	if fe.Op == "" {
		fe.Op = req.Op
	}
	if fe.DiagID == "" {
		fe.DiagID = diagID()
	}
	status := fe.Status
	if fe.Source {
		status = 0
	}
	c.log(ctx, req, exchange(req), status, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
	return fe
}

// bodyError maps a response body that could not be read. The instance answered,
// so the failure carries its status and figures, its stated wait included, read
// off answer's header; a body over the bound is the instance's answer and the same
// again next time, so never retryable whatever the status, a body cut short is the
// network's. Either is [codes.OutcomeUnknown] on a write the status may show acted,
// and so is the call's context ending during the read of a mint's answer or of
// such a write's, the context's error in Refusal.
func (c *Conn) bodyError(ctx context.Context, req *Request, answer *Response, err error, started time.Time) error {
	if ctxErr := ctx.Err(); ctxErr != nil && contextSentinel(err) != nil {
		if !mayHaveActed(req, answer.Status) && req.Exchange != ExchangeMint {
			c.log(ctx, req, exchange(req), answer.Status, "", "", codes.KindUnknown, nil, started, own(ctxErr.Error()), true)
			return ctxErr
		}
		fe := c.answered(req.Op, codes.OutcomeUnknown, codes.KindTransient, answer, own("the call ended while the answer was read: "+ctxErr.Error()))
		outcomeUnknown(fe)
		fe.Refusal = ctxErr
		c.log(ctx, req, exchange(req), answer.Status, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
		return fe
	}
	code, kind, cause := "", codes.KindTransient, "lost the answer from the forge: "+reasonOf(err)
	if over, tooLarge := errors.AsType[*httpclient.ResponseTooLargeError](err); tooLarge {
		code, kind, cause = codes.ResponseTooLarge, codes.KindUpstream, "response body exceeds "+strconv.FormatInt(over.Limit(), 10)+" bytes"
	}
	said := own(cause)
	fe := c.answered(req.Op, code, kind, answer, said)
	fe.RetryAfter = fe.Reading.RetryAfter
	switch {
	case mayHaveActed(req, answer.Status):
		outcomeUnknown(fe)
	case code == codes.ResponseTooLarge:
		fe.Retryable = false
	}
	c.log(ctx, req, exchange(req), answer.Status, fe.Code, fe.DiagID, fe.Kind, nil, started, said, true)
	return fe
}
