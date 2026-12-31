package forgewire

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// Check is one forge-specific fact a consumer adds to the account check, built
// from an extension package by the consumer's composition root.
type Check struct {
	// Run answers the fact's value, or nil, nil where it does not apply to this
	// connection. A [RefusedError] is answered as the consumer's own refusal,
	// connection_refused with its reason.
	Run func(ctx context.Context, c *forgeapi.Client, caps Caps) (any, error)
	// Name is the check's name in the check's answer, such as "app_access".
	Name string
}

// CheckAnswer is one non-nil [Check] value, JSON-encoded by forgewire.
type CheckAnswer struct {
	Check string          `json:"check"`
	Value json.RawMessage `json:"value"`
}

// Checked is what a check found, as the consumer receives it in Go.
type Checked struct {
	// Ticket is the sealed ticket the save of the same draft takes back.
	Ticket string
	// Account is the login the credential acts as, a GitHub App's short name
	// for an App.
	Account string
	Checks  []CheckAnswer
	Caps    Caps
}

// TestResult is the check's wire answer. It is built from [Checked] through
// GrantCaps' accessors, because GrantCaps keeps its verdicts unexported and
// encoding it directly would write an empty object.
type TestResult struct {
	// Reach is the probed owner's entry; absent where nothing was probed.
	Reach *SupportEntry `json:"reach,omitempty"`
	// Token is what the forge states about the token itself; absent where it
	// states nothing, as every family but GitLab does.
	Token  *TokenResult `json:"token,omitempty"`
	Ticket string       `json:"test_ticket"`
	// Account is the login the credential acts as, a GitHub App's short name
	// for an App.
	Account    string    `json:"account"`
	Credential TokenKind `json:"credential"`
	Owners     []Owner   `json:"owners"`
	// Grant holds one entry per forgeapi.GrantCapabilities key, in its order.
	Grant []SupportEntry `json:"grant"`
	// Permissions holds one entry per probed permission, in request order.
	Permissions   []SupportEntry `json:"permissions"`
	Checks        []CheckAnswer  `json:"checks"`
	OwnersPartial bool           `json:"owners_partial"`
}

// LogValue renders r with its token as a placeholder and without its
// ticket, so a logged answer carries neither the account's addresses nor
// what a save takes back.
func (r TestResult) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("account", r.Account), slog.Any("reach", r.Reach), slog.Any("owners", r.Owners), slog.Any("grant", r.Grant),
		slog.Any("permissions", r.Permissions), slog.Any("checks", r.Checks),
		slog.String("credential", string(r.Credential)), slog.Bool("owners_partial", r.OwnersPartial),
	}
	if r.Token != nil {
		attrs = append(attrs, slog.Any("token", r.Token))
	}
	return slog.GroupValue(attrs...)
}

// TokenResult is the token's dates and the addresses that used it. LastUsed
// is null for a token never used, Expires, a date such as "2027-01-31", null
// for one that never expires.
type TokenResult struct {
	Created     time.Time  `json:"created_at"`
	LastUsed    *time.Time `json:"last_used_at"`
	Expires     *string    `json:"expires_at"`
	LastUsedIPs Addresses  `json:"last_used_ips"`
}

// tokenResultText is what fmt, and slog for a value of its own, print of a [TokenResult] or
// [Addresses]. Inside another value a JSON log shows them, since the answer to the account's
// owner is made the same way.
const tokenResultText = "[token facts]"

// LogValue renders t as a placeholder.
func (*TokenResult) LogValue() slog.Value { return slog.StringValue(tokenResultText) }

// Format renders t as a placeholder, for every verb.
func (*TokenResult) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, tokenResultText) }

// Addresses are the addresses that used the checked token, the account
// holder's personal data: JSON carries them to the account's own answer.
type Addresses []string

// LogValue renders a as a placeholder.
func (Addresses) LogValue() slog.Value { return slog.StringValue(tokenResultText) }

// Format renders a as a placeholder, for every verb.
func (Addresses) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, tokenResultText) }

// tokenResult answers facts on the wire, nil where the forge stated none.
func tokenResult(facts *forgeapi.TokenFacts) *TokenResult {
	if facts == nil {
		return nil
	}
	t := &TokenResult{Created: facts.Created, LastUsedIPs: Addresses{}}
	if !facts.LastUsed.IsZero() {
		used := facts.LastUsed
		t.LastUsed = &used
	}
	if !facts.Expires.IsZero() {
		day := facts.Expires.UTC().Format(time.DateOnly)
		t.Expires = &day
	}
	for _, a := range facts.LastUsedIPs.Addrs() {
		t.LastUsedIPs = append(t.LastUsedIPs, a.String())
	}
	return t
}

// SupportEntry is one verdict: a grant key, the probed owner's login or a
// permission, with its support and the evidence for it.
type SupportEntry struct {
	Key      string   `json:"key"`
	Support  Support  `json:"support"`
	Evidence Evidence `json:"evidence"`
}

// Check reads what d's credential can do at d's destination and answers it
// with the ticket a save of the same draft takes back. A draft keeping a saved
// secret passes the retained-secret gate first, and a retarget [Config].Authorize,
// nothing sent before them. A refusal is [ErrDraftInvalid], a store failure, the
// gate's, Authorize's, the base's forge error, a [Check]'s own, [ErrConnectionChanged]
// for a kept secret whose connection is gone, or a device sign-in's:
// [ErrDevicePending], [ErrGrantConsumed], [ErrDeviceNotFound], the grant's end, or
// [ErrConnectionChanged], ending it, for another key, destination or row than the start's.
//
// It asks the forge for 45 seconds at most, and leaves one line in the log that
// names the server, and none while it waits for the person to approve a new
// destination.
func (c *Connector) Check(ctx context.Context, caller Caller, d *Draft) (Checked, error) {
	ctx, cancel := context.WithTimeout(ctx, c.within)
	defer cancel()
	ck, err := c.check(ctx, &caller, d)
	if !errors.Is(err, ErrSecretRetarget) {
		c.tested(d, codeOf(err), err == nil)
	}
	return ck, err
}

// tested writes the line of a test: which server it asked, with the one for
// programs where that is another. An address that was refused is not one yet, and
// may be anything a person typed.
func (c *Connector) tested(d *Draft, code string, ok bool) {
	at := []any{"server", "", "ok", ok, "code", code}
	if code != string(codeInvalid) {
		at[1] = serverOf(d.Connection.WebBaseURL)
		if api := serverOf(d.Connection.APIBaseURL); api != "" && api != at[1] {
			at = append(at, "api_server", api)
		}
	}
	c.logger().Info("forgewire.connection.tested", at...)
}

// serverOf is the scheme, the name and the port of an address, and nothing
// where it is none: what else a person typed there stays out of the log.
func serverOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// codeOf is err in one word, empty for none and for one that has no code.
func codeOf(err error) string {
	if _, ok := errors.AsType[*authorityError](err); ok {
		return string(codeForbidden)
	}
	if refused, ok := errors.AsType[*RefusedError](err); ok {
		return refused.Reason
	}
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return cmp.Or(fe.Code, fe.Kind.String())
	}
	if _, ok := errors.AsType[*AccountChangedError](err); ok {
		return string(codeAccountChanged)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return string(codeUnreachable)
	}
	return string(sentinelCode(err))
}

func (c *Connector) check(ctx context.Context, caller *Caller, d *Draft) (Checked, error) {
	if err := c.open(); err != nil {
		return Checked{}, err
	}
	if err := ctx.Err(); err != nil {
		return Checked{}, err
	}
	cand, err := c.candidateOf(caller, d)
	if err != nil {
		return Checked{}, err
	}
	if cand.from == fromStore {
		release, failed := c.keep(ctx, d, &cand)
		if failed != nil {
			c.report(failed)
			return Checked{}, failed
		}
		defer release()
	}
	removals := c.removed.last()
	e, err := c.load(ctx, opCheck, d.Key, cand.target.family)
	if err != nil {
		c.report(err)
		return Checked{}, err
	}
	err = c.retargetGate(ctx, caller, d, &cand.target, &e)
	if err != nil {
		return Checked{}, err
	}
	if cand.from == fromDevice {
		err = c.grantedFor(opCheck, caller, d, &cand, &e)
		if err != nil {
			return Checked{}, err
		}
	}
	ck, account, err := c.read(ctx, opCheck, d, &cand, &e)
	if err != nil {
		c.report(err)
		return Checked{}, err
	}
	t := ticket{
		expected: bindingOf(&e), next: bindingOf(&e), removals: removals, who: cand.who, dest: cand.target.live,
		cred: cand.cred, account: accountDigest(&account), probe: cand.probe, kept: cand.kept,
	}
	if cand.from != fromStore || !cand.target.heldBy(&e.Record) || !accountSaved(&e.Record, &account) {
		t.next = creds.NewBinding()
	}
	if ck.Ticket, err = c.sealTicket(&t); err != nil {
		return Checked{}, err
	}
	return ck, nil
}

// keep brings the kept credential of a check up to date and holds its key, so
// no refresh ends the token the check sends.
func (c *Connector) keep(ctx context.Context, d *Draft, cand *candidate) (release func(), err error) {
	if failed := c.renew(ctx, opCheck, d, cand, nil); failed != nil {
		return nil, failed
	}
	if release, err = c.cfg.Custody.Hold(ctx, d.Key); err != nil {
		return nil, readError(ctx, opCheck, cand.target.family, err)
	}
	return release, nil
}

// read opens a client for d's candidate and reads its caps, then runs the
// consumer's checks on the same client. It answers the account the forge
// named, a GitHub App under its own key. An App has no owners and no
// permissions of its own, since those are its installations', so neither is
// read. A row at the key that holds another account's credential is refused
// before anything else is read, unless d wants the other account.
func (c *Connector) read(ctx context.Context, op string, d *Draft, cand *candidate, e *creds.Entry) (Checked, forgeapi.Account, error) {
	conn := d.Connection
	src, err := c.source(op, d, cand, e)
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	conn.Credential = src
	cl, err := forgeapi.Open(ctx, conn, c.options(d.Reach)...)
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	defer cl.Close()
	account, err := cl.Whoami(ctx)
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	if !d.OtherAccount {
		err = sameAccount(e, cand, &account)
	}
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	caps := Caps{
		OwnersPartial: true, Credential: account.Credential, TokenFacts: account.TokenFacts,
		App: account.Kind == forgeapi.AccountKindApp,
	}
	switch {
	case caps.App && d.Probe != nil:
		return Checked{}, forgeapi.Account{}, errAppProbed
	case !caps.App:
		err = readReach(ctx, cl, d.Probe, &caps)
		if err != nil {
			return Checked{}, forgeapi.Account{}, err
		}
	}
	answers, err := c.runChecks(ctx, cl, &caps)
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	return Checked{Caps: caps, Checks: answers, Account: account.Login}, account, nil
}

// readReach reads the owners the account reaches and what it may do.
func readReach(ctx context.Context, cl *forgeapi.Client, p *Probe, caps *Caps) error {
	page, err := cl.ListOwners(ctx)
	if err != nil {
		return err
	}
	caps.Owners, caps.OwnersPartial = page.Items, page.Partial != nil || page.Next != ""
	if p != nil {
		caps.Probed, caps.Permissions = p.Owner, slices.Clone(p.Needs)
	}
	caps.Grant, err = cl.GrantCaps(ctx, p.options()...)
	return err
}

// sameAccount refuses found, read with cand's credential, where e's row holds
// another account's. Every forge counts its accounts from 1, so a new
// credential at another address has to agree with the saved login too. A row
// whose account was never saved by its number, or whose text is gone, refuses
// nobody.
func sameAccount(e *creds.Entry, cand *candidate, found *forgeapi.Account) error {
	saved, t := &e.Record, &cand.target
	if !e.Present || e.Unopenable || saved.AccountID == 0 {
		return nil
	}
	same := saved.AccountID == found.ID && (saved.Kind == forgeapi.CredKindAppJWT) == (found.Kind == forgeapi.AccountKindApp)
	switch {
	case saved.Family != t.family:
		same = false
	case saved.WebBaseURL == t.web:
		same = same || t.family == forgeapi.FamilyGitLab && found.Kind == forgeapi.AccountKindBot && sameTokenOwner(saved.Account, found.Login)
	case cand.from != fromStore:
		same = same && strings.EqualFold(saved.Account, found.Login)
	}
	if same {
		return nil
	}
	return &AccountChangedError{Saved: saved.Account, Found: found.Login}
}

// sameTokenOwner reports whether a and b are the bot users of two tokens of
// one GitLab group or project, which makes a new user for each token
// (docs.gitlab.com/user/project/settings/project_access_tokens, "Bot users
// for projects").
func sameTokenOwner(a, b string) bool {
	owner := tokenBot.FindString(a)
	return owner != "" && owner == tokenBot.FindString(b)
}

// tokenBot is the login of a group or project access token's bot user, up to
// what GitLab draws for each token.
var tokenBot = regexp.MustCompile(`^(?:group|project)_\d+_bot_`)

// accountSaved reports whether rec names found as the forge does now.
func accountSaved(rec *creds.Record, found *forgeapi.Account) bool {
	return rec.AccountID == found.ID && rec.Account == found.Login
}

// accountDigest is SHA-256 of what a forge says the account is by itself: its
// number and whether it is a GitHub App.
func accountDigest(a *forgeapi.Account) [32]byte {
	h := sha256.New()
	writeField(h, strconv.FormatInt(a.ID, 10))
	writeField(h, strconv.FormatBool(a.Kind == forgeapi.AccountKindApp))
	return [32]byte(h.Sum(nil))
}

// source builds the credential op sends: a device sign-in's granted token, the
// person's token or App, or the saved one as it is saved, a token never
// refreshed, so no refresh of it goes to a new destination.
func (c *Connector) source(op string, d *Draft, cand *candidate, e *creds.Entry) (forgeapi.CredentialSource, error) {
	conn, opts := d.Connection, c.options(d.Reach)
	token := d.Credential.Token
	switch {
	case d.Credential.App != nil:
		key, err := creds.ParseAppKeyPEM(d.Credential.App.Issuer, []byte(d.Credential.App.PEM.Reveal()))
		if err != nil {
			return nil, err
		}
		return appSource(conn, key, opts)
	case cand.granted != nil:
		token = cand.granted.Token
	case cand.from == fromStore:
		if err := c.usable(op, &e.Record); err != nil {
			return nil, err
		}
		if e.Record.Kind == forgeapi.CredKindAppJWT {
			return savedApp(conn, &e.Record, opts)
		}
		token = e.Record.Token
	}
	src, err := forgeapi.NewStaticSource(conn, token, opts...)
	if err != nil {
		return nil, err
	}
	return src, nil
}

// savedApp is the source of rec's App for conn, which a retarget the person
// authorised sends elsewhere than rec was saved for.
func savedApp(conn forgeapi.Connection, rec *creds.Record, opts []forgeapi.Option) (forgeapi.CredentialSource, error) {
	signer, err := x509.ParsePKCS1PrivateKey([]byte(rec.AppKey.Reveal()))
	if err != nil {
		return nil, ErrReconnectRequired
	}
	key, err := creds.NewAppKey(rec.ClientID, signer)
	if err != nil {
		return nil, err
	}
	return appSource(conn, key, opts)
}

func appSource(conn forgeapi.Connection, key *creds.AppKey, opts []forgeapi.Option) (forgeapi.CredentialSource, error) {
	src, err := creds.NewAppJWTSource(conn, key, opts...)
	if err != nil {
		return nil, err
	}
	return src, nil
}

// usable refuses, under op, a saved token that no longer authenticates: a
// record [creds.Record.Standing] reads as ended, or a token past its expiry,
// each logged with its reason.
func (c *Connector) usable(op string, rec *creds.Record) error {
	now := c.now()
	state, end := rec.Standing(now)
	reason := end.String()
	switch {
	case state == forgeapi.CredReconnectRequired:
	case !rec.Expiry.IsZero() && !now.Before(rec.Expiry):
		reason = reasonUnrefreshed
	default:
		return nil
	}
	c.logger().Warn("forgewire.token.refused", "op", op, "family", rec.Family.String(), "reason", reason)
	return &forgeapi.Error{
		Op: op, Code: forgeapi.CodeReconnectRequired, Family: rec.Family, Kind: forgeapi.KindUnauthorized,
		Message: textUnusable,
	}
}

// runChecks runs Config.Checks in order on cl, each over its own copy of
// caps, and answers each non-nil value JSON-encoded.
func (c *Connector) runChecks(ctx context.Context, cl *forgeapi.Client, caps *Caps) ([]CheckAnswer, error) {
	answers := []CheckAnswer{}
	for _, ch := range c.cfg.Checks {
		v, err := ch.Run(ctx, cl, caps.clone())
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("forgewire: check %q answered a value that does not encode: %w", ch.Name, err)
		}
		answers = append(answers, CheckAnswer{Check: ch.Name, Value: raw})
	}
	return answers, nil
}

// Result answers ck as the check's wire answer, every verdict read through
// GrantCaps' accessors: one entry per grant key in
// [forgeapi.GrantCapabilities] order, the probed owner's reach where one
// was probed, and one entry per probed permission in request order.
func (ck *Checked) Result() TestResult {
	g := ck.Caps.Grant
	r := TestResult{
		Ticket: ck.Ticket, Account: ck.Account, Owners: ownersOf(ck.Caps.Owners), Checks: slices.Clone(ck.Checks),
		Credential: enumOf[TokenKind](ck.Caps.Credential.String()), OwnersPartial: ck.Caps.OwnersPartial,
		Grant: []SupportEntry{}, Permissions: []SupportEntry{}, Token: tokenResult(ck.Caps.TokenFacts),
	}
	if ck.Caps.App {
		r.Credential = tokenApp
	}
	if r.Checks == nil {
		r.Checks = []CheckAnswer{}
	}
	for _, k := range forgeapi.GrantCapabilities() {
		r.Grant = append(r.Grant, entryOf(string(k))(g.Support(k)))
	}
	if ck.Caps.Probed != "" {
		e := entryOf(ck.Caps.Probed)(g.Reaches())
		r.Reach = &e
	}
	for _, p := range ck.Caps.Permissions {
		r.Permissions = append(r.Permissions, entryOf(p)(g.Holds(p)))
	}
	return r
}

// entryOf answers the wire entry under key for a verdict.
func entryOf(key string) func(forgeapi.Support, forgeapi.Evidence) SupportEntry {
	return func(s forgeapi.Support, e forgeapi.Evidence) SupportEntry {
		return SupportEntry{Key: key, Support: enumOf[Support](s.String()), Evidence: evidenceOf(e)}
	}
}
