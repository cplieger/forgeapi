package creds

import (
	"errors"
	"net/http"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// verdict is what an issuer's answer to a refresh settles.
type verdict int

const (
	// verdictOpen settles nothing: the request was not sent, was refused before
	// anything was issued, or its answer was lost. The next refresh sends the
	// same token and learns whether it still counts.
	verdictOpen verdict = iota
	// verdictRotated answered a new pair.
	verdictRotated
	// verdictRefused answered the refresh token dead.
	verdictRefused
)

// The texts a refresh that did not rotate answers, none quoting the issuer.
const (
	textLost      = "the answer to the refresh was lost"
	textThrottled = "the refresh was throttled"
	textUnusable  = "the issuer answered the refresh with no credential this library can use"
	textRefused   = "the issuer refused the refresh token"
	textUnsent    = "the refresh was not sent"
)

// refreshed is how one refresh ended: the verdict, the new record of a
// verdictRotated, the error of any other, and the status and failure text for
// its log line. unsent is a request that never left.
type refreshed struct {
	err     error
	failure string
	next    Record
	verdict verdict
	status  int
	unsent  bool
}

// judge reads the answer to rec's refresh in order; the first rule that holds
// decides. now is the instant the answer arrived.
func (i *issuer) judge(rec *Record, resp *transport.Response, err error, now time.Time) refreshed {
	fe, _ := errors.AsType[*transport.Failure](err)
	switch {
	case err == nil:
	case fe == nil || fe.Dispatch == transport.DispatchPossible:
		return i.open(forgeapi.CodeUnreachable, codes.KindTransient, heard{}, textLost, 0)
	case fe.Dispatch == transport.DispatchUnsent:
		return refreshed{err: sourced(fe), failure: textUnsent, unsent: true}
	}
	h, body := answerOf(limits.Product(i.family), resp, fe)
	return i.answered(rec, h, body, now)
}

// answered judges an answer whose status line was read. A body the bounded
// decode refuses, or none, leaves the zero answer: no pair and no member.
func (i *issuer) answered(rec *Record, h heard, body []byte, now time.Time) refreshed {
	wait := waitOf(&h.reading, now)
	a := wholeAnswer[tokenAnswer](body)
	success := h.status >= 200 && h.status < 300
	switch {
	case a.Error != nil && a.AccessToken == nil && i.refusedGrant(h.status, *a.Error):
		return refreshed{
			verdict: verdictRefused, status: h.status, failure: textRefused,
			err: i.failure(forgeapi.CodeReconnectRequired, codes.KindUnauthorized, h, textRefused, 0),
		}
	case success && a.Error == nil && a.rotates() && a.storable():
		return refreshed{verdict: verdictRotated, next: successor(rec, &a, now), status: h.status}
	case h.reading.Limited:
		return i.open("", codes.KindRateLimited, h, textThrottled, wait)
	case a.Error != nil:
		return i.open(forgeapi.CodeValidation, codes.KindUpstream, h, memberText(*a.Error), 0)
	case success:
		return i.open(forgeapi.CodeValidation, codes.KindUpstream, h, textUnusable, 0)
	}
	return i.open("", codes.KindTransient, h, textServerFailure, 0)
}

// open is a refresh that settled nothing.
func (i *issuer) open(code string, kind codes.Kind, h heard, text string, wait time.Duration) refreshed {
	return refreshed{status: h.status, failure: text, err: i.failure(code, kind, h, text, wait)}
}

// refusedGrant reports an answer saying the refresh token is dead: RFC 6749
// section 5.2's invalid_grant at 400, or GitHub's bad_refresh_token, which it
// answers inside a 200.
func (i *issuer) refusedGrant(status int, member string) bool {
	return status == http.StatusBadRequest && member == errInvalidGrant ||
		i.family == forgeapi.FamilyGitHub && status == http.StatusOK && member == errBadRefreshToken
}

// failure is a refusal the refresh itself answers: Source true, h the
// issuer's answer, the zero heard where none was read, and the wait where one
// was stated.
func (i *issuer) failure(code string, kind codes.Kind, h heard, text string, wait time.Duration) error {
	return link.ErrorOf(h.on(&transport.Failure{
		Op: refreshOp, Code: code, Family: transport.Product(i.family), Source: true,
		Kind: kind, Retryable: transport.Retryable(kind, 0), Message: transport.Own(text), RetryAfter: wait,
	}))
}

// sourced is the exchange's own failure as the refresh answers it, [asSource].
func sourced(fe *transport.Failure) error { return link.ErrorOf(asSource(fe)) }

// asSource is fe as the source answers it: Source true, its status, code,
// figures and the refusal errors.Is reaches kept.
func asSource(fe *transport.Failure) *transport.Failure {
	f := *fe
	f.Source = true
	return &f
}

// answerOf is what an exchange of product p carried: the response where one
// came back, its body nil where it was not read whole, and else the failure's
// status and figures alone.
func answerOf(p limits.Product, resp *transport.Response, fe *transport.Failure) (h heard, body []byte) {
	switch {
	case resp != nil:
		r, pool := limits.Read(p, resp.Status, resp.Header, resp.Body)
		return heard{reading: r, pool: transport.Own(limits.Constant(p, pool)), status: resp.Status}, resp.Body
	case fe != nil:
		return heard{reading: fe.Reading, pool: fe.Pool, status: fe.Status}, nil
	}
	return heard{}, nil
}

// heard is the answer to a source's own request as its refusal reports it:
// the status and the budget figures, read as the transport reads a failure's.
// The zero heard is no answer, and leaves a refusal no status or figures.
type heard struct {
	pool    transport.Quoted
	reading limits.Reading
	status  int
}

// on gives f h's status and figures.
func (h *heard) on(f *transport.Failure) *transport.Failure {
	if h.status == 0 {
		return f
	}
	f.Status, f.Reading, f.Remaining, f.Reset = h.status, h.reading, h.reading.Remaining, limits.ResetAt(h.reading.Reset)
	f.Pool, f.Secondary = h.pool, f.Kind == codes.KindRateLimited && h.reading.Secondary
	return f
}

// waitOf is the hold a limited answer states, as the governor holds its pool
// for it: its Retry-After, else the reset of a pool stated empty. A
// Retry-After on an answer the family does not read as limited holds
// nothing, so it is no wait.
func waitOf(r *limits.Reading, now time.Time) time.Duration {
	switch {
	case !r.Limited:
		return 0
	case r.RetryAfter > 0:
		return r.RetryAfter
	case r.Known && r.Remaining <= 0 && r.Reset > 0:
		return max(limits.ResetAt(r.Reset).Sub(now), 0)
	}
	return 0
}

// wholeAnswer is an issuer's answer, or the zero answer where any part of body does
// not fit: half an answer settles nothing.
func wholeAnswer[T any](body []byte) T {
	var a, none T
	if err := transport.Decode(&transport.Row{}, body, &a); err != nil {
		return none
	}
	return a
}
