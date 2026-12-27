package creds

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

const (
	// errBadRefreshToken is GitHub's terminal refresh answer, sent inside a
	// 200.
	errBadRefreshToken = "bad_refresh_token"
	// errInvalidGrant is RFC 6749 section 5.2's terminal answer.
	errInvalidGrant = "invalid_grant"
	// errInvalidClient is RFC 6749 section 5.2's refusal of the client.
	errInvalidClient = "invalid_client"
	// errUnsupportedGrant is RFC 6749 section 5.2's refusal of the grant type.
	errUnsupportedGrant = "unsupported_grant_type"
	// errUnknownApp is GitHub's refusal of a client it does not know, sent
	// inside a 200.
	errUnknownApp = "incorrect_client_credentials"

	refreshGrantType = "refresh_token"
	formRefreshToken = "refresh_token"
	formClientID     = "client_id"
	refreshOp        = "Refresh"

	// lastInstant is the latest instant the file spells, 9999-12-31T23:59:59Z
	// in Unix seconds.
	lastInstant = 253402300799
)

// tokenPath answers the path under the web base where family's issuer
// exchanges a refresh token. The Gitea family has none: its credential is a
// token the consumer supplies.
func tokenPath(family forgeapi.Family) (string, bool) {
	switch family {
	case forgeapi.FamilyGitHub:
		return "/login/oauth/access_token", true
	case forgeapi.FamilyGitLab:
		return "/oauth/token", true
	case forgeapi.FamilyUnknown, forgeapi.FamilyGitea:
	}
	return "", false
}

// issuer is the token endpoint a source refreshes at: a core with no
// credential under the source's own web base, so a stored record never
// chooses where its refresh token goes.
type issuer struct {
	core   *transport.Conn
	path   string
	family forgeapi.Family
}

// newIssuer opens conn's token endpoint under opts. It refuses a family with
// no refresh grant (CodeGrantUnsupported) and what [formCore] refuses.
// Nothing is sent.
func newIssuer(conn *forgeapi.Connection, opts []forgeapi.Option) (*issuer, error) {
	path, ok := tokenPath(conn.Family)
	if !ok {
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textNoGrant))
	}
	core, _, err := formCore(conn, opts, textPlaintext)
	if err != nil {
		return nil, err
	}
	return &issuer{core: core, path: path, family: conn.Family}, nil
}

// formCore opens conn's form endpoint under opts, a core with no credential
// at its web base, and answers the destination it reaches. It refuses a web
// base that is not https (CodePlaintextRefused, plaintext its text) whatever
// opts allow, since every form it sends carries a secret; and what
// [forgeapi.DestinationOf] and [link.Core] refuse. Nothing is sent.
func formCore(conn *forgeapi.Connection, opts []forgeapi.Option, plaintext string) (*transport.Conn, forgeapi.Destination, error) {
	d, err := forgeapi.DestinationOf(*conn, opts...)
	if err != nil {
		return nil, forgeapi.Destination{}, err
	}
	if u, parseErr := url.Parse(d.Web()); parseErr != nil || u.Scheme != "https" {
		return nil, forgeapi.Destination{}, link.ErrorOf(transport.Local(forgeapi.CodePlaintextRefused, plaintext))
	}
	core, err := link.Core(*conn, opts, nil, link.CoreWeb)
	if err != nil {
		return nil, forgeapi.Destination{}, err
	}
	return core, d, nil
}

func (i *issuer) Close() { i.core.Close() }

// refresh sends claim's refresh token once and answers how the exchange
// ended. It runs on a context the caller cannot cancel, bounded by the
// connection's operation deadline: an exchange the issuer processed has
// spent the claim's pair, and its answer is the only copy of the next.
// Observer calls go to ctx's batch.
func (i *issuer) refresh(ctx context.Context, claim *Record) refreshed {
	req := &transport.Request{
		Op: refreshOp, Method: http.MethodPost, Path: i.path,
		Form: url.Values{
			formClientID:     {claim.ClientID},
			"grant_type":     {refreshGrantType},
			formRefreshToken: {claim.RefreshToken.Reveal()},
		},
		Secrets:      []masked.Secret{claim.RefreshToken},
		Exchange:     transport.ExchangeMint,
		Replay:       transport.ReplayNone,
		NoCredential: true,
		NoRedirect:   true,
	}
	resp, err := i.core.Do(transport.Call(context.WithoutCancel(ctx), refreshOp), req)
	return i.judge(claim, resp, err, time.Now())
}

// tokenAnswer is every member of a token endpoint's answer a refresh reads.
// A pointer is nil where the member is absent or null, which the verdict
// tells apart from a stated value.
type tokenAnswer struct {
	ExpiresIn             *int64         `json:"expires_in"`
	RefreshTokenExpiresIn *int64         `json:"refresh_token_expires_in"`
	CreatedAt             *int64         `json:"created_at"`
	AccessToken           *decodedSecret `json:"access_token"`
	RefreshToken          *decodedSecret `json:"refresh_token"`
	Error                 *string        `json:"error"`
	TokenType             string         `json:"token_type"`
	Scope                 string         `json:"scope"`
}

// decodedSecret is a token member, masked as it is decoded so the answer
// never holds its text in clear.
type decodedSecret struct{ masked.Secret }

func (d *decodedSecret) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return err
	}
	d.Secret = masked.NewSecret(text)
	return nil
}

// rotates reports whether a answers a bearer pair with a lifetime: both
// tokens, a positive expiry, and a positive refresh expiry where it states
// one. token_type is required (RFC 6749 section 5.1) and compared without
// case; any other type is not a token this package sends as a bearer.
func (a *tokenAnswer) rotates() bool {
	return transport.EqualASCIIFold(a.TokenType, "bearer") &&
		a.AccessToken != nil && a.RefreshToken != nil &&
		a.ExpiresIn != nil && *a.ExpiresIn > 0 &&
		(a.RefreshTokenExpiresIn == nil || *a.RefreshTokenExpiresIn > 0)
}

// scopes are the granted scopes: GitHub separates them with commas and
// GitLab with spaces.
func (a *tokenAnswer) scopes() []string {
	return strings.FieldsFunc(a.Scope, func(r rune) bool { return r == ',' || r == ' ' })
}

// oversized reports whether a pair [tokenAnswer.rotates] admits passes the
// bounds a stored record is held to: a token over 8192 bytes, or scopes
// over 4 KiB.
func (a *tokenAnswer) oversized() bool {
	total := 0
	for _, s := range a.scopes() {
		total += len(s)
	}
	return len(a.AccessToken.Reveal()) > maxTokenBytes || len(a.RefreshToken.Reveal()) > maxTokenBytes || total > maxScopeBytes
}

// storable reports whether every value of a pair [tokenAnswer.rotates]
// admits is one the file holds.
func (a *tokenAnswer) storable() bool {
	return validToken([]byte(a.AccessToken.Reveal())) && validToken([]byte(a.RefreshToken.Reveal())) &&
		!slices.ContainsFunc(a.scopes(), func(s string) bool { return !validScope(s) })
}

// successor is claim with the pair a answered, received at now. Expiry is
// measured on this process's clock, on which the refresh lead is decided;
// the issuer's own minting instant is kept apart. Scopes stay claim's where
// the answer states none, since a refresh cannot change them.
func successor(claim *Record, a *tokenAnswer, now time.Time) Record {
	next := *claim
	next.Token, next.RefreshToken = a.AccessToken.Secret, a.RefreshToken.Secret
	next.Issued, next.Expiry = now, now.Add(seconds(*a.ExpiresIn))
	next.RefreshExpiry, next.IssuerCreated = time.Time{}, time.Time{}
	if a.RefreshTokenExpiresIn != nil {
		next.RefreshExpiry = now.Add(seconds(*a.RefreshTokenExpiresIn))
	}
	next.IssuerCreated = a.created()
	next.Scopes = slices.Clone(claim.Scopes)
	if scopes := a.scopes(); len(scopes) > 0 {
		next.Scopes = scopes
	}
	next.Usability = UsabilityUnmarked
	return next
}

// created is the issuer's own minting instant, GitLab's created_at, and the
// zero time where the answer states none the file can spell.
func (a *tokenAnswer) created() time.Time {
	if c := a.CreatedAt; c != nil && *c > 0 && *c <= lastInstant {
		return time.Unix(*c, 0).UTC()
	}
	return time.Time{}
}

// seconds is an issuer's count of seconds as a duration, capped where the
// product would overflow one.
func seconds(n int64) time.Duration {
	return time.Duration(min(n, math.MaxInt64/int64(time.Second))) * time.Second
}
