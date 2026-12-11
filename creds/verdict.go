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

// verdict is what a refresh exchange did to the claim's pair, read from its
// dispatch and, once answered, its status and body. A throttle never decides
// it: a gateway in front of the issuer can answer 429 after the issuer
// rotated the pair, and resending a rotated refresh token can make an issuer
// that detects reuse revoke the live successor (RFC 9700 section 4.14.2).
type verdict int

const (
	// verdictUnsent left nothing on the wire: the claim is released.
	verdictUnsent verdict = iota + 1
	// verdictDeclined is an RFC 6749 section 5.2 refusal of the request,
	// which issues nothing: the claim is released.
	verdictDeclined
	// verdictRotated answered a successor pair.
	verdictRotated
	// verdictRefused answered the refresh token dead.
	verdictRefused
	// verdictSpent may have been processed with its answer lost.
	verdictSpent
)

// The texts a refresh that did not rotate answers, none quoting the issuer.
const (
	textLost      = "the refresh may have been processed and its answer was lost"
	textThrottled = "the refresh was throttled and may have been processed"
	textOversized = "the issuer's refreshed credential is larger than a stored credential may be"
	textRefused   = "the issuer refused the refresh token"
	textUnsent    = "the refresh was not sent"
)

// declinedMembers are the error members RFC 6749 section 5.2 answers at 400
// for a token request it refused before issuing anything, each with the text
// the refresh answers; at 401 it answers invalid_client alone.
var declinedMembers = map[string]string{
	"invalid_request":        "the issuer answered invalid_request",
	errInvalidClient:         "the issuer answered invalid_client",
	"unauthorized_client":    "the issuer answered unauthorized_client",
	"unsupported_grant_type": "the issuer answered unsupported_grant_type",
	"invalid_scope":          "the issuer answered invalid_scope",
}

// refreshed is how one refresh exchange ended: the verdict, the record the
// custody owes over the claim, the error the source answers where it did not
// rotate, and the answered status and failure text for its outcome line.
type refreshed struct {
	err     error
	failure string
	owed    Record
	verdict verdict
	status  int
}

// judge reads the exchange's answer to claim's refresh in order; the first
// rule that holds decides, so conflicting evidence in one answer has one
// outcome. now is the instant the answer arrived.
func (i *issuer) judge(claim *Record, resp *transport.Response, err error, now time.Time) refreshed {
	fe, _ := errors.AsType[*transport.Failure](err)
	switch {
	case err == nil:
	case fe == nil || fe.Dispatch == transport.DispatchPossible:
		return i.spent(claim, heard{}, textLost, 0)
	case fe.Dispatch == transport.DispatchUnsent:
		r := i.released(claim, verdictUnsent, 0, sourced(fe))
		r.failure = textUnsent
		return r
	}
	h, body := answerOf(limits.Product(i.family), resp, fe)
	return i.answered(claim, h, body, now)
}

// answered judges an answer whose status line was read. A body the bounded
// decode refuses, or none, leaves the zero answer: no pair and no member.
func (i *issuer) answered(claim *Record, h heard, body []byte, now time.Time) refreshed {
	status := h.status
	wait := waitOf(&h.reading, now)
	var a tokenAnswer
	_ = transport.Decode(&transport.Row{}, body, &a)
	success := status >= 200 && status < 300
	switch {
	case a.Error != nil && a.AccessToken != nil:
		return i.spent(claim, h, textLost, wait)
	case a.Error != nil:
		return i.refusal(claim, h, *a.Error, wait)
	case success && a.rotates() && a.oversized():
		return i.spent(claim, h, textOversized, wait)
	case success && a.rotates() && a.storable():
		return refreshed{verdict: verdictRotated, owed: successor(claim, &a, now), status: status}
	case h.reading.Limited:
		return i.spent(claim, h, textThrottled, wait)
	}
	return i.spent(claim, h, textLost, wait)
}

// refusal judges an answer naming an error member and no token.
func (i *issuer) refusal(claim *Record, h heard, member string, wait time.Duration) refreshed {
	switch text := i.declined(h.status, member); {
	case i.refusedGrant(h.status, member):
		r := i.spent(claim, h, textRefused, wait)
		r.verdict, r.owed.Usability = verdictRefused, UsabilityReconnectRequired
		return r
	case text != "":
		r := i.released(claim, verdictDeclined, h.status, i.failure(forgeapi.CodeValidation, codes.KindUpstream, h, text, wait))
		r.failure = text
		return r
	case h.reading.Limited:
		return i.spent(claim, h, textThrottled, wait)
	}
	return i.spent(claim, h, textLost, wait)
}

// released is a verdict that releases the claim, answering err.
func (*issuer) released(claim *Record, v verdict, status int, err error) refreshed {
	owed := *claim
	owed.Usability = UsabilityUnmarked
	return refreshed{verdict: v, owed: owed, status: status, err: err}
}

// refusedGrant reports an answer saying the refresh token is dead: RFC 6749
// section 5.2's invalid_grant at 400, or GitHub's bad_refresh_token, which it
// answers inside a 200.
func (i *issuer) refusedGrant(status int, member string) bool {
	return status == http.StatusBadRequest && member == errInvalidGrant ||
		i.family == forgeapi.FamilyGitHub && status == http.StatusOK && member == errBadRefreshToken
}

// declined answers the text of one of RFC 6749 section 5.2's status and
// member pairs, on a family whose token endpoint answers in that shape, and
// "" for any other answer. GitHub answers its errors at 200, and documents
// none of them as proof a refresh issued nothing, so none of its answers is
// declined.
func (i *issuer) declined(status int, member string) string {
	switch {
	case i.family == forgeapi.FamilyGitHub:
	case status == http.StatusBadRequest:
		return declinedMembers[member]
	case status == http.StatusUnauthorized && member == errInvalidClient:
		return declinedMembers[member]
	}
	return ""
}

// spent is a verdict that marks the claim spent and answers
// CodeReconnectRequired with text and the wait the answer stated.
func (i *issuer) spent(claim *Record, h heard, text string, wait time.Duration) refreshed {
	owed := *claim
	owed.Usability = UsabilitySpent
	return refreshed{
		verdict: verdictSpent, owed: owed, status: h.status, failure: text,
		err: i.failure(forgeapi.CodeReconnectRequired, codes.KindUnauthorized, h, text, wait),
	}
}

// failure is a refusal the refresh itself answers: Source true, h the
// issuer's answer, the zero heard where none was read, and the wait where one
// was stated.
func (i *issuer) failure(code string, kind codes.Kind, h heard, text string, wait time.Duration) error {
	return link.ErrorOf(h.on(&transport.Failure{
		Op: refreshOp, Code: code, Family: transport.Product(i.family), Source: true,
		Kind: kind, Message: transport.Own(text), RetryAfter: wait,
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

// unheard is f as a later call answers it, which sent nothing: no status and
// no figures.
func unheard(held *transport.Failure) transport.Failure {
	f := *held
	f.Status, f.Reading, f.Remaining, f.Reset, f.Pool, f.Secondary = 0, limits.Reading{}, 0, time.Time{}, transport.Quoted{}, false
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
