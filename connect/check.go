package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// Check is one forge-specific fact a consumer adds to the account check, built
// from an extension package by the consumer's composition root.
type Check struct {
	// Run answers the fact's value, or nil, nil where it does not apply to this
	// connection. Its error is answered as the check's own refusal.
	Run func(ctx context.Context, c *forgeapi.Client, caps Caps) (any, error)
	// Name is the check's name in the check's answer, such as "app_access".
	Name string
}

// CheckAnswer is one non-nil [Check] value, JSON-encoded by connect.
type CheckAnswer struct {
	Check string          `json:"check"`
	Value json.RawMessage `json:"value"`
}

// Checked is what a check found, as the consumer receives it in Go.
type Checked struct {
	// Ticket is the sealed ticket the save of the same draft takes back.
	Ticket string
	Checks []CheckAnswer
	Caps   Caps
}

// CheckResult is the check's wire answer. It is built from [Checked] through
// GrantCaps' accessors, because GrantCaps keeps its verdicts unexported and
// encoding it directly would write an empty object.
type CheckResult struct {
	// Reach is the probed owner's entry; absent where nothing was probed.
	Reach *SupportEntry `json:"reach,omitempty"`
	// Token is what the forge states about the token itself; absent where it
	// states nothing, as every family but GitLab does.
	Token      *TokenResult `json:"token,omitempty"`
	Ticket     string       `json:"check_ticket"`
	Credential TokenKind    `json:"credential"`
	Owners     []Owner      `json:"owners"`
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
//
//nolint:gocritic // hugeParam: a value receiver, so a logged CheckResult value renders this way too
func (r CheckResult) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.Any("reach", r.Reach), slog.Any("owners", r.Owners), slog.Any("grant", r.Grant),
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

// tokenResultText is what a rendering of a [TokenResult] or [Addresses]
// prints in fmt and slog.
const tokenResultText = "[token facts]"

// LogValue renders t as a placeholder.
func (*TokenResult) LogValue() slog.Value { return slog.StringValue(tokenResultText) }

// Format renders t as a placeholder, for every verb.
func (*TokenResult) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, tokenResultText) }

// Addresses are the addresses that used the checked token, the account
// holder's personal data: JSON carries them to the account's own answer, and
// fmt and slog print a placeholder.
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
// for an entry moved during a retarget's refresh wait, or a device sign-in's:
// [ErrDevicePending], [ErrGrantConsumed], [ErrDeviceNotFound], the grant's end, or
// [ErrConnectionChanged], ending it, for another key, destination or entry than the start's.
func (c *Connector) Check(ctx context.Context, caller Caller, d *Draft) (Checked, error) {
	if err := c.open(); err != nil {
		return Checked{}, err
	}
	if err := ctx.Err(); err != nil {
		return Checked{}, err
	}
	cand, err := c.candidateOf(&caller, d)
	if err != nil {
		return Checked{}, err
	}
	scope := c.cfg.Store.Scope()
	e, err := c.cfg.Store.LoadSettled(d.Key)
	if err != nil {
		err = readError(opCheck, cand.target.family, err)
		c.report(err)
		return Checked{}, err
	}
	err = c.retargetGate(ctx, &caller, d, &cand.target, &e)
	if err != nil {
		return Checked{}, err
	}
	if cand.from == fromDevice {
		err = c.grantedFor(opCheck, &caller, d, &cand, &e)
		if err != nil {
			return Checked{}, err
		}
	}
	ck, _, err := c.read(ctx, opCheck, d, &cand, &e)
	if err != nil {
		c.report(err)
		return Checked{}, err
	}
	t := ticket{
		expected: expectationOf(e), scope: scope, who: cand.who, dest: cand.target.live,
		cred: cand.cred, grant: cand.target.grant, probe: cand.probe, kept: cand.kept, kind: cand.kind,
	}
	if cand.from == fromStore {
		if t.stored, err = c.storedPrint(d, &e.Record); err != nil {
			return Checked{}, err
		}
		t.kind = e.Record.Kind
	}
	if ck.Ticket, err = c.sealTicket(&t); err != nil {
		return Checked{}, err
	}
	return ck, nil
}

// storedPrint fingerprints the saved secret a kept credential's check read:
// the App key the draft carries, or rec's token.
func (c *Connector) storedPrint(d *Draft, rec *creds.Record) ([32]byte, error) {
	if d.Credential.App != nil {
		return c.appPrint(d.Credential.App)
	}
	return c.tokenPrint(rec.Kind, rec.Token, rec.RefreshToken, rec.ClientID), nil
}

// read opens a client for d's candidate and reads its caps, then runs the
// consumer's checks on the same client. It answers the account the forge
// named, which an App installation, reading no account, leaves zero.
func (c *Connector) read(ctx context.Context, op string, d *Draft, cand *candidate, e *creds.Entry) (Checked, forgeapi.Account, error) {
	conn := d.Connection
	src, err := c.source(op, d, cand, e)
	if errors.Is(err, ErrConnectionBusy) {
		if err = c.awaitRefresh(ctx, op, d.Key, cand.target.family, e); err == nil {
			src, err = c.source(op, d, cand, e)
		}
	}
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	conn.Credential = src
	cl, err := forgeapi.Open(ctx, conn, c.cfg.ClientOptions...)
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	defer cl.Close()
	caps := Caps{OwnersPartial: true, Credential: forgeapi.TokenAppInstallation}
	var account forgeapi.Account
	if cand.kind != forgeapi.CredKindAppInstallation {
		if account, err = cl.Whoami(ctx); err != nil {
			return Checked{}, forgeapi.Account{}, err
		}
		var page forgeapi.Page[forgeapi.Owner]
		if page, err = cl.ListOwners(ctx); err != nil {
			return Checked{}, forgeapi.Account{}, err
		}
		caps.Credential, caps.Owners, caps.TokenFacts = account.Credential, page.Items, account.TokenFacts
		caps.OwnersPartial = page.Partial != nil || page.Next != ""
	}
	if d.Probe != nil {
		caps.Probed, caps.Permissions = d.Probe.Owner, slices.Clone(d.Probe.Needs)
	}
	if caps.Grant, err = cl.GrantCaps(ctx, d.Probe.options()...); err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	answers, err := c.runChecks(ctx, cl, &caps)
	if err != nil {
		return Checked{}, forgeapi.Account{}, err
	}
	return Checked{Caps: caps, Checks: answers}, account, nil
}

// source builds the credential op sends: a device sign-in's granted
// token, the person's token or App key, a kept token through the store
// where the record is saved for this destination, and for a retarget the
// person authorised the saved token as saved, never refreshed, so no
// refresh of it goes to the new destination; [Connector.usable] decides
// whether that token may go.
func (c *Connector) source(op string, d *Draft, cand *candidate, e *creds.Entry) (forgeapi.CredentialSource, error) {
	conn, opts := d.Connection, c.cfg.ClientOptions
	switch {
	case cand.granted != nil:
		src, err := forgeapi.NewStaticSource(conn, cand.granted.Token, opts...)
		if err != nil {
			return nil, err
		}
		return src, nil
	case d.Credential.App != nil:
		a := d.Credential.App
		key, err := creds.NewAppKey(a.Issuer, a.Signer)
		if err != nil {
			return nil, err
		}
		src, err := creds.NewAppSource(conn, key, creds.AppSourceConfig{Installation: a.Installation, Grant: a.Grant}, opts...)
		if err != nil {
			return nil, err
		}
		return src, nil
	case cand.from == fromPerson:
		src, err := forgeapi.NewStaticSource(conn, d.Credential.Token, opts...)
		if err != nil {
			return nil, err
		}
		return src, nil
	case cand.target.heldBy(&e.Record):
		src, err := creds.NewStoredSource(conn, c.cfg.Store, d.Key, e.Record.Binding, opts...)
		if err != nil {
			return nil, err
		}
		return src, nil
	}
	if err := c.usable(op, &e.Record); err != nil {
		return nil, err
	}
	src, err := forgeapi.NewStaticSource(conn, e.Record.Token, opts...)
	if err != nil {
		return nil, err
	}
	return src, nil
}

// awaitRefresh waits for the store's refresh of key to land, which spends a
// claim a writer that has ended left, and reloads e, answering
// [ErrConnectionChanged] where the entry moved meanwhile. Nothing of the
// request is written yet, so a store error is a read's.
func (c *Connector) awaitRefresh(ctx context.Context, op, key string, family forgeapi.Family, e *creds.Entry) error {
	if err := c.cfg.Store.AwaitRefresh(ctx, key); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return readError(op, family, err)
	}
	next, err := c.cfg.Store.LoadSettled(key)
	if err != nil {
		return readError(op, family, err)
	}
	if expectationOf(next) != expectationOf(*e) {
		return ErrConnectionChanged
	}
	*e = next
	return nil
}

// usable refuses, under op, a saved token a retarget would send as saved,
// never refreshed: a record [creds.Record.Standing] reads as ended, or a
// token past its expiry that only the store's refresh could renew, each
// logged with its reason; and a record under the store's refresh claim
// [ErrConnectionBusy], which [Connector.read] waits out once.
func (c *Connector) usable(op string, rec *creds.Record) error {
	now := c.now()
	state, end := rec.Standing(now)
	reason := end.String()
	switch {
	case state == forgeapi.CredReconnectRequired:
	case rec.Usability == creds.UsabilityRefreshing:
		return ErrConnectionBusy
	case !rec.Expiry.IsZero() && !now.Before(rec.Expiry):
		reason = reasonUnrefreshed
	default:
		return nil
	}
	c.logger().Warn("connect retarget refused the saved token", "op", op, "family", rec.Family.String(), "reason", reason)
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
			return nil, fmt.Errorf("connect: check %q answered a value that does not encode: %w", ch.Name, err)
		}
		answers = append(answers, CheckAnswer{Check: ch.Name, Value: raw})
	}
	return answers, nil
}

// Result answers ck as the check's wire answer, every verdict read through
// GrantCaps' accessors: one entry per grant key in
// [forgeapi.GrantCapabilities] order, the probed owner's reach where one
// was probed, and one entry per probed permission in request order.
func (ck *Checked) Result() CheckResult {
	g := ck.Caps.Grant
	r := CheckResult{
		Ticket: ck.Ticket, Owners: ownersOf(ck.Caps.Owners), Checks: slices.Clone(ck.Checks),
		Credential: enumOf[TokenKind](ck.Caps.Credential.String()), OwnersPartial: ck.Caps.OwnersPartial,
		Grant: []SupportEntry{}, Permissions: []SupportEntry{}, Token: tokenResult(ck.Caps.TokenFacts),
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
