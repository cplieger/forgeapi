package transport

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/ssrf"
)

// Retryable is the one rule behind [Failure.Retryable]: another attempt
// may succeed after a transport failure or a throttle, and on a status
// httpclient.IsRetryableStatus accepts.
func Retryable(kind codes.Kind, status int) bool {
	return kind == codes.KindTransient || kind == codes.KindRateLimited || httpclient.IsRetryableStatus(status)
}

// failureOf classifies a failure that reached no status by what another attempt
// can change. A TLS verdict ([httpclient.CauseTLS]: a certificate, a fatal alert
// or a plain-HTTP answer) and an address-policy refusal need a changed
// connection; everything else the network did may pass on its own.
func failureOf(err error) (code string, kind codes.Kind) {
	if httpclient.CauseOf(err) == httpclient.CauseTLS {
		return codes.TLSRefused, codes.KindUpstream
	}
	if se, ok := errors.AsType[*ssrf.Error](err); ok && se.Kind != ssrf.KindDNSFailed {
		switch se.Kind {
		case ssrf.KindNonPublicIP, ssrf.KindPolicyDenied:
			return codes.PrivateAddressRefused, codes.KindUpstream
		case ssrf.KindBadPort:
			return codes.RedirectPortRefused, codes.KindUpstream
		}
		return "", codes.KindUpstream
	}
	return codes.Unreachable, codes.KindTransient
}

// transportError maps a failure that never reached a status, its text quoted by
// q, the connection's where q is nil ([causeText]). The operation's own context
// having ended is returned unchanged; a live context's sentinel is a dial timeout,
// classified as unreachable so its host is kept. A *Failure from below the call
// (the redirect policy's, a credential source's) keeps its code and move and
// is answered as a copy, since a source's may be a shared sentinel. A hook
// refusal with no previous attempt to answer ([Conn.Do]) is answered first, in
// library text, its error in Refusal. A write whose latest attempt was written
// and read no answer is [codes.OutcomeUnknown], the context's error in Refusal
// where the operation's context ended.
func (c *Conn) transportError(ctx context.Context, req *Request, err error, started time.Time, q *quoter) error {
	q = c.orAmbient(q)
	wrote := triesOf(ctx).lost()
	lost := req.mutates() && wrote
	if ctxErr := ctx.Err(); ctxErr != nil && contextSentinel(err) != nil {
		if lost {
			fe := c.fail(req.Op, codes.OutcomeUnknown, codes.KindTransient, 0, own("the call ended after the write was sent: "+ctxErr.Error()))
			outcomeUnknown(fe)
			fe.Refusal = ctxErr
			c.log(ctx, req, exchange(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
			return fe
		}
		c.log(ctx, req, exchange(req), 0, "", "", codes.KindUnknown, nil, started, own(ctxErr.Error()), true)
		return ctxErr
	}
	if refused, ok := errors.AsType[*refusedAttemptError](err); ok {
		fe := c.fail(req.Op, codes.AttemptRefused, codes.KindUnknown, 0, own("the attempt hook refused this attempt"))
		fe.Refusal = refused.err
		c.log(ctx, req, exchange(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
		return fe
	}
	if refusal, ok := errors.AsType[*SourceRefusal](err); ok {
		fe := refusal.Failure
		fe.Op, fe.Refusal = req.Op, refusal.Refusal
		return c.below(ctx, req, &fe, started)
	}
	if below, ok := errors.AsType[*Failure](err); ok {
		fe := *below
		return c.below(ctx, req, &fe, started)
	}
	code, kind := failureOf(err)
	cause := httpclient.LogSafeError(err).Error()
	switch {
	case lost:
		cause = "lost the answer from " + hostOf(c.urlFor(req), err) + ": " + cause
	case code == codes.Unreachable:
		cause = "cannot reach " + hostOf(c.urlFor(req), err) + ": " + cause
	}
	said := q.quote(cause)
	fe := c.fail(req.Op, code, kind, 0, said)
	fe.Wrote = wrote
	if lost {
		outcomeUnknown(fe)
	}
	c.log(ctx, req, exchange(req), 0, fe.Code, fe.DiagID, fe.Kind, nil, started, said, true)
	return fe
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
// operation and a diagnostic id where it carries none.
func (c *Conn) below(ctx context.Context, req *Request, fe *Failure, started time.Time) *Failure {
	if fe.Op == "" {
		fe.Op = req.Op
	}
	if fe.DiagID == "" {
		fe.DiagID = diagID()
	}
	c.log(ctx, req, exchange(req), fe.Status, fe.Code, fe.DiagID, fe.Kind, nil, started, fe.Message, true)
	return fe
}

// bodyError maps a response body that could not be read. The instance answered,
// so the failure carries its status and figures, its stated wait included, read
// off answer's header; a body over the bound is the instance's answer and the same
// again next time, so never retryable whatever the status, a body cut short is the
// network's. Either is [codes.OutcomeUnknown] on a write the status may show acted.
func (c *Conn) bodyError(ctx context.Context, req *Request, answer *Response, err error, started time.Time) error {
	q := c.quoterOf(answer)
	if ctxErr := ctx.Err(); ctxErr != nil && contextSentinel(err) != nil {
		c.log(ctx, req, exchange(req), answer.Status, "", "", codes.KindUnknown, nil, started, own(ctxErr.Error()), true)
		return ctxErr
	}
	code, kind, cause := codes.ResponseTooLarge, codes.KindUpstream, err.Error()
	if _, tooLarge := errors.AsType[*httpclient.ResponseTooLargeError](err); !tooLarge {
		code, kind, cause = "", codes.KindTransient, "lost the answer from "+hostOf(c.urlFor(req), err)+": "+cause
	}
	said := q.quote(cause)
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

// hostOf is the host a failed request went to: the one net/http names where the
// failure carries a URL, which is the hop that failed, else target's.
func hostOf(target string, err error) string {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		if u, parseErr := url.Parse(ue.URL); parseErr == nil && u.Host != "" {
			return u.Hostname()
		}
	}
	if u, parseErr := url.Parse(target); parseErr == nil {
		return u.Hostname()
	}
	return ""
}
