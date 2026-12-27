package creds

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// refreshLead is how long before its expiry a rotating record is due. It is
// a variable so a test can move a record from fresh to due without waiting.
var refreshLead = func() *atomic.Int64 {
	var lead atomic.Int64
	lead.Store(int64(5 * time.Minute))
	return &lead
}()

// refreshRetry is how long a source waits after a refresh that settled
// nothing before it sends another. A test shortens it.
var refreshRetry = func() *atomic.Int64 {
	var retry atomic.Int64
	retry.Store(int64(30 * time.Second))
	return &retry
}()

// goodWait is how long a caller whose token is still good waits for a refresh
// of it. A site that takes the request and stays silent then costs a caller
// this and not the refresh's whole deadline; the refresh itself goes on, since
// giving it up could lose the only copy of the new pair. A test shortens it.
var goodWait = func() *atomic.Int64 {
	var wait atomic.Int64
	wait.Store(int64(3 * time.Second))
	return &wait
}()

// EndReason is why a record reads [forgeapi.CredReconnectRequired]: one
// member per way [Record.Standing] ends a record.
type EndReason int

// The EndReason members.
const (
	// EndNone is the zero value: the record has not ended.
	EndNone EndReason = iota
	// EndExpired is a token past its expiry that nothing can refresh: a
	// static token, or a rotating one with no refresh token or on a family
	// with no refresh grant.
	EndExpired
	// EndCannotRefresh is a record nothing serves: a kind other than static,
	// rotating OAuth or a GitHub App's key, or a rotating record stating no
	// expiry.
	EndCannotRefresh
	// EndGrantLapsed is a due rotating record whose refresh token is past its
	// own expiry.
	EndGrantLapsed
	// EndSpent is a record marked [UsabilitySpent].
	EndSpent
	// EndRefused is a record carrying any other mark: a refresh the issuer
	// refused.
	EndRefused
)

// String returns the member's spelling: "none", "expired", "cannot_refresh",
// "grant_lapsed", "spent" or "refused".
func (r EndReason) String() string {
	names := []string{"none", "expired", "cannot_refresh", "grant_lapsed", "spent", "refused"}
	if r < 0 || int(r) >= len(names) {
		return names[0]
	}
	return names[r]
}

var _ fmt.Stringer = EndReason(0)

// text is the refusal a stored source answers for r, empty for EndNone.
func (r EndReason) text() string {
	switch r {
	case EndExpired:
		return textExpired
	case EndCannotRefresh:
		return textKind
	case EndGrantLapsed:
		return textLapsed
	case EndSpent:
		return textSpent
	case EndRefused:
		return textRefusedGrant
	case EndNone:
	}
	return ""
}

// Standing answers where r sits at now, read on its own: [forgeapi.CredValid],
// [forgeapi.CredRefreshDue], or [forgeapi.CredReconnectRequired] with the
// [EndReason] that ended it, [EndNone] otherwise. It never answers
// [forgeapi.CredRefreshing], which only a source's State knows. A rotating
// record is due within its lead (five minutes, or half its lifetime from Issued where shorter), past expiry too, while a
// refresh can be sent; with no refresh token or grant it is valid until expiry.
func (r *Record) Standing(now time.Time) (forgeapi.CredState, EndReason) {
	switch {
	case r.Usability == UsabilitySpent:
		return forgeapi.CredReconnectRequired, EndSpent
	case r.Usability != UsabilityUnmarked:
		return forgeapi.CredReconnectRequired, EndRefused
	case r.Kind == forgeapi.CredKindStatic && expired(r, now):
		return forgeapi.CredReconnectRequired, EndExpired
	case r.Kind == forgeapi.CredKindStatic, r.Kind == forgeapi.CredKindAppJWT && !r.AppKey.IsZero():
		return forgeapi.CredValid, EndNone
	case r.Kind != forgeapi.CredKindRotatingOAuth || r.Expiry.IsZero():
		return forgeapi.CredReconnectRequired, EndCannotRefresh
	case fresh(r, now):
		return forgeapi.CredValid, EndNone
	}
	if _, ok := tokenPath(r.Family); !ok || r.RefreshToken.IsZero() {
		if expired(r, now) {
			return forgeapi.CredReconnectRequired, EndExpired
		}
		return forgeapi.CredValid, EndNone
	}
	if !r.RefreshExpiry.IsZero() && !now.Before(r.RefreshExpiry) {
		return forgeapi.CredReconnectRequired, EndGrantLapsed
	}
	return forgeapi.CredRefreshDue, EndNone
}

func expired(rec *Record, now time.Time) bool {
	return !rec.Expiry.IsZero() && !now.Before(rec.Expiry)
}

// fresh reports whether rec's token is outside its refresh lead at now: the
// lead, or half the token's lifetime where that is shorter, so a short-lived
// token is not due on arrival.
func fresh(rec *Record, now time.Time) bool {
	lead := time.Duration(refreshLead.Load())
	if life := rec.Expiry.Sub(rec.Issued); life > 0 {
		lead = min(lead, life/2)
	}
	return rec.Expiry.Sub(now) > lead
}
