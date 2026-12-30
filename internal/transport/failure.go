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

// verdict is what a failure that reached no status is: its code and kind, one
// sentence for a person, and one word for a log line.
type verdict struct {
	code, why, word string
	kind            codes.Kind
}

// failureOf classifies a failure that reached no status by what another attempt
// can change, and says why as [httpclient.Describe] and [httpclient.CauseWord]
// do. A proxy's own failure is its [proxyFailures] entry. A TLS verdict
// ([httpclient.CauseTLS]: a certificate, a fatal alert or a plain-HTTP answer)
// and an address check's refusal need a changed connection; everything else the
// network did may pass on its own.
func failureOf(err error) verdict {
	if pe, ok := errors.AsType[*ssrf.ProxyError](err); ok {
		return proxyFailureOf(pe, err)
	}
	v := verdict{codes.Unreachable, httpclient.Describe(err), httpclient.CauseWord(err), codes.KindTransient}
	if httpclient.CauseOf(err) == httpclient.CauseTLS {
		v.code, v.kind = codes.TLSRefused, codes.KindUpstream
	} else if se, ok := errors.AsType[*ssrf.Error](err); ok && se.Kind != ssrf.KindDNSFailed {
		v.code, v.kind = "", codes.KindUpstream
		switch se.Kind {
		case ssrf.KindNonPublicIP, ssrf.KindPolicyDenied:
			v.code = codes.PrivateAddressRefused
		case ssrf.KindBadPort:
			v.code = codes.RedirectPortRefused
		default:
		}
	}
	return v
}

// transportError maps a failure that never reached a status, in [failureOf]'s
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
			c.log(ctx, req, ExchangeOf(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
			return fe
		}
		if w := triesOf(ctx).watched(); w != nil && !wrote {
			w.ended.Store(true)
		}
		c.log(ctx, req, ExchangeOf(req), 0, "", "", codes.KindUnknown, nil, started, own(ctxErr.Error()), true)
		return ctxErr
	}
	if refused, ok := errors.AsType[*refusedAttemptError](err); ok {
		fe := c.fail(req.Op, codes.AttemptRefused, codes.KindUnknown, 0, own(textAttemptRefused))
		fe.Refusal = refused.err
		c.log(ctx, req, ExchangeOf(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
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
	v := failureOf(err)
	cause := v.why
	switch {
	case lost:
		cause = "lost the answer from the forge: " + cause
	case v.code == codes.Unreachable:
		cause = "cannot reach the forge: " + cause
	}
	said := own(cause)
	fe := c.fail(req.Op, v.code, v.kind, 0, said)
	fe.TimedOut, fe.Why, fe.Word = timedOut(err), v.why, v.word
	fe.Unsent = unsentCause(err, v.code, wrote)
	if lost {
		outcomeUnknown(fe)
	}
	c.log(ctx, req, ExchangeOf(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, said, true)
	return fe
}

// timedOut reports whether err is an attempt that ended at a time bound of
// its own below HTTP, at the proxy or the forge, as [httpclient.CauseOf] reads it.
func timedOut(err error) bool {
	if pe, ok := errors.AsType[*ssrf.ProxyError](err); ok {
		return pe.Reason == ssrf.ProxyTimeout
	}
	return httpclient.CauseOf(err) == httpclient.CauseTimeout
}

// StatusWhy is one sentence for a person on what status means.
func StatusWhy(status int) string {
	return httpclient.Describe(httpclient.CheckStatus(&http.Response{StatusCode: status}))
}

// proxyFailure is how a proxy's own failure is answered.
type proxyFailure struct {
	code string
	kind codes.Kind
}

// proxyFailures answers each reason ssrf names: the proxy's answer or the proxy
// setting as [codes.ProxyRefused], and what may pass on its own as
// [codes.Unreachable]. A reason missing here is the latter.
var proxyFailures = map[ssrf.ProxyReason]proxyFailure{
	ssrf.ProxyFuncFailed:       {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyInvalidURL:       {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxySchemeRefused:    {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyFixedHostInvalid: {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyTLSFailed:        {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyAuthRequired:     {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyRefused:          {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyBadResponse:      {codes.ProxyRefused, codes.KindUpstream},
	ssrf.ProxyLookupFailed:     {codes.Unreachable, codes.KindTransient},
	ssrf.ProxyDialFailed:       {codes.Unreachable, codes.KindTransient},
	ssrf.ProxyTimeout:          {codes.Unreachable, codes.KindTransient},
	ssrf.ProxyClosed:           {codes.Unreachable, codes.KindTransient},
	ssrf.ProxyUnavailable:      {codes.Unreachable, codes.KindTransient},
}

// proxyFailureOf is pe's [proxyFailures] entry with its words, err the error
// holding it. A proxy TLS handshake that ends with no TLS verdict is the proxy
// hanging up.
func proxyFailureOf(pe *ssrf.ProxyError, err error) verdict {
	if pe.Reason == ssrf.ProxyTLSFailed && httpclient.CauseOf(err) != httpclient.CauseTLS {
		pe = &ssrf.ProxyError{Reason: ssrf.ProxyClosed}
	}
	pf, named := proxyFailures[pe.Reason]
	if !named {
		pf = proxyFailure{codes.Unreachable, codes.KindTransient}
	}
	return verdict{pf.code, httpclient.Describe(pe), httpclient.CauseWord(pe), pf.kind}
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
		switch httpclient.CauseOf(err) {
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
	c.log(ctx, req, ExchangeOf(req), status, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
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
			c.log(ctx, req, ExchangeOf(req), answer.Status, "", "", codes.KindUnknown, nil, started, own(ctxErr.Error()), true)
			return ctxErr
		}
		fe := c.answered(req.Op, codes.OutcomeUnknown, codes.KindTransient, answer, own("the call ended while the answer was read: "+ctxErr.Error()))
		outcomeUnknown(fe)
		fe.Refusal = ctxErr
		c.log(ctx, req, ExchangeOf(req), answer.Status, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
		return fe
	}
	why := httpclient.Describe(err)
	code, kind, cause := "", codes.KindTransient, "lost the answer from the forge: "+why
	if over, tooLarge := errors.AsType[*httpclient.ResponseTooLargeError](err); tooLarge {
		code, kind, cause = codes.ResponseTooLarge, codes.KindUpstream, "response body exceeds "+strconv.FormatInt(over.Limit(), 10)+" bytes"
	}
	said := own(cause)
	fe := c.answered(req.Op, code, kind, answer, said)
	fe.RetryAfter, fe.Why, fe.Word = fe.Reading.RetryAfter, why, httpclient.CauseWord(err)
	switch {
	case mayHaveActed(req, answer.Status):
		outcomeUnknown(fe)
	case code == codes.ResponseTooLarge:
		fe.Retryable = false
	}
	c.log(ctx, req, ExchangeOf(req), answer.Status, fe.Code, fe.DiagID, fe.Kind, nil, started, said, true)
	return fe
}
