package creds

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

const (
	// The device grant's answers, RFC 8628 section 3.5.
	errPending      = "authorization_pending"
	errSlowDown     = "slow_down"
	errAccessDenied = "access_denied"
	errExpiredToken = "expired_token"

	deviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"
	startOp         = "StartDeviceGrant"
	pollOp          = "Poll"

	// defaultInterval is the interval of a device-code answer that states
	// none, RFC 8628 section 3.2.
	defaultInterval = 5 * time.Second
	// slowDownStep is how far slow_down widens the interval, RFC 8628
	// section 3.5.
	slowDownStep = 5 * time.Second
)

// The texts a grant answers, none quoting the issuer.
const (
	textNoDeviceGrant   = "the family has no device grant"
	textGrantPlaintext  = "a device grant is sent over https only"
	textOtherFamily     = "the connection names another family than the grant"
	textUnshownPage     = "the issuer answered a verification page this library does not show"
	textNoDeviceCodes   = "the issuer answered no device codes"
	textGrantExpired    = "the device codes expired before the grant was approved"
	textGrantClosed     = "the consumer ended the grant before it was approved"
	textGrantDeclined   = "the person declined the grant"
	textGrantConsumed   = "the grant's credential was handed out by an earlier poll"
	textTokenless       = "the issuer answered a success that carries no token this library can read"
	textPollLost        = "the poll's answer was lost"
	textIssuerLimited   = "the issuer answered a rate limit"
	textServerFailure   = "the issuer answered a timeout or a server failure"
	textNoAnswer        = "the issuer answered nothing this library reads"
	textUndocumentedErr = "the issuer answered an error member no OAuth document defines"
)

// documentedMembers are the error members RFC 6749 section 5.2, RFC 8628
// section 3.5 and the two products' OAuth pages define, each with the text a
// refusal names it by. No other member is named: the member is the issuer's
// text, and an issuer can echo the device code it was sent.
var documentedMembers = map[string]string{
	"invalid_request":              "the issuer answered invalid_request",
	"invalid_client":               "the issuer answered invalid_client",
	"invalid_grant":                "the issuer answered invalid_grant",
	"unauthorized_client":          "the issuer answered unauthorized_client",
	"unsupported_grant_type":       "the issuer answered unsupported_grant_type",
	"invalid_scope":                "the issuer answered invalid_scope",
	"server_error":                 "the issuer answered server_error",
	"temporarily_unavailable":      "the issuer answered temporarily_unavailable",
	"authorization_pending":        "the issuer answered authorization_pending",
	"slow_down":                    "the issuer answered slow_down",
	"access_denied":                "the issuer answered access_denied",
	"expired_token":                "the issuer answered expired_token",
	"bad_refresh_token":            "the issuer answered bad_refresh_token",
	"incorrect_client_credentials": "the issuer answered incorrect_client_credentials",
	"incorrect_device_code":        "the issuer answered incorrect_device_code",
	"device_flow_disabled":         "the issuer answered device_flow_disabled",
	"unsupported_token_type":       "the issuer answered unsupported_token_type",
}

// deviceEndpoints are where a family's issuer answers device codes, and the
// verification page it sends the person to, as paths under the web base.
type deviceEndpoints struct{ codes, page string }

func deviceEndpointsOf(family forgeapi.Family) (deviceEndpoints, bool) {
	switch family {
	case forgeapi.FamilyGitHub:
		return deviceEndpoints{codes: "/login/device/code", page: "/login/device"}, true
	case forgeapi.FamilyGitLab:
		return deviceEndpoints{codes: "/oauth/authorize_device", page: "/oauth/device"}, true
	}
	return deviceEndpoints{}, false
}

// GrantRequest is what a device grant asks for: the consumer's own OAuth
// application, which the record the grant answers names, and its scopes.
type GrantRequest struct {
	ClientID string
	Scopes   []string
}

// DeviceGrant is one OAuth device grant in progress (RFC 8628). Its device
// code is a bearer secret for the grant's whole life and never leaves it;
// every value that decides when a poll may be sent is the grant's own, and
// the accessors answer copies for display. Poll and Close may be called from
// any goroutine.
type DeviceGrant struct {
	g      *grant
	events *Events
}

// grantState is how far a grant got; the zero value is a pending grant.
type grantState int

const (
	_ grantState = iota
	grantConsumed
	grantEnded
)

type grant struct {
	expires    time.Time
	last       time.Time // the latest send's instant, the start's first
	hold       time.Time // no poll before it: a throttle's stated wait
	ended      error
	core       *transport.Conn
	done       chan struct{} // closed when Close begins
	deviceCode masked.Secret
	clientID   string
	web        string
	tokenPath  string
	userCode   string
	page       string
	complete   string
	interval   time.Duration
	shown      atomic.Int64 // interval's display copy, written under mu
	atRest     DestinationDigest
	family     forgeapi.Family
	state      grantState
	closing    sync.Once
	// mu is held by a poll's check and its send together, so no two sends
	// come closer than the interval; Close waits on it only for a send.
	mu sync.Mutex
}

// codesAnswer is a device-code endpoint's answer, RFC 8628 section 3.2.
type codesAnswer struct {
	ExpiresIn               *int64         `json:"expires_in"`
	Interval                *int64         `json:"interval"`
	DeviceCode              *decodedSecret `json:"device_code"`
	Error                   *string        `json:"error"`
	UserCode                string         `json:"user_code"`
	VerificationURI         string         `json:"verification_uri"`
	VerificationURIComplete string         `json:"verification_uri_complete"`
}

// issued reports whether a carries every member RFC 8628 section 3.2
// requires, the interval aside, which defaults.
func (a *codesAnswer) issued() bool {
	return a.Error == nil && a.DeviceCode != nil && !a.DeviceCode.IsZero() &&
		a.UserCode != "" && a.VerificationURI != "" && a.ExpiresIn != nil && *a.ExpiresIn > 0
}

// pollAnswer is a token endpoint's answer to a poll: a token, or an error
// member with slow_down's interval.
type pollAnswer struct {
	Interval *int64 `json:"interval"`
	tokenAnswer
}

// StartDeviceGrant asks conn's web base for device codes and answers the grant
// to show and poll. It refuses, sending nothing, the Gitea family, a
// connection of another family or with Credential or Anonymous, a web base
// that is not https whatever opts allow ([forgeapi.CodePlaintextRefused]) and
// what [forgeapi.DestinationOf] refuses; an answered verification page other
// than the family's own under the web base is [forgeapi.CodeGrantUnsupported].
//
//nolint:gocritic // hugeParam: the connection by value is the published signature's own parameter
func StartDeviceGrant(ctx context.Context, conn forgeapi.Connection, family forgeapi.Family, req GrantRequest, opts ...forgeapi.Option) (*DeviceGrant, error) {
	ends, ok := deviceEndpointsOf(family)
	if !ok {
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textNoDeviceGrant))
	}
	switch conn.Family {
	case forgeapi.FamilyUnknown:
		conn.Family = family
	case family:
	default:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, textOtherFamily))
	}
	core, d, err := formCore(&conn, opts, textGrantPlaintext)
	if err != nil {
		return nil, err
	}
	atRest, err := DigestDestination(conn, opts...)
	if err != nil {
		core.Close()
		return nil, err
	}
	var b observe.Batch
	defer b.Deliver()
	g, err := start(observe.With(ctx, &b), &b, core, &ends, d.Web(), family, &req)
	if err != nil {
		core.Close()
		return nil, err
	}
	path, _ := tokenPath(family)
	g.web, g.atRest, g.tokenPath, g.clientID = d.Web(), atRest, path, req.ClientID
	return &DeviceGrant{g: g}, nil
}

// start sends the device-code request and reads its answer into a pending
// grant, refusing an answer that issued no codes or names another page.
func start(ctx context.Context, b *observe.Batch, core *transport.Conn, ends *deviceEndpoints, instance string, family forgeapi.Family, req *GrantRequest) (*grant, error) {
	form := url.Values{formClientID: {req.ClientID}}
	if len(req.Scopes) > 0 {
		form.Set("scope", strings.Join(req.Scopes, " "))
	}
	resp, err := core.Do(transport.Call(ctx, startOp), &transport.Request{
		Op: startOp, Method: http.MethodPost, Path: ends.codes, Form: form,
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoCredential: true, NoRedirect: true,
	})
	fe, _ := errors.AsType[*transport.Failure](err)
	if err != nil && fe == nil {
		return nil, err
	}
	status, header, body := answerOf(resp, fe)
	if err != nil && status == 0 {
		return nil, sourced(fe)
	}
	now := time.Now()
	var a codesAnswer
	_ = transport.Decode(&transport.Row{}, body, &a)
	if err != nil || status < 200 || status >= 300 || !a.issued() {
		return nil, refusedAnswer(startOp, family, status, header, body, a.Error, now, textNoDeviceCodes)
	}
	if !onPage(core, a.VerificationURI, ends.page) {
		logger := core.Logger()
		b.Add(func() {
			logger.Log(context.Background(), slog.LevelWarn, "forgeapi device grant refused",
				"family", family.String(), "instance", instance, "failure", textUnshownPage)
		})
		return nil, grantFailure(startOp, family, forgeapi.CodeGrantUnsupported, codes.KindUnsupported, status, textUnshownPage, 0, false)
	}
	interval := defaultInterval
	if a.Interval != nil && *a.Interval > 0 {
		interval = seconds(*a.Interval)
	}
	g := &grant{
		core: core, done: make(chan struct{}), deviceCode: a.DeviceCode.Secret, family: family,
		userCode: a.UserCode, page: a.VerificationURI, expires: now.Add(seconds(*a.ExpiresIn)), last: now,
		complete: completePage(core, a.VerificationURIComplete, ends.page, a.UserCode),
	}
	g.setInterval(interval)
	return g, nil
}

// onPage reports whether raw is page under core's web base: https on its
// origin, no userinfo, query or fragment, and the path by the one path
// comparison.
func onPage(core *transport.Conn, raw, page string) bool {
	if _, ok := transport.ParseOriginAndPath(raw); !ok {
		return false
	}
	path, ok := core.UnderWeb(raw)
	return ok && path == page
}

// completePage is raw where it is page with exactly one query member,
// user_code equal to userCode (RFC 8628 section 3.3.1), and "" otherwise.
func completePage(core *transport.Conn, raw, page, userCode string) string {
	u, err := url.Parse(raw)
	if raw == "" || err != nil || strings.Contains(raw, "#") {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 1 || len(q["user_code"]) != 1 || q.Get("user_code") != userCode {
		return ""
	}
	bare := *u
	bare.RawQuery, bare.ForceQuery = "", false
	if !onPage(core, bare.String(), page) {
		return ""
	}
	return raw
}

// UserCode is what the person types at VerificationURI.
func (d *DeviceGrant) UserCode() string { return d.g.userCode }

// VerificationURI is the family's verification page under the connection's
// web base, as StartDeviceGrant checked it.
func (d *DeviceGrant) VerificationURI() string { return d.g.page }

// VerificationURIComplete is the verification page with the user code filled
// in, held to VerificationURI's check plus one query member, user_code, equal
// to UserCode; "" where the issuer sent none (GitHub) or one that fails it.
func (d *DeviceGrant) VerificationURIComplete() string { return d.g.complete }

// Expires is when the device codes expire, fixed at StartDeviceGrant.
func (d *DeviceGrant) Expires() time.Time { return d.g.expires }

// Interval is the current polling interval, never shorter than the issuer
// asked for. It never waits for a poll in flight.
func (d *DeviceGrant) Interval() time.Duration { return time.Duration(d.g.shown.Load()) }

// Deferred answers a view of the same grant whose Poll captures its counters
// and log lines into e rather than running them at its return, so a caller
// holding a lock of its own runs them with e.Deliver once it released it. A
// nil e answers a view that runs them at each call's return.
func (d *DeviceGrant) Deferred(e *Events) *DeviceGrant { return &DeviceGrant{g: d.g, events: e} }

// Poll waits for the next poll's instant, never closer than the interval to
// another poll of the grant, then sends one; the wait ends with nothing sent
// at the expiry ([forgeapi.CodeGrantExpired]), at ctx's end or at Close
// ([forgeapi.CodeGrantDenied]). It answers the record and true once, the zero
// record and false while approval is pending, then
// [forgeapi.CodeGrantConsumed]; the record carries the start's destination
// digest and zero Binding and Revision. A terminal OAuth answer ends the grant,
// a throttle or failure leaves it open. Every failure has Source true and the
// status the issuer answered the poll, zero where none was read or sent.
func (d *DeviceGrant) Poll(ctx context.Context) (Record, bool, error) {
	var b observe.Batch
	defer d.deliver(&b)
	return d.g.poll(observe.With(ctx, &b))
}

// Close ends the grant whatever its state and releases its endpoint, sending
// nothing. A Poll waiting for its instant answers CodeGrantDenied at once;
// Close waits only for a poll's exchange in flight, and a record that poll
// won stays its caller's.
func (d *DeviceGrant) Close() { d.g.stop() }

func (d *DeviceGrant) deliver(b *observe.Batch) {
	if d.events != nil {
		d.events.take(b)
		return
	}
	b.Deliver()
}

func (g *grant) poll(ctx context.Context) (Record, bool, error) {
	for {
		g.mu.Lock()
		if err := g.stoppedLocked(); err != nil {
			g.mu.Unlock()
			return Record{}, false, err
		}
		now := time.Now()
		if !now.Before(g.expires) {
			err := g.end(g.refusal(forgeapi.CodeGrantExpired, codes.KindUnauthorized, 0, textGrantExpired, 0, false))
			g.mu.Unlock()
			return Record{}, false, err
		}
		at, due := g.dueLocked()
		if due && !now.Before(at) {
			g.last = now
			rec, won, err := g.send(ctx)
			g.mu.Unlock()
			return rec, won, err
		}
		until := g.expires
		if due {
			until = at
		}
		g.mu.Unlock()
		if err := g.wait(ctx, until.Sub(now)); err != nil {
			return Record{}, false, err
		}
	}
}

// dueLocked is the instant the next poll may be sent, and false where none
// comes before the expiry. The interval is at most 292 years, which no
// time.Time overflows.
func (g *grant) dueLocked() (time.Time, bool) {
	at := g.last.Add(g.interval)
	if g.hold.After(at) {
		at = g.hold
	}
	return at, at.Before(g.expires)
}

// wait sleeps for d, ending early at ctx's end or at Close.
func (g *grant) wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-g.done:
		return g.failure(forgeapi.CodeGrantDenied, codes.KindForbidden, 0, textGrantClosed, 0, false)
	}
}

// stoppedLocked is the answer of a grant no poll may be sent for: consumed,
// ended, or closed, which ends a pending grant.
func (g *grant) stoppedLocked() error {
	switch g.state {
	case grantConsumed:
		return g.failure(forgeapi.CodeGrantConsumed, codes.KindConflict, 0, textGrantConsumed, 0, false)
	case grantEnded:
		return g.ended
	}
	select {
	case <-g.done:
		return g.end(g.refusal(forgeapi.CodeGrantDenied, codes.KindForbidden, 0, textGrantClosed, 0, false))
	default:
		return nil
	}
}

func (g *grant) stop() {
	g.closing.Do(func() { close(g.done) })
	g.mu.Lock()
	defer g.mu.Unlock()
	_ = g.stoppedLocked()
}

// end makes f the grant's last answer and releases its endpoint. A later
// Poll answers f with Status zero, since it sends nothing.
func (g *grant) end(f *transport.Failure) error {
	replay := *f
	replay.Status = 0
	g.state, g.ended = grantEnded, link.ErrorOf(&replay)
	g.core.Close()
	return link.ErrorOf(f)
}

func (g *grant) setInterval(d time.Duration) {
	g.interval = d
	g.shown.Store(int64(d))
}

// send sends one poll and reads its answer, under mu.
func (g *grant) send(ctx context.Context) (Record, bool, error) {
	resp, err := g.core.Do(transport.Call(ctx, pollOp), &transport.Request{
		Op: pollOp, Method: http.MethodPost, Path: g.tokenPath,
		Form:    url.Values{formClientID: {g.clientID}, "device_code": {g.deviceCode.Reveal()}, "grant_type": {deviceGrantType}},
		Secrets: []masked.Secret{g.deviceCode}, Exchange: transport.ExchangeMint, Replay: transport.ReplayNone,
		NoCredential: true, NoRedirect: true,
	})
	now := time.Now()
	fe, _ := errors.AsType[*transport.Failure](err)
	status, header, body := answerOf(resp, fe)
	success := status >= 200 && status < 300
	switch {
	case err != nil && ctx.Err() != nil:
		if success {
			_ = g.end(g.refusal(forgeapi.CodeValidation, codes.KindUpstream, status, textTokenless, 0, false))
		}
		return Record{}, false, ctx.Err()
	case err != nil && success:
		return Record{}, false, g.end(g.refusal(forgeapi.CodeValidation, codes.KindUpstream, status, textTokenless, 0, false))
	case err != nil && status == 0:
		return Record{}, false, g.unanswered(err, fe)
	}
	return g.answered(status, header, body, now)
}

// unanswered is a poll that reached no status. One the network ended by a
// time bound or after it was sent doubles the interval (RFC 8628 section
// 3.5: "clients MUST unilaterally reduce their polling frequency before
// retrying"); a refusal before it left changes nothing.
func (g *grant) unanswered(err error, fe *transport.Failure) error {
	if fe == nil {
		return err
	}
	if fe.TimedOut || fe.Dispatch == transport.DispatchPossible {
		g.setInterval(doubled(g.interval))
	}
	if fe.Dispatch == transport.DispatchPossible {
		return g.failure(forgeapi.CodeUnreachable, codes.KindTransient, 0, textPollLost, 0, true)
	}
	return sourced(fe)
}

// answered reads a poll's answer in order: an error member decides over a
// throttle and a token, so one answer has one outcome.
func (g *grant) answered(status int, header http.Header, body []byte, now time.Time) (Record, bool, error) {
	reading, _ := limits.Read(limits.Product(g.family), status, header, body)
	wait := waitOf(&reading, now)
	var a pollAnswer
	_ = transport.Decode(&transport.Row{}, body, &a)
	switch {
	case a.Error != nil:
		return Record{}, false, g.member(status, *a.Error, a.Interval, wait, now)
	case status >= 200 && status < 300:
		rec, ok := g.granted(&a.tokenAnswer, now)
		if !ok {
			return Record{}, false, g.end(g.refusal(forgeapi.CodeValidation, codes.KindUpstream, status, textTokenless, 0, false))
		}
		g.state = grantConsumed
		g.core.Close()
		return rec, true, nil
	case reading.Limited:
		g.holdFor(now, wait)
		return Record{}, false, g.failure("", codes.KindRateLimited, status, textIssuerLimited, wait, true)
	}
	g.setInterval(doubled(g.interval))
	if transport.Retryable(codes.KindUnknown, status) {
		return Record{}, false, g.failure("", codes.KindTransient, status, textServerFailure, 0, true)
	}
	return Record{}, false, g.failure(forgeapi.CodeValidation, codes.KindUpstream, status, textNoAnswer, 0, true)
}

// member reads an OAuth error member answered at status. Every member but
// authorization_pending and slow_down ends the grant (RFC 8628 section 3.5:
// the client "MUST stop polling").
func (g *grant) member(status int, member string, interval *int64, wait time.Duration, now time.Time) error {
	switch member {
	case errPending:
		g.holdFor(now, wait)
		return nil
	case errSlowDown:
		next := widened(g.interval)
		if interval != nil && *interval > 0 {
			next = max(next, seconds(*interval))
		}
		g.setInterval(next)
		g.holdFor(now, wait)
		return nil
	case errAccessDenied:
		return g.end(g.refusal(forgeapi.CodeGrantDenied, codes.KindForbidden, status, textGrantDeclined, 0, false))
	case errExpiredToken:
		return g.end(g.refusal(forgeapi.CodeGrantExpired, codes.KindUnauthorized, status, textGrantExpired, 0, false))
	}
	return g.end(g.refusal(forgeapi.CodeValidation, codes.KindUpstream, status, memberText(member), 0, false))
}

// holdFor holds the next poll until wait after now, or through the expiry
// where wait reaches it.
func (g *grant) holdFor(now time.Time, wait time.Duration) {
	if wait <= 0 {
		return
	}
	if wait >= g.expires.Sub(now) {
		g.hold = g.expires
		return
	}
	g.hold = now.Add(wait)
}

// granted is the record a winning poll answers, false where a holds no
// bearer token the store keeps: a token_type other than bearer (RFC 6749
// section 7.1: a client "MUST NOT use an access token if it does not
// understand the token type"), a lifetime of neither kind, or a value past
// a stored record's bounds.
func (g *grant) granted(a *tokenAnswer, now time.Time) (Record, bool) {
	if !strings.EqualFold(a.TokenType, "bearer") || a.AccessToken == nil || !validToken([]byte(a.AccessToken.Reveal())) {
		return Record{}, false
	}
	scopes := a.scopes()
	if !storableScopes(scopes) {
		return Record{}, false
	}
	rec := Record{
		Family: g.family, WebBaseURL: g.web, Kind: forgeapi.CredKindStatic, Token: a.AccessToken.Secret,
		Issued: now, IssuerCreated: a.created(), ClientID: g.clientID, Scopes: scopes, Destination: g.atRest,
	}
	switch {
	case a.ExpiresIn == nil:
		if a.RefreshToken != nil || a.RefreshTokenExpiresIn != nil {
			return Record{}, false
		}
	case *a.ExpiresIn > 0 && a.RefreshToken != nil && validToken([]byte(a.RefreshToken.Reveal())) &&
		(a.RefreshTokenExpiresIn == nil || *a.RefreshTokenExpiresIn > 0):
		rec.Kind, rec.Expiry, rec.RefreshToken = forgeapi.CredKindRotatingOAuth, now.Add(seconds(*a.ExpiresIn)), a.RefreshToken.Secret
		if a.RefreshTokenExpiresIn != nil {
			rec.RefreshExpiry = now.Add(seconds(*a.RefreshTokenExpiresIn))
		}
	default:
		return Record{}, false
	}
	return rec, true
}

// storableScopes reports whether scopes are values a stored record holds,
// 4 KiB at most together.
func storableScopes(scopes []string) bool {
	total := 0
	for _, s := range scopes {
		if !validScope(s) {
			return false
		}
		total += len(s)
	}
	return total <= maxScopeBytes
}

func (g *grant) failure(code string, kind codes.Kind, status int, text string, wait time.Duration, retry bool) error {
	return link.ErrorOf(g.refusal(code, kind, status, text, wait, retry))
}

func (g *grant) refusal(code string, kind codes.Kind, status int, text string, wait time.Duration, retry bool) *transport.Failure {
	return grantRefusal(pollOp, g.family, code, kind, status, text, wait, retry)
}

func grantFailure(op string, family forgeapi.Family, code string, kind codes.Kind, status int, text string, wait time.Duration, retry bool) error {
	return link.ErrorOf(grantRefusal(op, family, code, kind, status, text, wait, retry))
}

// grantRefusal is a refusal a grant itself answers: Source true and status,
// the status of the issuer's answer, zero where none was read.
func grantRefusal(op string, family forgeapi.Family, code string, kind codes.Kind, status int, text string, wait time.Duration, retry bool) *transport.Failure {
	return &transport.Failure{
		Op: op, Code: code, Family: transport.Product(family), Status: status, Source: true,
		Kind: kind, Retryable: retry, Message: transport.Own(text), RetryAfter: wait,
	}
}

// refusedAnswer is an answer to a form exchange that is not what op asked
// for: a throttle with its wait, a timeout or server failure worth another
// attempt, the documented error member it named, else generic.
func refusedAnswer(op string, family forgeapi.Family, status int, header http.Header, body []byte, member *string, now time.Time, generic string) error {
	reading, _ := limits.Read(limits.Product(family), status, header, body)
	switch {
	case reading.Limited:
		return grantFailure(op, family, "", codes.KindRateLimited, status, textIssuerLimited, waitOf(&reading, now), true)
	case transport.Retryable(codes.KindUnknown, status):
		return grantFailure(op, family, "", codes.KindTransient, status, textServerFailure, 0, true)
	case member != nil:
		return grantFailure(op, family, forgeapi.CodeValidation, codes.KindUpstream, status, memberText(*member), 0, false)
	}
	return grantFailure(op, family, forgeapi.CodeValidation, codes.KindUpstream, status, generic, 0, false)
}

// memberText names a documented member, and no other.
func memberText(member string) string {
	if text := documentedMembers[member]; text != "" {
		return text
	}
	return textUndocumentedErr
}

// doubled is 2d, saturating at the largest duration.
func doubled(d time.Duration) time.Duration {
	if d > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return 2 * d
}

// widened is d plus slow_down's step, saturating at the largest duration.
func widened(d time.Duration) time.Duration {
	if d > math.MaxInt64-slowDownStep {
		return math.MaxInt64
	}
	return d + slowDownStep
}
