package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The live lane's variables, one pair per product: the instance URL and, where the
// case needs a credential, the token. A case skips with the reason when the
// variable it needs is unset, so the default run is the offline one and no case
// silently reaches the network.
//
// A URL with no token runs the ANONYMOUS read cases alone, which is what makes the
// harness runnable against a public instance: the two reads below need no
// credential, and the recordings the fixtures were cut from were taken the same way.
func liveURLVar(p spec.Product) string { return liveVar(p, "URL") }

func liveTokenVar(p spec.Product) string { return liveVar(p, "TOKEN") }

// anonymousReads are the operations a public instance of one product answers
// with no credential, keyed by product because the set is each product's own
// authorization. Measured anonymously against gitlab.com on 2026-09-20: one
// repository's pull requests and its pipelines answer 200 there, and the commit
// statuses, labels, identity, metadata and cross-repository routes 401, since
// GitLab gates those below its Reporter role and an anonymous caller is a
// guest.
var anonymousReads = map[spec.Product]map[string]bool{
	// GitHub's set is empty, measured: its document surface answers an
	// anonymous caller nothing. On 2026-09-20 an unauthenticated document
	// selecting only the budget answered 403 "rate limit exceeded" while the
	// same address read a public repository over REST at 200 in the same
	// second, so the allowance on that surface is zero.
	spec.GitHub: {},
	spec.GitLab: {
		"Client.ListPRs": true,
		// A public project's pipelines answered the run listing anonymously on
		// 2026-10-01, a page of five with no credential.
		"Client.ListRuns": true,
	},
	spec.Gitea: {
		"Client.ListPRs":      true,
		"Client.CommitStatus": true,
	},
	spec.Forgejo: {
		"Client.ListPRs":      true,
		"Client.CommitStatus": true,
		// A public repository's runs answered the run listing anonymously on
		// 2026-10-01, pages of 50 with page sent and the whole listing's total in
		// the body.
		"Client.ListRuns": true,
	},
}

// counting wraps the wire so a live case can price a call the same way the offline
// fixture server does, by counting what left rather than what was answered, which is
// what a published price counts. It keeps each request as it left, so a case can
// hold the route a call reached as well as how many requests it sent.
type counting struct {
	next http.RoundTripper
	seen []sent
	n    atomic.Int64
	mu   sync.Mutex
}

func (c *counting) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	if err := c.keep(r); err != nil {
		return nil, err
	}
	if p := paced(r.URL.Hostname()); p != nil {
		if err := p.wait(r.Context()); err != nil {
			return nil, err
		}
	}
	return c.next.RoundTrip(r)
}

// keep records one request and puts its one-shot body back, read whole, so
// the request leaves with the bytes it arrived with.
func (c *counting) keep(r *http.Request) error {
	s := sent{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query()}
	if r.Body != nil {
		data, err := io.ReadAll(r.Body)
		if closeErr := r.Body.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		s.body = data[:min(len(data), maxFixtureBody)]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen = append(c.seen, s)
	return nil
}

// liveVersionTwice lets f's version route answer twice: a live case reads
// the version once in [liveMajor] and once as its connection opens, where
// the offline case reads it once, and a declared route answers only as often
// as it says.
func liveVersionTwice(f *fixture) {
	for i := range f.Routes {
		if f.Routes[i].Method == http.MethodGet && f.Routes[i].Path == "/api/v1/version" {
			f.Routes[i].Repeat = 2
		}
	}
}

// liveOptions is the option set a live case passes: a wire of this test's own,
// since the default one consults the environment's proxy variables, which this
// library never does. It is called inside the guarded construction, since an
// option constructor is published code that may panic. The plaintext and
// private-address statements are made only for a plain-HTTP loopback URL, a
// throwaway instance on the same machine; every other instance keeps the
// library's refusals.
func liveOptions(base string, wire *counting) []forgeapi.Option {
	opts := []forgeapi.Option{forgeapi.WithWireTransport(wire)}
	if loopbackPlaintext(base) {
		opts = append(opts, forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true))
	}
	return opts
}

// loopbackPlaintext reports whether an instance URL is plain HTTP to a loopback
// host: the name localhost, or an address in the loopback range.
func loopbackPlaintext(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// TestLiveConformance runs the offline suite's cases against a real instance,
// the lane that reports a forge that moved under a recording. A live case asserts the published price, the three-way error contract, each
// cell the table says the product cannot supply and each cell a mutation's
// setup and request fixed. A mutation runs only where its product's sandbox
// variable names the repository it writes to, so nothing writes to an instance
// a developer happened to point the suite at; there the run lists the sandbox
// first, and once every case has run the listing must match (bracketSandbox).
func TestLiveConformance(t *testing.T) {
	for _, p := range spec.Products {
		bracketSandbox(t, p)
	}
	for _, e := range baseTable() {
		op, ok := operationFor(e.Method)
		if !ok {
			continue
		}
		runLiveEntry(t, e, op)
	}
}

// runLiveEntry is one live case.
func runLiveEntry(t *testing.T, e spec.Entry, op operation) {
	t.Helper()
	t.Run(caseName(e), func(t *testing.T) {
		runLive(t, e, op)
	})
}

func runLive(t *testing.T, e spec.Entry, op operation) {
	t.Helper()
	// The support status gates the live case above every environment branch, so an
	// unsupported entry skips for the table's own reason rather than for a missing
	// instance or a missing credential.
	if refuses(e) {
		t.Skipf("the table says %s carries no %s verb, so detection refuses the call before any request, which the offline case asserts without an instance", e.Product, e.Method)
	}
	base := os.Getenv(liveURLVar(e.Product))
	if base == "" {
		t.Skipf("%s is unset, so no live instance is named for %s", liveURLVar(e.Product), e.Product)
	}
	s := liveSubject(e.Product)
	if op.mutation {
		if reason := sandboxGate(e.Product, s); reason != "" {
			t.Skipf("%s writes to the instance: %s", e.Method, reason)
		}
	}
	token := os.Getenv(liveTokenVar(e.Product))
	if token == "" && !anonymousReads[e.Product][e.Method] {
		t.Skipf("%s is unset, so only the anonymous read cases run against %s: %s", liveTokenVar(e.Product), e.Product, strings.Join(anonymousReadNames(e.Product), " and "))
	}
	if s.repo.Selector == "" {
		t.Skipf("%s names no repository and this product has no public default, so the live subject is unknown", env(e.Product, "REPO", ""))
	}
	if op.readsIssue {
		if s.issueInvalid != nil {
			t.Fatalf("Setup: %s on %s reads one issue: %v", e.Method, e.Product, s.issueInvalid)
		}
		if s.issueUnnamed != "" {
			t.Skipf("%s reads one issue: %s", e.Method, s.issueUnnamed)
		}
	}

	major, err := liveMajor(t.Context(), e.Product, base, token)
	if err != nil {
		t.Fatalf("Setup: reading the version of %s at %s: %v", e.Product, base, err)
	}
	e = atVersion(e, major)

	wire := &counting{next: &http.Transport{}}
	opts := liveOptions(base, wire)
	conn := forgeapi.Connection{WebBaseURL: base, Anonymous: true}
	if op.open == nil {
		// The source is bound to the family pin newClient opens with.
		conn = pin(conn, family(e.Product))
	}
	if token != "" {
		conn.Anonymous = false
		if conn, err = static(conn, token, opts...); err != nil {
			t.Fatalf("Setup: NewStaticSource for %s: %v", base, err)
		}
	}
	var got any
	var callErr error
	var spent int
	var live liveMutation
	var client *forgeapi.Client
	var sandbox *lane
	if op.open != nil {
		got, spent, callErr = openLive(t, e, op, conn, opts)
	} else {
		var err error
		client, err = guard(func() (*forgeapi.Client, error) { return newClient(e.Product, conn, opts...) })
		if err != nil {
			t.Fatalf("Setup: %s client for %s: %v", e.Product, base, err)
		}
		if op.mutation {
			sandbox = newLane(e.Product, base, token, s.repo.Selector)
			sandbox.logf = t.Logf
			var ok bool
			if live, ok = liveMutations[e.Method]; !ok {
				t.Fatalf("Setup: %s is a mutation with no live setup, so the lane cannot make what it writes against", e.Method)
			}
			if live.prepare != nil {
				live.prepare(t, sandbox, &s)
			}
		}
		if op.resolve != nil {
			op.resolve(t, client, &s)
		}
		if prelude := op.prelude; prelude != "" {
			sent := wire.n.Load()
			runLivePrelude(t, e, prelude, client, &s)
			s.preludeSent = int(wire.n.Load() - sent)
		}
		before := wire.n.Load()
		got, callErr = guard(func() (any, error) { return op.invoke(t.Context(), client, s) })
		spent = int(wire.n.Load() - before)
		if callErr == nil && live.made != nil {
			live.made(t, sandbox, s, got)
		}
	}
	if callErr != nil && live.answered != nil {
		if why := live.answered(t, sandbox, s, callErr); why != "" {
			t.Logf("%s on %s against %s answered %v, %s", e.Method, e.Product, base, callErr, why)
			callErr = nil
		}
	}
	if callErr != nil && refusedAtVersion(e, callErr) {
		t.Logf("%s on %s against %s refused before any request of its own, as the table states at this version: %v", e.Method, e.Product, base, callErr)
		return
	}
	if callErr != nil {
		t.Fatalf("%s on %s against %s = error %v, want nil%s", e.Method, e.Product, base, callErr, deferral(callErr, client))
	}

	items := 1
	if op.items != nil {
		items = op.items(got)
	}
	low, high := price(&e, items, op.names)
	if spent < low || spent > high {
		t.Errorf("%s on %s against %s sent %d request(s), want %d to %d for %d item(s)",
			e.Method, e.Product, base, spent, low, high, items)
	}
	var fixed, rows map[string]any
	if live.fixes != nil {
		fixed = live.fixes(s)
	}
	if f := readFixes[e.Method]; f != nil {
		rows = f(e.Product, base)
	}
	for _, failure := range liveCellFailures(e, op, got, fixed, rows) {
		t.Errorf("%s against %s", failure, base)
	}
	t.Logf("%s on %s against %s answered in %d request(s) with %d item(s)", e.Method, e.Product, base, spent, items)
}

// liveCellFailures is what a live answer fails of the cells no subject of the
// lane can move, each through the offline case's own comparison: each cell the
// table says the product cannot supply, held on every element its path reads;
// each cell in fixed, what the lane wrote, held once as the case reads it, so
// an answer missing that element fails; and each cell in rows, a statement
// about every row, held on every element its path reads, so a row the answer
// does not hold states nothing. Where the product's own entry marks a cell
// cannot supply, the table's value holds there instead of fixed or rows.
func liveCellFailures(e spec.Entry, op operation, got any, fixed, rows map[string]any) []string {
	if op.expect == nil || got == nil {
		return nil
	}
	everyElement := func(path string) []check {
		var at []check
		for _, view := range elementViews(got, path) {
			at = append(at, checksAt(op.expect(e.Product, view), path)...)
		}
		return at
	}
	var held []check
	for _, c := range op.expect(e.Product, got) {
		if d, departs := departureFor(&e, c.path); departs && d.Kind == spec.CannotSupply {
			held = append(held, everyElement(c.path)...)
			continue
		}
		if want, ok := fixed[c.path]; ok {
			c.want = want
			held = append(held, c)
		}
		if want, ok := rows[c.path]; ok {
			for _, at := range everyElement(c.path) {
				at.want = want
				held = append(held, at)
			}
		}
	}
	failures, _, _ := cellFailures(e, held)
	return distinct(failures)
}

// elementViews is the answer once per element a cell's path reads. Each segment of a
// path is a field of the answer, and one ending in [] is a slice whose first element
// the rest of the path reads, so each view narrows every such slice to one of its
// elements and the case's own check reads that element. A path naming no slice is
// the answer itself, and one naming a slice the answer holds no element of has no
// view.
func elementViews(got any, path string) []any {
	segments := strings.Split(path, ".")
	last := -1
	for i, segment := range segments {
		if strings.HasSuffix(segment, "[]") {
			last = i
		}
	}
	if last < 0 {
		return []any{got}
	}
	var views []any
	for _, v := range narrowed(reflect.ValueOf(got), segments[:last+1]) {
		views = append(views, v.Interface())
	}
	return views
}

// narrowed is v once per element segments reach, each a copy of v holding that
// element alone in every slice along the way. A value the segments do not describe
// is returned as it stands, so the check reads it as the offline case does.
func narrowed(v reflect.Value, segments []string) []reflect.Value {
	if len(segments) == 0 || v.Kind() == reflect.Pointer && v.IsNil() {
		return []reflect.Value{v}
	}
	if v.Kind() == reflect.Pointer {
		var out []reflect.Value
		for _, inner := range narrowed(v.Elem(), segments) {
			p := reflect.New(inner.Type())
			p.Elem().Set(inner)
			out = append(out, p)
		}
		return out
	}
	name, collection := strings.CutSuffix(segments[0], "[]")
	if v.Kind() != reflect.Struct || !v.FieldByName(name).IsValid() {
		return []reflect.Value{v}
	}
	field := v.FieldByName(name)
	with := func(f reflect.Value) reflect.Value {
		c := reflect.New(v.Type()).Elem()
		c.Set(v)
		c.FieldByName(name).Set(f)
		return c
	}
	var out []reflect.Value
	if !collection {
		for _, inner := range narrowed(field, segments[1:]) {
			out = append(out, with(inner))
		}
		return out
	}
	if field.Kind() != reflect.Slice {
		return nil
	}
	for i := range field.Len() {
		for _, inner := range narrowed(field.Index(i), segments[1:]) {
			one := reflect.MakeSlice(field.Type(), 1, 1)
			one.Index(0).Set(inner)
			out = append(out, with(one))
		}
	}
	return out
}

// checksAt is the checks of one path among a case's checks.
func checksAt(checks []check, path string) []check {
	var at []check
	for _, c := range checks {
		if c.path == path {
			at = append(at, c)
		}
	}
	return at
}

// distinct is failures with each repeated line kept once, in order: rows answering
// one value a cell refuses fail it in the same words.
func distinct(failures []string) []string {
	seen := make(map[string]bool, len(failures))
	var out []string
	for _, f := range failures {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// runLivePrelude runs a case's prelude and keeps on s what the call after it
// reads (keepPrelude).
func runLivePrelude(t *testing.T, e spec.Entry, method string, client *forgeapi.Client, s *subject) {
	t.Helper()
	pre, ok := operationFor(method)
	if !ok {
		t.Fatalf("Setup: %s on %s names prelude %q, which the contract declares no case for", e.Method, e.Product, method)
	}
	got, err := guard(func() (any, error) { return pre.invoke(t.Context(), client, *s) })
	if err != nil {
		t.Fatalf("Setup: %s on %s needs %s first, which failed: %v%s", e.Method, e.Product, method, err, deferral(err, client))
	}
	keepPrelude(s, got)
}

// keepPrelude keeps on s what the call after a prelude reads from its
// answer: a merge's ticket. Both lanes call it, so neither drops it.
func keepPrelude(s *subject, got any) {
	if merged, ok := got.(forgeapi.MergeOutcome); ok {
		s.ticket = merged.Ticket
	}
}

// liveMajors caches each Gitea-family instance's major version by base URL,
// read once for the run.
var liveMajors sync.Map

// liveMajor is the major version a Gitea-family instance at base answers on
// GET /api/v1/version, 0 on the other families, which carry no bounded row.
// The read goes through a client of its own rather than the counting wire, so
// no case's price counts it.
func liveMajor(ctx context.Context, p spec.Product, base, token string) (int, error) {
	if family(p) != forgeapi.FamilyGitea {
		return 0, nil
	}
	if major, ok := liveMajors.Load(base); ok {
		return major.(int), nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+apiRoot(p)+"/version", http.NoBody)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}
	client := &http.Client{Transport: &http.Transport{}, Timeout: time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET %s = status %d", req.URL.Redacted(), resp.StatusCode)
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxFixtureBody)).Decode(&body); err != nil {
		return 0, fmt.Errorf("decoding GET %s: %w", req.URL.Redacted(), err)
	}
	major := versionMajor(body.Version)
	if major == 0 {
		return 0, fmt.Errorf("GET %s answered version %q, which opens with no major", req.URL.Redacted(), body.Version)
	}
	liveMajors.Store(base, major)
	return major, nil
}

// deferral is the pool figures behind a read the library held back, for a
// failure message to end with, and empty for any other error: a deferral sends
// nothing, so the log holds no answer that would say whether the forge's figure
// or the library's reading of it was low. client is nil where the case made
// none.
func deferral(err error, client *forgeapi.Client) string {
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || fe.Code != forgeapi.CodeReserveHeld && fe.Code != forgeapi.CodePollIntervalHeld {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "; deferred against pool %q at %d remaining, reset %s, retry after %s",
		fe.Pool, fe.Remaining, fe.Reset.UTC().Format(time.RFC3339), fe.RetryAfter)
	if client == nil {
		return b.String()
	}
	pools := client.BudgetState().Pools
	b.WriteString("; pools")
	if len(pools) == 0 {
		b.WriteString(" none reported")
	}
	for _, p := range pools {
		fmt.Fprintf(&b, " %q %d of %d reset %s", p.Name, p.Remaining, p.Limit, p.Reset.UTC().Format(time.RFC3339))
	}
	return b.String()
}

// openLive is the live Open case: the walk, priced by the attempts of the
// product's own family, since the families asked before it send their reads
// first. A known instance skips the walk, so its case skips.
func openLive(t *testing.T, e spec.Entry, op operation, conn forgeapi.Connection, opts []forgeapi.Option) (got any, spent int, err error) {
	t.Helper()
	attempts := &attemptLog{}
	got, err = guard(func() (any, error) { return op.open(t.Context(), conn, append(opts, attempts.hook())) })
	if caps, ok := got.(forgeapi.ConnectionCaps); ok && caps.Instance != forgeapi.InstanceOther {
		t.Skipf("%s is a known instance, which skips detection, so its detection read is never sent", caps.Instance)
	}
	return got, len(ownAttempts(e.Product, attempts.since(0))), err
}

// anonymousReadNames is one product's anonymous set, for a skip message that names
// what would run.
func anonymousReadNames(p spec.Product) []string {
	var out []string
	for method, anonymous := range anonymousReads[p] {
		if anonymous {
			out = append(out, method)
		}
	}
	slices.Sort(out)
	return out
}
