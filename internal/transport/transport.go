// Package transport is forgeapi's one request core: addressing, auth injection,
// retry, the SSRF hook, trust, decode bounds, pagination, budget, error mapping
// and the per-request log line.
//
// It is under internal/ because its whole job is to hold the three dependency
// types the exported surface bans from a signature, so an importable spelling
// would put a dependency's next major on that surface. The path decides it
// mechanically: the surface generator skips any directory named internal.
//
// A family package builds one [Conn] per connection and speaks to it in this
// package's own vocabulary. Nothing here reaches a consumer.
package transport

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/callmark"
	"github.com/cplieger/go/httpcache"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/ssrf/v2"
	"github.com/cplieger/go/urlform"
)

const (
	// maxBodyBytes bounds one response body before it is decoded, so a hostile
	// or misconfigured instance cannot cost the process more than this.
	maxBodyBytes = 8 << 20

	// maxDecodeElements is the element bound Decode gives jsonx, charged
	// against every array element and object member at every depth, so a body
	// that is array-heavy or deeply nested is refused before the decode builds
	// it.
	maxDecodeElements = 500_000

	// maxMessageBytes bounds the upstream message this library carries on an
	// error after sanitizing it.
	maxMessageBytes = 512

	// dialTimeout, handshakeTimeout and headerTimeout are the per-phase bounds.
	// They sum to more than one operation's budget on purpose: on an instance
	// stalling at every phase the operation's deadline fires first, so the retry
	// count is an upper bound rather than a behaviour.
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 10 * time.Second
	headerTimeout    = 15 * time.Second

	// userAgent is what this library sends. It names the library and nothing
	// about the host it runs on.
	userAgent = "forgeapi/1.0"

	// schemeHTTPS and schemeHTTP are the two schemes a connection may speak.
	schemeHTTPS = "https"
	schemeHTTP  = "http"

	// schemeSOCKS5 and schemeSOCKS5H are the SOCKS schemes a proxy may speak
	// besides those two.
	schemeSOCKS5  = "socks5"
	schemeSOCKS5H = "socks5h"
)

// errorMapper is how a family states its own error mapping. Mapping is by family plus
// operation plus status plus selected headers, never by status alone, so the
// family that knows those cells supplies the function and this package owns
// everything around it.
//
// member is what the body states in machine-readable members; the body's prose
// never reaches a mapper.
type errorMapper func(op string, status int, header http.Header, member Member) Verdict

// Member is the machine-readable part of a refusal's body: RFC 6750's error code
// and the scope it names, each empty where the body carries none, and Class, the
// family's name for the message member as [Options.MessageClass] answers it.
// Unread reports a body the decode refused ([DecodeRefused]), whose members are
// unknown rather than absent.
type Member struct {
	Error  string
	Scope  string
	Class  string
	Unread bool
}

// Verdict is a family's reading of one refusal: the code and kind the caller
// branches on, what the forge says the call needs, which becomes
// [forgeapi.Error.Needs], and whether a rate limit is GitHub's secondary one,
// which becomes [forgeapi.Error.Secondary].
type Verdict struct {
	Code      string
	Needs     string
	Kind      forgeapi.ErrorKind
	Secondary bool
}

// limitReader is how a family reads whether a refusal is its product's rate
// limit, and a secondary one, from the whole answer, where its body decides
// that.
type limitReader func(status int, header http.Header, body []byte) (limited, secondary bool)

// budgetSignal is how a family reads its product's budget signal off a response. It
// returns the remaining units, the reset instant the response states whatever ok
// reads, and ok, whether the response carried a remaining figure; a family whose
// product sends none returns false and the governor then reports the neutral value.
type budgetSignal func(header http.Header) (remaining int, reset time.Time, ok bool)

// budgetPool is how a family reads which of its product's rate-limit pools a
// response drew on and that pool's whole limit, zero where the response states
// none. A product answering every route from one pool has none: its family sets
// no budgetPool.
type budgetPool func(header http.Header) (name string, limit int)

// budgetParent names the pool a request answered under the pool name also
// counted against, empty for none, where a product's pools overlap and its
// headers name only one of them. A family whose pools are disjoint sets none.
type budgetParent func(name string) string

// Conn is one connection's request core: one wire transport, two clients over it,
// and its governor.
//
// There are two clients because a transport configuration is consumed once per
// round tripper and carries no per-request override, so the read path and the
// mutation path cannot share one: the read path retries non-idempotent requests
// and the mutation path takes exactly one attempt, because a replayed merge is a
// duplicate no interval undoes.
type Conn struct { //nolint:govet // fieldalignment: the field order is this type's own reading order, the logger and the credential first, and no value of it is allocated per request
	logger     *slog.Logger
	credential forgeapi.CredentialSource
	mapper     errorMapper
	limit      limitReader
	class      func(message string) string
	signal     budgetSignal
	pool       budgetPool
	apiBase    *url.URL
	web        *url.URL
	wire       *http.Transport
	read       *http.Client
	mutate     *http.Client
	gov        *governor
	cache      *httpcache.Cache
	counters   forgeapi.Counters
	headers    []forgeapi.Header
	quotes     *quoter
	recent     recentTokens
	budget     forgeapi.Budget
	readSlots  chan struct{}
	writeSlots chan struct{}
	family     forgeapi.Family
	mutations  bool
	mu         sync.Mutex
	lastMutate time.Time
}

// Options is what a family hands [Open]: the connection, the resolved settings, the
// family this client serves, the API base to use when the connection names none, and
// the two per-family functions this package cannot own.
//
// Clock is the time source the governor's rolling interval and a reported reset are
// measured on, [time.Now] where it is nil. Only a test sets it, to move a bound no
// caller can advance; no exported surface carries it, so a consumer cannot replace
// the pacing this governor exists to do.
type Options struct {
	Mapper errorMapper
	// Limit is asked before Mapper, which never sees a limit it reads; nil
	// leaves every limit to Mapper.
	Limit         limitReader
	Signal        budgetSignal
	Pool          budgetPool
	PoolParent    budgetParent
	DeriveAPIBase func(web *url.URL) string
	Clock         func() time.Time
	// MessageClass names the class of a refusal's message member, trimmed of
	// space, that its mapper reads in [Member.Class], empty for a message it does
	// not read; no other message text reaches the mapper. Nil reads none.
	MessageClass func(message string) string
	Family       forgeapi.Family
	// FreeNotModified says the product bills nothing for a not-modified answer to
	// an authorized conditional request, as its spec.Revalidations row states.
	FreeNotModified bool
}

// Open validates one connection and builds its request core. It performs no I/O:
// what it refuses is a client it could not run honestly, and each refusal carries
// its own code so a consumer names the remedy rather than showing a warning.
func Open(conn *forgeapi.Connection, set *forgeapi.Settings, opts *Options) (*Conn, error) {
	if set.Credential == nil {
		return nil, local(forgeapi.CodeAnonymousRefused, "no credential source: this client would send anonymous requests")
	}
	if err := checkBudget(set); err != nil {
		return nil, err
	}
	if err := forgeapi.ValidateCursor(forgeapi.Cursor(set.RotationCursor)); err != nil {
		return nil, local(forgeapi.CodeCursorInvalid, "rotation cursor is not well formed")
	}
	web, err := parseBase(conn.WebBaseURL, set)
	if err != nil {
		return nil, err
	}
	if headerErr := checkHeaders(conn.Headers); headerErr != nil {
		return nil, headerErr
	}
	apiBase, err := resolveAPIBase(conn, web, set, opts)
	if err != nil {
		return nil, err
	}
	tlsCfg, err := buildTLS(conn)
	if err != nil {
		return nil, err
	}
	proxy, err := proxyFor(conn, set)
	if err != nil {
		return nil, err
	}

	wire := ssrf.SafeTransport(
		ssrf.WithAddressPolicy(addressPolicy(set, &set.Counters, opts.Family)),
		ssrf.WithAllowedPorts(dialablePorts(web, conn.Proxy, set)...),
		ssrf.WithDialer(&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}),
		ssrf.WithLogger(set.Logger),
	)
	wire.TLSClientConfig = tlsCfg
	wire.TLSHandshakeTimeout = handshakeTimeout
	wire.ResponseHeaderTimeout = headerTimeout
	wire.Proxy = proxy
	wire.MaxIdleConnsPerHost = set.Budget.ReadConcurrency + set.Budget.MutationConcurrency

	base := http.RoundTripper(wire)
	if set.WireTransport != nil {
		base = set.WireTransport
	}
	// The price counter sits at the wire, beneath the retry round tripper, which
	// is the only position that sees what a call SENT rather than what it was
	// answered: a repeated attempt spends the user's quota exactly as an answered
	// one does.
	base = pricedTransport{next: base, freeNotModified: opts.FreeNotModified}
	base = httpcache.Guard(base)
	// The attempt hook sits beneath the retry round tripper, so it sees one call
	// per attempt. The request hook sits above it, installed on the client below,
	// so it sees one call per logical request whatever the attempt count. Both sit
	// above the cache guard ([httpcache.Guard]), which must see a request as
	// either hook passes it on.
	if set.AttemptObserver != nil {
		base = hookAttempts(base, set.AttemptObserver)
	}

	c := &Conn{
		logger:     loggerOf(set),
		credential: set.Credential,
		mapper:     opts.Mapper,
		limit:      opts.Limit,
		class:      opts.MessageClass,
		signal:     opts.Signal,
		pool:       opts.Pool,
		apiBase:    apiBase,
		web:        web,
		wire:       wire,
		counters:   set.Counters,
		// The header list is COPIED, as the CA and key material is, so the
		// validated set cannot change under a live connection: the caller keeps
		// the backing array of the slice it passed, and an entry rewritten there
		// would reach the wire with a name the constructor refuses, applied after
		// the credential and therefore able to replace it.
		headers:    slices.Clone(conn.Headers),
		quotes:     connectionQuoter(conn.Headers, conn.ProxyUsername, conn.ProxyPassword),
		budget:     set.Budget,
		readSlots:  make(chan struct{}, set.Budget.ReadConcurrency),
		writeSlots: make(chan struct{}, set.Budget.MutationConcurrency),
		family:     opts.Family,
		mutations:  set.Mutations,
	}
	c.gov = newGovernor(set, &c.counters, opts.Family, opts.Clock, opts.PoolParent)
	c.cache = httpcache.New(httpcache.Config{Held: familyFields, MaxBytes: cmp.Or(set.ReadCacheBytes, -1), FreeNotModified: opts.FreeNotModified})

	policy := c.redirectPolicy(web, set)
	c.read = httpclient.NewRetry(base, policy, httpclient.TransportConfig{
		MaxAttempts:        set.Budget.Retries + 1,
		RetryNonIdempotent: true,
		CheckRetry:         retryCheck,
		OnRetry:            c.onRetry,
	})
	c.mutate = httpclient.NewRetry(base, policy, httpclient.TransportConfig{
		MaxAttempts: -1,
		CheckRetry:  retryCheck,
		OnRetry:     c.onRetry,
	})
	observe(c.read, set.RequestObserver)
	observe(c.mutate, set.RequestObserver)
	return c, nil
}

// observe installs the consumer's per-logical-request hook OUTSIDE the retry round
// tripper, which is the position that sees one call per request rather than one per
// attempt: the retry round tripper is the value the client constructor left in
// Transport, so wrapping that value is what puts the hook above it.
func observe(client *http.Client, wrap func(http.RoundTripper) http.RoundTripper) {
	if wrap == nil {
		return
	}
	client.Transport = wrap(client.Transport)
}

func (c *Conn) onRetry(attempt int, req *http.Request, resp *http.Response, err error) {
	var q *quoter
	if req != nil {
		q = quoterOn(req.Context())
	}
	q = c.orAmbient(q)
	c.observeDropped(req, resp, q)
	if req != nil {
		requestSlot(req.Context()).retried(attempt, retriedOn(resp, err, q))
	}
	if c.counters.Retried != nil {
		c.counters.Retried(c.family, opFrom(req))
	}
}

// retriedOn names what an attempt the retry seam retried failed on: its status, or
// its transport error as [causeText] spells it.
func retriedOn(resp *http.Response, err error, q *quoter) Quoted {
	if err != nil {
		return causeText(err, q)
	}
	return own(strconv.Itoa(resp.StatusCode))
}

// causeText is a transport error with every *url.Error in it reduced to its cause,
// since each carries a full URL, and quoted by q: a proxy's refusal of CONNECT
// reaches it as its reason phrase, and net/http quotes a response head's line it
// cannot parse. A wire transport that wraps a client returns one of its own, which
// the client then wraps again.
func causeText(err error, q *quoter) Quoted {
	return q.quote(httpclient.LogSafeError(err).Error())
}

// observeDropped hands the governor the budget reported by an answer [Conn.answer]
// never observes, a retried attempt's or a redirect hop's: each was a request the
// instance counted, and [governor.observe] debits a parent per answer.
func (c *Conn) observeDropped(req *http.Request, resp *http.Response, q *quoter) {
	if resp != nil {
		c.gov.observe(opFrom(req), resp.Header, c.signal, c.quotedPool(q))
	}
}

// The values one operation's context carries for the machinery beneath it: the
// operation's own name, which the retry seam has no other way to learn, the tally
// that seam reports for one request, the tally of the operation's last request, and
// the price of the CALL every request of it belongs to.
type (
	opKey       struct{}
	requestKey  struct{}
	lastSentKey struct{}
	priceKey    struct{}
)

// tally is what the retry seam learned of one request: the attempt it reached, the
// cause of the last attempt it retried (empty where none was) and, once the
// request is over, how long it took.
type tally struct {
	retriedOn Quoted
	elapsed   time.Duration
	attempt   int
}

// slot holds one tally under a lock, because the requests of one operation may
// write its slot concurrently. A nil slot holds a request that was never retried.
// sent is the attempts the request's earlier sends made ([Conn.sendReplaying]),
// which the retry seam, counting from one on every send, cannot know.
type slot struct {
	t    tally
	mu   sync.Mutex
	sent int
}

// retried records the retry seam's retry number attempt of the current send.
func (s *slot) retried(attempt int, cause Quoted) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.t = tally{attempt: s.sent + attempt + 1, retriedOn: cause}
}

// replayed records that the request is sent once more after its last attempt
// was answered with cause.
func (s *slot) replayed(cause Quoted) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = s.t.attempt
	s.t = tally{attempt: s.sent + 1, retriedOn: cause}
}

func (s *slot) load() tally {
	if s == nil {
		return tally{attempt: 1}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.t
}

// since is the tally with the time since started, zero where nothing was sent.
func (s *slot) since(started time.Time) tally {
	t := s.load()
	if !started.IsZero() {
		t.elapsed = time.Since(started)
	}
	return t
}

func (s *slot) store(t tally) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.t = t
}

// requestSlot is the tally of the request a context belongs to, which [withRecord]
// puts there.
func requestSlot(ctx context.Context) *slot {
	s, _ := ctx.Value(requestKey{}).(*slot)
	return s
}

// quoterKey carries the quoter of one request's exchange ([withQuoter]).
type quoterKey struct{}

// withQuoter puts a request's quoter on its context, because the retry seam sees
// only the request when it quotes an attempt's failure ([Conn.onRetry]).
func withQuoter(ctx context.Context, q *quoter) context.Context {
	return context.WithValue(ctx, quoterKey{}, q)
}

// quoterOn is the quoter [withQuoter] put on a request's context, nil for none.
func quoterOn(ctx context.Context) *quoter {
	q, _ := ctx.Value(quoterKey{}).(*quoter)
	return q
}

// lastSent is the tally of the last request of the operation a context belongs to,
// which [Call] puts there and [Conn.Do] overwrites on every arm it leaves by, so a
// family's failure line after it reads that request's attempt, retry and duration.
func lastSent(ctx context.Context) *slot {
	s, _ := ctx.Value(lastSentKey{}).(*slot)
	return s
}

// withRecord puts an operation's name, a fresh request tally and a fresh cache note
// on its context.
func withRecord(ctx context.Context, op string) context.Context {
	ctx = context.WithValue(ctx, opKey{}, op)
	ctx = context.WithValue(ctx, cacheNoteKey{}, &atomic.Int32{})
	return context.WithValue(ctx, requestKey{}, &slot{t: tally{attempt: 1}})
}

// Call opens one operation and returns the context its every request is issued on,
// so the published price is the CALL's and every request shares the deadline that
// starts here ([Conn.withDeadline]). A family calls it once per operation, because
// only the family knows where one begins: nothing beneath it can tell several
// requests of one operation from several operations. A request issued outside a
// Call is priced and bounded as a call of its own.
func Call(ctx context.Context, op string) context.Context {
	ctx = withStart(withPrice(ctx))
	if lastSent(ctx) == nil {
		ctx = context.WithValue(ctx, lastSentKey{}, &slot{t: tally{attempt: 1}})
	}
	return context.WithValue(ctx, opKey{}, op)
}

// startKey carries the instant the operation a context belongs to began.
type startKey struct{}

// withStart records when an operation began, and leaves a context that already
// records it alone, so a nested Call joins the operation's deadline as it joins its
// price.
func withStart(ctx context.Context) context.Context {
	if _, ok := ctx.Value(startKey{}).(time.Time); ok {
		return ctx
	}
	return context.WithValue(ctx, startKey{}, time.Now())
}

// writeKey marks a call that belongs to a mutating operation.
type writeKey struct{}

// CallWrite is [Call] for a mutating operation whose call also reads: every read
// it makes is part of its write, so a read-only client refuses it with
// [forgeapi.CodeMutationsDisabled] before anything is sent, and the mutation reserve,
// held back for a write and its follow-up reads, admits it.
func CallWrite(ctx context.Context, op string) context.Context {
	return context.WithValue(Call(ctx, op), writeKey{}, true)
}

// writes reports whether ctx belongs to a call [CallWrite] opened.
func writes(ctx context.Context) bool {
	marked, _ := ctx.Value(writeKey{}).(bool)
	return marked
}

// withPrice puts a fresh price counter on a context that carries none, and leaves one
// that does alone: the counter IS the call, so a nested request joins the call it is
// part of rather than opening another.
func withPrice(ctx context.Context) context.Context {
	if priceOf(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, priceKey{}, &atomic.Int64{})
}

// priceOf reads the price counter of the call a context belongs to, nil where nothing
// opened one.
func priceOf(ctx context.Context) *atomic.Int64 {
	counter, _ := ctx.Value(priceKey{}).(*atomic.Int64)
	return counter
}

// price is what the call a context belongs to has sent so far, counted at the wire.
func price(ctx context.Context) int {
	if counter := priceOf(ctx); counter != nil {
		return int(counter.Load())
	}
	return 0
}

// pricedTransport counts every attempt that reaches the wire against the call that
// issued it, less a not-modified answer to an authorized conditional request on a
// product that bills none: the exemption covers only a request carrying a
// validator. It sits beneath the retry round tripper, so a retried request is
// counted as the two requests it is, and above nothing: a request this library
// never built is never counted. An attempt that failed with no answer still counts.
type pricedTransport struct {
	next            http.RoundTripper
	freeNotModified bool
}

func (t pricedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	free := t.freeNotModified && carriesValidator(r.Header) && r.Header.Get("Authorization") != "" && err == nil &&
		resp.StatusCode == http.StatusNotModified
	if counter := priceOf(r.Context()); counter != nil && !free {
		counter.Add(1)
	}
	return resp, err
}

// opFrom reads the operation a request belongs to, empty where the request was not
// one of this library's.
func opFrom(req *http.Request) string {
	if req == nil {
		return ""
	}
	op, _ := req.Context().Value(opKey{}).(string)
	return op
}

// retryCheck retries a transport failure [Retryable] calls retryable, save the
// attempt hook's refusal, and the gateway statuses. It does not retry:
//   - a 429: the default sleeps its retry-after, so a throttle would reach the
//     caller as a deadline rather than a rate-limited error with its duration;
//   - a 408 or another 5xx, which the instance answered after reading the
//     request, so the caller decides from Retryable;
//   - a dial timeout: a second one ends as the operation's own deadline and
//     loses the host the first one names.
func retryCheck(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		if _, refused := errors.AsType[*refusedAttemptError](err); refused {
			return false, nil
		}
		if own, ok := errors.AsType[*forgeapi.Error](err); ok {
			return own.Retryable, nil
		}
		if contextSentinel(err) != nil {
			return false, nil
		}
		_, kind := failureOf(err)
		return Retryable(kind, 0), nil
	}
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true, nil
	}
	return false, nil
}

// loggerOf is the injected logger with the documented fallback. This library
// supervises rather than computes, so it emits, and a nil option means the
// default sink rather than silence.
func loggerOf(set *forgeapi.Settings) *slog.Logger {
	if set.Logger != nil {
		return set.Logger
	}
	return slog.Default()
}

// checkBudget refuses a negative value on any budget knob, which is the one
// arithmetic a resolved budget cannot carry.
func checkBudget(set *forgeapi.Settings) error {
	b := set.Budget
	negatives := []int{b.ListPages, b.StatusPages, b.StatusReadsPerInterval, b.Retries, b.ReadConcurrency, b.MutationConcurrency, set.MutationReserve}
	for _, n := range negatives {
		if n < 0 {
			return local(forgeapi.CodeBudgetInvalid, "a budget option is negative")
		}
	}
	durations := []time.Duration{b.OperationTimeout, b.StatusTimePerInterval, b.MutationInterval}
	for _, d := range durations {
		if d < 0 {
			return local(forgeapi.CodeBudgetInvalid, "a budget duration is negative")
		}
	}
	if set.ReadCacheBytes < 0 {
		return local(forgeapi.CodeBudgetInvalid, "the read cache bound is negative")
	}
	if b.ReadConcurrency == 0 || b.MutationConcurrency == 0 {
		return local(forgeapi.CodeBudgetInvalid, "a concurrency limit of zero admits no request")
	}
	return nil
}

// parseBase reads the connection's web base URL, refusing at entry the one form
// whose browser reading differs from net/url's and any form but an origin and a
// path, then the two postures a connection has to state for itself.
func parseBase(raw string, set *forgeapi.Settings) (*url.URL, error) {
	if raw == "" {
		return nil, local(forgeapi.CodeConnectionInvalid, "no web base URL")
	}
	if urlform.Classify(raw).Class != urlform.ClassAbsolute {
		return nil, local(forgeapi.CodeConnectionInvalid, "web base URL is not an absolute scheme-and-host URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, local(forgeapi.CodeConnectionInvalid, "web base URL does not parse")
	}
	if !originAndPath(u, raw) {
		return nil, local(forgeapi.CodeConnectionInvalid, "base URL carries userinfo, a query or a fragment: a base is an origin and a path")
	}
	switch u.Scheme {
	case schemeHTTPS:
	case schemeHTTP:
		if !set.PlaintextHTTP {
			return nil, local(forgeapi.CodePlaintextRefused, "instance URL is plaintext and this connection did not opt in")
		}
	default:
		return nil, local(forgeapi.CodeConnectionInvalid, "instance URL carries a scheme this library does not speak")
	}
	if !set.PrivateAddresses && !publicHost(u.Hostname()) {
		return nil, local(forgeapi.CodePrivateAddressRefused, "instance host is private or single label and this connection did not opt in")
	}
	return u, nil
}

// ParseOriginAndPath parses raw when it is an origin and a path, the one form a
// base URL takes, and answers false for any other form or a URL that does not parse.
func ParseOriginAndPath(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || !originAndPath(u, raw) {
		return nil, false
	}
	return u, true
}

// originAndPath reports whether u, parsed from raw, carries no userinfo, query or
// fragment. Userinfo is no part of the host (RFC 3986 section 3.2.1), so a base
// carrying one names a host a reader takes for the forge and another a request
// reaches; a query or a fragment is no part of a root a request path is joined to.
// The fragment is read off raw, because net/url records an empty one nowhere.
func originAndPath(u *url.URL, raw string) bool {
	return u.User == nil && !u.ForceQuery && u.RawQuery == "" && !strings.Contains(raw, "#")
}

// publicHost reports whether a host is one the default posture reaches: a
// globally routable literal, or a dotted name. It is the form half of the check;
// the address verdict is taken again at the socket.
func publicHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return ssrf.IsPublicAddr(addr)
	}
	return ssrf.IsPublicHost(host)
}

// resolveAPIBase takes the connection's API base where it names one and derives
// the family's own root where it does not.
func resolveAPIBase(conn *forgeapi.Connection, web *url.URL, set *forgeapi.Settings, opts *Options) (*url.URL, error) {
	raw := conn.APIBaseURL
	if raw == "" && opts.DeriveAPIBase != nil {
		raw = opts.DeriveAPIBase(web)
	}
	if raw == "" {
		return nil, local(forgeapi.CodeConnectionInvalid, "no API base URL and none could be derived")
	}
	u, err := parseBase(raw, set)
	if err != nil {
		return nil, err
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u, nil
}

// checkHeaders refuses a malformed entry and a name something beneath the
// consumer writes, naming the header rather than dropping it: an operator whose
// setting was ignored believes something false about their traffic.
func checkHeaders(headers []forgeapi.Header) error {
	reserved := forgeapi.ReservedHeaders()
	for _, h := range headers {
		if h.Name == "" || !validFieldName(h.Name) || !validFieldValue(h.Value.Reveal()) {
			return local(forgeapi.CodeConnectionInvalid, "a header entry is not a well-formed field name and value")
		}
		for _, r := range reserved {
			if strings.EqualFold(h.Name, r) {
				return &forgeapi.Error{Code: forgeapi.CodeHeaderReserved, Message: "header " + h.Name + " is written beneath the consumer"}
			}
		}
	}
	return nil
}

func validFieldName(name string) bool {
	return http.CanonicalHeaderKey(name) != "" && !strings.ContainsAny(name, " \t\r\n:")
}

func validFieldValue(value string) bool {
	for i := range len(value) {
		if b := value[i]; b < 0x20 && b != '\t' || b == 0x7f {
			return false
		}
	}
	return true
}

// buildTLS assembles this connection's TLS configuration, which neither
// dependency does. A supplied CA becomes the SOLE anchor rather than an addition
// to the system pool, because a self-hosted instance presenting a private CA is
// the case this serves and accepting either is how a mis-issued public
// certificate stays accepted.
func buildTLS(conn *forgeapi.Connection) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(conn.CABytes) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(conn.CABytes) {
			return nil, local(forgeapi.CodeConnectionInvalid, "CA bytes carry no PEM certificate")
		}
		cfg.RootCAs = pool
	}
	switch {
	case len(conn.ClientCert) > 0 && !conn.ClientKey.IsZero():
		pair, err := tls.X509KeyPair(conn.ClientCert, []byte(conn.ClientKey.Reveal()))
		if err != nil {
			return nil, local(forgeapi.CodeConnectionInvalid, "client certificate and key do not form a pair")
		}
		cfg.Certificates = []tls.Certificate{pair}
	case len(conn.ClientCert) > 0 || !conn.ClientKey.IsZero():
		return nil, local(forgeapi.CodeConnectionInvalid, "client certificate pair is half present")
	}
	return cfg, nil
}

// proxyFor turns this connection's proxy statement into the transport's proxy
// function. The environment's proxy variables are consulted nowhere in this
// stack, so the connection record is the whole truth about where its traffic
// goes, and a malformed URL is refused rather than dropped to a direct dial.
//
// The credentials join the URL only inside the returned function, because
// net/http reads a proxy's credentials from its URL's userinfo alone.
func proxyFor(conn *forgeapi.Connection, set *forgeapi.Settings) (func(*http.Request) (*url.URL, error), error) {
	if conn.Proxy == "" {
		if conn.ProxyUsername != "" || !conn.ProxyPassword.IsZero() {
			return nil, local(forgeapi.CodeConnectionInvalid, "proxy credentials are set with no proxy to send them to")
		}
		return nil, nil
	}
	u, err := url.Parse(conn.Proxy)
	if err != nil || u.Host == "" {
		return nil, local(forgeapi.CodeConnectionInvalid, "proxy URL does not parse")
	}
	if u.User != nil {
		return nil, local(forgeapi.CodeConnectionInvalid, "proxy URL carries userinfo, which ProxyUsername and ProxyPassword hold instead")
	}
	switch u.Scheme {
	case schemeHTTP, schemeHTTPS, schemeSOCKS5, schemeSOCKS5H:
	default:
		return nil, local(forgeapi.CodeConnectionInvalid, "proxy URL carries a scheme this library does not proxy over")
	}
	if !set.PrivateAddresses && !publicHost(u.Hostname()) {
		return nil, local(forgeapi.CodePrivateAddressRefused, "proxy host is private or single label and this connection did not opt in")
	}
	if err := checkProxyCredentials(u.Scheme, conn.ProxyUsername, conn.ProxyPassword); err != nil {
		return nil, err
	}
	if conn.ProxyUsername == "" {
		return http.ProxyURL(u), nil
	}
	username, password := conn.ProxyUsername, conn.ProxyPassword
	return func(*http.Request) (*url.URL, error) {
		withUser := *u
		withUser.User = url.UserPassword(username, password.Reveal())
		return &withUser, nil
	}, nil
}

// checkProxyCredentials refuses proxy credentials the proxy's own protocol cannot
// carry, which would fail every dial: Basic credentials to an http or https proxy
// hold no colon in the user-id and no control character (RFC 7617 section 2), and
// a SOCKS5 username or password is at most 255 octets (RFC 1929).
func checkProxyCredentials(scheme, username string, password masked.Secret) error {
	if username == "" {
		if !password.IsZero() {
			return local(forgeapi.CodeConnectionInvalid, "proxy password is set with no username")
		}
		return nil
	}
	text := password.Reveal()
	switch scheme {
	case schemeHTTP, schemeHTTPS:
		if strings.Contains(username, ":") {
			return local(forgeapi.CodeConnectionInvalid, "proxy username carries a colon, which Basic credentials cannot")
		}
		if strings.ContainsFunc(username+text, isControl) {
			return local(forgeapi.CodeConnectionInvalid, "proxy username or password carries a control character, which Basic credentials cannot")
		}
	case schemeSOCKS5, schemeSOCKS5H:
		if len(username) > 255 || len(text) > 255 {
			return local(forgeapi.CodeConnectionInvalid, "proxy username or password is over the 255 octets SOCKS5 carries")
		}
	}
	return nil
}

// isControl is RFC 5234's CTL.
func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// addressPolicy is this connection's address verdict, taken at the socket inside
// the transport's own control hook, which is where containment lives.
//
// The layer beneath logs each refusal through the connection's logger; the policy
// also counts it, so a consumer can alert on refusals without parsing lines.
func addressPolicy(set *forgeapi.Settings, counters *forgeapi.Counters, family forgeapi.Family) ssrf.AddressPolicy {
	if set.PrivateAddresses {
		return func(netip.Addr) bool { return true }
	}
	return func(addr netip.Addr) bool {
		if ssrf.IsPublicAddr(addr) {
			return true
		}
		if counters.AddressRefusal != nil {
			// The kind is the position rather than the address, because a
			// counter label is a dimension and an address is not one.
			counters.AddressRefusal(family, "dial")
		}
		return false
	}
}

// allowedPorts is this connection's port set: the explicit port where the URL
// carries one, plus the default port of every scheme the connection permits, so a
// plaintext instance answering a redirect to https can work at all.
//
// This is the set a redirect HOP is held to, so it deliberately excludes the proxy's
// own port: a hop to another host at the port this connection's proxy happens to
// listen on is not something the proxy statement permits.
func allowedPorts(web *url.URL, set *forgeapi.Settings) []uint16 {
	ports := []uint16{443}
	if set.PlaintextHTTP {
		ports = append(ports, 80)
	}
	if p := web.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err == nil {
			ports = append(ports, uint16(n))
		}
	}
	return ports
}

// dialablePorts is the set the SOCKET is held to, which is the set above plus the
// stated proxy's own port: the one its URL states, or else its scheme's default, the
// port net/http dials then (schemePort in net/http/transport.go). On a proxied
// connection every socket goes to the proxy, so a port missing here refuses every
// request the connection makes.
func dialablePorts(web *url.URL, proxy string, set *forgeapi.Settings) []uint16 {
	ports := allowedPorts(web, set)
	if proxy == "" {
		return ports
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return ports
	}
	p := u.Port()
	if p == "" {
		p = proxyDefaultPort(u.Scheme)
	}
	if n, parseErr := strconv.ParseUint(p, 10, 16); parseErr == nil {
		ports = append(ports, uint16(n))
	}
	return ports
}

// proxyDefaultPort is the port net/http dials for a proxy URL of this scheme that
// states none, "" for a scheme proxyFor refuses.
func proxyDefaultPort(scheme string) string {
	switch scheme {
	case schemeHTTP:
		return "80"
	case schemeHTTPS:
		return "443"
	case schemeSOCKS5, schemeSOCKS5H:
		return "1080"
	default:
		return ""
	}
}

// BudgetState is the governor's state for this connection, read-only and never
// written from outside.
func (c *Conn) BudgetState() forgeapi.BudgetState {
	state := c.gov.state()
	state.ReadCache = forgeapi.ReadCacheState(c.cache.State())
	return state
}

// PoolOf is the pool req's operation last drew on, by the name the product's
// answer gave it: empty before an answer named one, on a product whose figure is
// the whole service's, and for a request this library did not build.
func (c *Conn) PoolOf(req *http.Request) string {
	op := opFrom(req)
	if op == "" {
		return ""
	}
	return c.gov.poolOf(op)
}

// Logger is the injected logger, for the family's own lines.
func (c *Conn) Logger() *slog.Logger { return c.logger }

// Counters is the consumer's counter set.
func (c *Conn) Counters() forgeapi.Counters { return c.counters }

// Budget is the resolved budget.
func (c *Conn) Budget() forgeapi.Budget { return c.budget }

// WebBase is the connection's web base URL, which is where a document served at
// the instance root rather than under the API root lives.
func (c *Conn) WebBase() *url.URL { return c.web }

// APIBase is the connection's API root, the one the connection named or the one its
// family derived, which is where a document served BESIDE the REST routes lives.
func (c *Conn) APIBase() *url.URL { return c.apiBase }

// UnderAPI is the escaped path an absolute address names beneath this connection's
// API root, and whether it names one: another origin, compared as the redirect policy
// compares origins, or a path outside the root names nothing on this connection.
func (c *Conn) UnderAPI(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || originOf(u) != originOf(c.apiBase) {
		return "", false
	}
	rest, ok := strings.CutPrefix(u.EscapedPath(), strings.TrimSuffix(c.apiBase.EscapedPath(), "/"))
	if !ok || !strings.HasPrefix(rest, "/") {
		return "", false
	}
	return rest, true
}

// AdmitFold asks the governor whether one folded-status read may be issued inside
// the current rolling interval, and says why not when it may not. Under
// [forgeapi.ActionReads] with its bound not spent it holds the read only against a
// pool at zero, as [Conn.admitRead] does. Each read the fold issues spends one of
// the bound through [Conn.Do], so a fold can take the bound's last read and leave
// its next read governed as any read.
func (c *Conn) AdmitFold(ctx context.Context, op string) (forgeapi.PartialReason, bool) {
	reserve := c.gov.reserve
	if c.mutations && callmark.ActionReadsLeft(ctx) {
		reserve = 0
	}
	return c.gov.admitFold(op, reserve)
}

// Rotate records how far the rotation of those reads got, so the next interval
// starts after the row last served rather than at the first.
func (c *Conn) Rotate(cursor forgeapi.RotationCursor) { c.gov.rotate(cursor) }

// SpendFold charges one folded-status read's measured wall clock to the current
// interval, which is what the wall-clock bound spends.
func (c *Conn) SpendFold(d time.Duration) { c.gov.spendFold(d) }

// Price replaces what the governor reports as the last call's cost, for the one
// product that prices a call by a figure in its own RESPONSE rather than by the
// number of requests that left. A family calls it after [Conn.Do], which published
// the wire count, returned. Measured: GitLab's GraphQL endpoint answers a
// complexity score beside the data, and the expectation table prices a document
// by that score and a REST request at one.
func (c *Conn) Price(cost int) { c.gov.price(cost) }

// Close releases this connection's pool, the idle connections of the ssrf
// transport Open built, and empties its read cache. A substitute
// wire is its author's, so Close never reaches it.
func (c *Conn) Close() {
	c.wire.CloseIdleConnections()
	c.cache.Clear()
}

// Request is one call this package makes for a family.
type Request struct {
	Body any
	// Into is the value [Conn.Do] decodes a successful answer's body into, inside
	// the operation's deadline; an undecodable body is the call's error. On a GET,
	// [Conn.Do] states which reads are revalidated; Into's type is part of the key,
	// because the cache keeps the decoded projection rather than the body.
	Into any
	// Headers are the FAMILY's own request headers for this request, written
	// after the credential and before the consumer's. They are per request
	// because one family's API-version pin waits for a response proving the
	// version; each name is on the reserved list, so no consumer entry collides.
	Headers http.Header
	Query   url.Values
	Op      string
	Method  string
	Path    string
	// EscapedPath is this request's path ALREADY percent-encoded, taken in place
	// of Path where it is set: GitLab takes a namespace path as ONE segment with
	// its separators encoded, and Path, the DECODED path, sends it as %252F or
	// as extra segments, both of which gitlab.com answers 404.
	EscapedPath string
	AbsoluteURL string
	// Answers are the non-2xx statuses this request reads as an ANSWER rather than
	// a refusal: [Conn.Do] returns such a response with its body and no error, and
	// the family decodes the outcome from it. A 304 is never one: the read cache
	// settles every 304.
	Answers  []int
	MaxBytes int64
	// OwnerStatus is the status this request's route answers for an owner
	// [forgeapi.WithOwner] named and the instance does not resolve, zero on a
	// request no owner scopes. [Conn] maps exactly that status to
	// [forgeapi.CodeOwnerUnresolved] before the family's [Mapper] is asked.
	OwnerStatus int
	// Page is which page of a paged read this request asks for, so the
	// per-request record carries it. One where the read is not paged.
	Page int
	// Document says this request carries a GraphQL document rather than a REST
	// route, which the per-request record's transport attribute names: one family
	// degrades from the document arm to REST at runtime, and the line recording
	// the refusal that degraded it must name the document arm. A document request
	// is a read whatever verb carries it, unless Mutation says otherwise
	// ([Request.mutates]).
	Document bool
	// Mutation says this document is a GraphQL mutation, which travels as the
	// same POST a query does and changes the instance, so only the document's
	// own kind tells the two apart.
	Mutation bool
	// Credential says this request is a credential source's own, a token mint
	// or the lookup it needs, which changes no forge object: it meets neither
	// the mutation gate, nor the write mark of the call that asked for the
	// token, nor the interval. It takes one attempt: its source owns every
	// retry, since only the source can read a malformed 2xx as worth another.
	Credential bool
}

// mutates reports whether this request changes something on the instance, which is
// what the mutation gate, the write slots, the inter-mutation interval and the
// single-attempt client govern. A GraphQL query travels as a POST and changes
// nothing, so the verb alone would refuse every document read on a read-only client
// and pace it like a merge.
func (r *Request) mutates() bool {
	switch {
	case r.Document:
		return r.Mutation
	case r.Credential:
		return false
	}
	return r.Method != http.MethodGet
}

// Exchange is what one exchange with an instance was: the method it used and the
// arm that carried it. The per-request record names both from here rather than
// assuming either, and a family that reaches a failure AFTER a response states the
// exchange it reached it on.
//
// The ZERO value describes NO exchange, which is what a refusal reached before any
// request is. The record then carries neither attribute, because naming a method
// for an exchange that never happened is worse than naming none.
type Exchange struct {
	method string
	arm    string
}

// REST names one exchange on the REST arm, which is every route of every family.
func REST(method string) Exchange { return Exchange{method: method, arm: "rest"} }

// Document names one exchange on the GraphQL document arm, which is the two reads
// one product answers from a document and nothing else.
func Document(method string) Exchange { return Exchange{method: method, arm: "graphql"} }

// exchange is what a request in flight is, for the record: its own method on the
// arm it goes out over.
func exchange(req *Request) Exchange {
	if req.Document {
		return Document(req.Method)
	}
	return REST(req.Method)
}

// Response is what one call answered: the status, the headers, the decoded-ready
// bytes, and whether a redirect was followed to get them.
//
// Redirected records that THIS request took a hop, the rename witness: one product
// answers a renamed repository with a 301, and the final path cannot be the witness,
// because the same product answers a repo-addressed list with an id-addressed link
// header on repositories never renamed. Ended, where the last request went, is no
// second witness: it resolves the successor once a hop is recorded.
type Response struct {
	Header http.Header
	quote  *quoter
	Ended  string
	// Refused is the address of a hop the redirect policy refused, with the status
	// and headers that asked for it: a write's hop is refused, so a family reads
	// the successor here without sending the write again.
	Refused    string
	Body       []byte
	Status     int
	Redirected bool
	// Revalidated says the held answer served this call after a 304: a held field
	// ([familyFields]) the 304 omitted is the held value, which it did not confirm.
	Revalidated bool
}

// Quote is text the instance answered in this exchange made safe to carry on an
// error a family builds from it, as [Conn.Do] makes a refusal's text safe: every
// secret the exchange carried redacted out of it ([quoter]), on one line, and
// bounded. A Response no exchange built holds no secret to redact.
func (r *Response) Quote(text string) Quoted {
	if r == nil {
		return (*quoter)(nil).quote(text)
	}
	return r.quote.quote(text)
}

// Do issues one request, maps its outcome and records what it cost. While the read
// cache is on, a REST GET outside [CallWrite] that names [Request.Into], carries no
// no-store and is not changed by an observer ([httpcache.Guard]) is
// revalidated, and a 304 the cache vouches for is served from the held answer
// ([httpcache.Read.Serve], docs/read-cache.md).
//
// What the call spent is published on EVERY arm it leaves by, the two refusals that
// send nothing included: it is the last CALL's price, so one that sent nothing is 0.
func (c *Conn) Do(ctx context.Context, req *Request) (*Response, error) {
	last := lastSent(ctx)
	if fe := c.permit(ctx, req); fe != nil {
		last.store(tally{attempt: 1})
		c.gov.price(price(ctx))
		return nil, fe
	}
	target := c.urlFor(req)
	ctx, cancel := c.withDeadline(ctx)
	defer cancel()
	ctx = withRecord(ctx, req.Op)
	ctx = withPrice(ctx)
	defer func() { c.gov.price(price(ctx)) }()
	var started time.Time
	defer func() { last.store(requestSlot(ctx).since(started)) }()

	// A deadline already exhausted is reported rather than raced against the
	// concurrency gate, whose select would otherwise admit the request as often
	// as not and send it on a context that is already done.
	if ctx.Err() != nil {
		return nil, c.transportError(ctx, req, ctx.Err(), time.Now(), nil)
	}

	if err := c.acquire(ctx, req); err != nil {
		return nil, c.transportError(ctx, req, err, time.Now(), nil)
	}
	defer c.release(req)

	started = time.Now()
	x := c.cache.Begin(c.readConfig(ctx, req))
	var token string
	//nolint:bodyclose // answer always reads the body through httpclient.ReadLimitedBody, which closes it
	resp, err := x.Send(func(prepare func(*http.Request) *http.Request) (*http.Response, error) {
		return c.sendReplaying(ctx, req, target, prepare, &token)
	})
	q := c.quoterFor(token)
	out, err := c.answer(ctx, req, target, resp, x, q, err, started)
	hit, ended := x.Finish(ctx, err == nil)
	if err == nil && req.Into != nil && ended != nil {
		out, err = nil, c.transportError(ctx, req, ended, started, nil)
	}
	if hit {
		noteCache(ctx, cacheHit)
	}
	if bad, ok := errors.AsType[*undecodable](err); ok {
		return out, c.failDecode(ctx, req, out, bad.cause, started)
	}
	if err != nil {
		return out, err
	}
	c.log(ctx, req, exchange(req), resp.StatusCode, "", "", forgeapi.KindUnknown, out, started, Quoted{}, false)
	return out, nil
}

// undecodable is [Conn.answer]'s report of a body [Request.Into] could not take,
// which [Conn.Do] records as the exchange's one line, beside the decode error.
type undecodable struct{ cause error }

func (e *undecodable) Error() string { return "response body did not decode: " + e.cause.Error() }

// answer reads the exchange's answer and settles a 304 by the read cache's
// verdict: a served one answers from the held entry, a refused one is mapped like
// any other refusal, and a success is decoded into [Request.Into] and offered to
// the cache, which [Conn.Do] finishes once for the whole exchange.
func (c *Conn) answer(ctx context.Context, req *Request, target string, resp *http.Response, x *httpcache.Read, q *quoter, sendErr error, started time.Time) (*Response, error) {
	if sendErr != nil {
		return refusedHop(resp, q), c.transportError(ctx, req, sendErr, started, q)
	}
	c.gov.observe(req.Op, resp.Header, c.signal, c.quotedPool(q))
	out := &Response{
		Header: resp.Header, Status: resp.StatusCode, quote: q,
		Redirected: followed(resp, target), Ended: ended(resp, target),
	}
	body, readErr := httpclient.ReadLimitedBody(resp.Body, bodyLimit(req))
	if readErr != nil {
		// The answer goes back beside the failure, bodyless: the instance
		// answered, so a caller classifying by what the exchange produced
		// (an independent rate limit, a family's degradation rule) still has
		// the status and the headers to read it off.
		return out, c.bodyError(ctx, req, out, readErr, started)
	}
	out.Body = body
	if x.Answered() {
		noteCache(ctx, cacheMissed)
	}
	header, held, served := x.Serve(out.Header)
	switch {
	case served:
		out.Header, out.Body, out.Status, out.Revalidated = header, held, http.StatusOK, true
	case resp.StatusCode == http.StatusNotModified, resp.StatusCode >= 300 && !slices.Contains(req.Answers, resp.StatusCode):
		return out, c.upstreamError(ctx, req, out, started)
	}
	if req.Into != nil {
		if err := Decode(out.Body, req.Into); err != nil {
			return out, &undecodable{cause: err}
		}
	}
	x.Keep(resp, body, func() ([]byte, error) { return ownedBody(req.Into) })
	return out, nil
}

// bodyLimit is the most of an answer's body this request reads.
func bodyLimit(req *Request) int64 {
	if req.MaxBytes <= 0 {
		return maxBodyBytes
	}
	return req.MaxBytes
}

// readConfig is the read cache's view of req: a REST GET whose 304 nothing held
// may serve is sent once more, and a discarded answer's rate headers reach the
// governor.
func (c *Conn) readConfig(ctx context.Context, req *Request) httpcache.ReadConfig {
	return httpcache.ReadConfig{
		Variant:   shapeOf(req.Into),
		Store:     cacheable(ctx, req),
		Resend:    req.Method == http.MethodGet && !req.Document,
		Discarded: func(h http.Header) { c.gov.observe(req.Op, h, c.signal, c.quotedPool(c.ambient())) },
	}
}

// followed reports whether this exchange took a redirect hop, by comparing the URL
// of the request the client ENDED on against the one it was given. net/http sets
// that field to the last request of the chain, so the comparison is against this
// request's own target and never against a family's selector, which is what keeps a
// list's second page, fetched from an id-addressed link header, from reading as a
// move.
func followed(resp *http.Response, target string) bool {
	return resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.String() != target
}

// refusedHop is the response a failed exchange answers beside its refusal. net/http
// returns a response with an error only where the redirect policy refused a hop, its
// body already closed, so it is nil on every other failure.
func refusedHop(resp *http.Response, q *quoter) *Response {
	if resp == nil {
		return nil
	}
	location, err := resp.Location()
	if err != nil {
		return nil
	}
	return &Response{Header: resp.Header, quote: q, Status: resp.StatusCode, Refused: location.String()}
}

// ended is the address the exchange's last request went to, which is the target where
// the client reports none.
func ended(resp *http.Response, target string) string {
	if resp.Request == nil || resp.Request.URL == nil {
		return target
	}
	return resp.Request.URL.String()
}

// permit is the pair of refusals a request meets before anything is sent: a mutation
// on a client that refuses them, and a read the governor holds back to keep the
// mutation reserve. Both carry a diagnostic id, so both are recorded rather than
// returned with an id naming no line.
//
// Every read passes the reserve, not only the folded-status reads: the reserve is a
// floor under what a merge the user is about to click will need, so a cycle of
// ordinary reads that crossed it would empty the budget the reserve exists to hold.
func (c *Conn) permit(ctx context.Context, req *Request) *forgeapi.Error {
	if req.mutates() || (writes(ctx) && !req.Credential) {
		if c.mutations {
			return nil
		}
		return c.refusal(ctx, req, c.fail(req.Op, forgeapi.CodeMutationsDisabled, forgeapi.KindForbidden, 0,
			own("mutations are disabled on this client")))
	}
	if held, ok := c.admitRead(ctx, req); !ok {
		return c.refusal(ctx, req, c.deferred(req.Op, held))
	}
	return nil
}

// admitRead is the governor's verdict on one read. A read under
// [forgeapi.ActionReads] with its bound not spent is held only against a pool at
// zero and spends one of the bound when admitted, so a read deferred at zero
// leaves it to the action's next read. A credential source's read is never the
// action's, and a read-only client has no reserve to spend.
func (c *Conn) admitRead(ctx context.Context, req *Request) (heldPool, bool) {
	if c.mutations && !req.Credential && callmark.ActionReadsLeft(ctx) {
		if held, ok := c.gov.admitWithin(req.Op, 0); !ok {
			return held, false
		}
		if callmark.TakeActionRead(ctx) {
			return heldPool{}, true
		}
	}
	return c.gov.admit(req.Op)
}

// discarder is the optional method of a credential source that is told when the
// instance answered 401 to a token it handed out ([forgeapi.CredentialSource]).
type discarder interface {
	Discard(token string) (retry bool)
}

// replayWaits are the pauses before each resend of a request answered 401 whose
// source asks for a retry. GitHub's SDK waits the same steps for a just-minted
// token to replicate (octokit/auth-app.js, sendRequestWithRetries).
var replayWaits = [...]time.Duration{time.Second, 2 * time.Second}

// sendReplaying is [Conn.send], with every 401 reported to a source that has
// Discard and the request resent after each of [replayWaits] while Discard asks
// for it. The 401's body is read before the wait is judged, so a resend the
// operation's deadline cannot wait for is not made and the caller reads the 401
// rather than a deadline; a body that cannot be read ends the request as it
// would with no Discard.
func (c *Conn) sendReplaying(ctx context.Context, req *Request, target string, prepare func(*http.Request) *http.Request, token *string) (*http.Response, error) {
	source, hooked := c.credential.(discarder)
	for _, wait := range replayWaits {
		resp, err := c.send(ctx, req, target, prepare, token)
		if !hooked || err != nil || resp.StatusCode != http.StatusUnauthorized || !source.Discard(*token) {
			return resp, err
		}
		body, readErr := httpclient.ReadLimitedBody(resp.Body, bodyLimit(req))
		resp.Body = heldBody(body, readErr)
		if readErr != nil || !WaitFits(ctx, wait) {
			return resp, nil
		}
		q := c.quoterFor(*token)
		c.observeDropped(resp.Request, resp, q)
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
		requestSlot(ctx).replayed(own(strconv.Itoa(resp.StatusCode)))
		if c.counters.Retried != nil {
			c.counters.Retried(c.family, req.Op)
		}
	}
	resp, err := c.send(ctx, req, target, prepare, token)
	if hooked && err == nil && resp.StatusCode == http.StatusUnauthorized {
		source.Discard(*token)
	}
	return resp, err
}

// heldBody answers a body already read as body, or as err where the read failed,
// so [Conn.answer] maps it as it would the instance's own body.
func heldBody(body []byte, err error) io.ReadCloser {
	if err != nil {
		return io.NopCloser(failedRead{err: err})
	}
	return io.NopCloser(bytes.NewReader(body))
}

// failedRead is a reader whose every read answers err.
type failedRead struct{ err error }

func (r failedRead) Read([]byte) (int, error) { return 0, r.err }

// WaitFits reports whether ctx's deadline, if any, is past a wait from now.
func WaitFits(ctx context.Context, wait time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) > wait
}

// sleep waits d or until ctx ends, answering ctx's error in that case.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// send builds and issues the request on the client [Request.mutates] chooses,
// passing it through prepare, the read cache's, after every other header is set.
// It writes the credential it carried to token, so the instance's text is
// redacted of that attempt's token alone.
func (c *Conn) send(ctx context.Context, req *Request, target string, prepare func(*http.Request) *http.Request, token *string) (*http.Response, error) {
	var payload []byte
	if req.Body != nil {
		encoded, marshalErr := marshal(req.Body)
		if marshalErr != nil {
			return nil, marshalErr
		}
		payload = encoded
	}
	// Only the request's own context carries the write mark: the credential source
	// is asked on ctx, so a token it mints for this write is not read as one.
	marked := ctx
	if req.mutates() {
		marked = callmark.WithWrite(ctx)
	}
	r, err := http.NewRequestWithContext(marked, req.Method, target, bodyReader(payload))
	if err != nil {
		return nil, err
	}
	if payload != nil {
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }
		r.ContentLength = int64(len(payload))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", userAgent)
	tok, err := c.credential.Token(ctx)
	if err != nil {
		return nil, credentialError(ctx, tok, err)
	}
	*token = tok
	c.recent.add(tok)
	// Bearer is the one scheme every product reads for every kind of token it
	// issues; gitlab.com refuses the token scheme the others also accept.
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for name, values := range req.Headers {
		r.Header[http.CanonicalHeaderKey(name)] = slices.Clone(values)
	}
	for _, h := range c.headers {
		r.Header.Set(h.Name, h.Value.Reveal())
	}
	r = prepare(r.WithContext(withQuoter(marked, c.quoterFor(tok))))
	client := c.read
	switch {
	case req.mutates():
		if paceErr := c.pace(ctx); paceErr != nil {
			return nil, paceErr
		}
		client = c.mutate
	case req.Credential:
		client = c.mutate
	}
	return client.Do(r)
}

// credentialError marks a credential source's own failure as the source's
// ([sourceError]) and keeps it from reading as an unreachable instance: the source
// is the consumer's, so its error may be any type, and nothing was sent. A context
// sentinel is returned as it is only where the operation's own context ended; the
// source's own deadline on a live call is the source's failure. tok, answered
// beside err, is kept for the quote alone. A *forgeapi.Error the source answered
// is never written: [Conn.transportError] answers a copy of it.
func credentialError(ctx context.Context, tok string, err error) error {
	if ctx.Err() != nil && contextSentinel(err) != nil {
		return err
	}
	token := masked.NewSecret(tok)
	if _, ok := errors.AsType[*forgeapi.Error](err); ok {
		return &sourceError{err: err, token: token}
	}
	return &sourceError{token: token, err: &forgeapi.Error{
		Kind: forgeapi.KindTransient, Retryable: true,
		Message: "the credential source failed: " + err.Error(),
	}}
}

// sourceError is a credential source's failure, whose text [Conn.transportError]
// quotes with [Conn.ambient] and token, the one the source answered beside it: no
// token was carried, and the source may name that one or one an earlier request or
// attempt of this connection carried.
type sourceError struct {
	err   error
	token masked.Secret
}

func (e *sourceError) Error() string { return e.err.Error() }
func (e *sourceError) Unwrap() error { return e.err }

func bodyReader(payload []byte) io.Reader {
	if payload == nil {
		return nil
	}
	return bytes.NewReader(payload)
}

// urlFor builds this request's absolute URL from the API base, the relative path
// and the query. A path segment is escaped here rather than stored pre-escaped.
//
// [Request.EscapedPath] is the one arm that takes an already-encoded path, and it
// is joined as TEXT rather than assigned to a URL field: assigning it to Path
// double-encodes it, because Path is the decoded path, and the return of this
// function is parsed by net/http, which keeps a non-canonical escaping in RawPath
// and sends it unchanged.
func (c *Conn) urlFor(req *Request) string {
	if req.AbsoluteURL != "" {
		return req.AbsoluteURL
	}
	if req.EscapedPath != "" {
		target := strings.TrimSuffix(c.apiBase.String(), "/") + req.EscapedPath
		if len(req.Query) > 0 {
			target += "?" + req.Query.Encode()
		}
		return target
	}
	u := *c.apiBase
	u.Path = c.apiBase.Path + req.Path
	u.RawPath = ""
	if len(req.Query) > 0 {
		u.RawQuery = req.Query.Encode()
	}
	return u.String()
}

// withDeadline applies the per-operation bound as a real context deadline, which
// is the only bound that reaches every blocking phase. It runs from the start
// [Call] recorded, so a request answers whatever its operation has left rather than
// a bound of its own; a request outside a Call starts its operation here.
//
// A ZERO bound is the deadline its option publishes, one that has already passed,
// rather than no bound at all. A negative never reaches here, being refused at
// construction.
func (c *Conn) withDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	start, ok := ctx.Value(startKey{}).(time.Time)
	if !ok {
		start = time.Now()
	}
	return context.WithDeadline(ctx, start.Add(max(c.budget.OperationTimeout, 0)))
}

// Bound is ctx under the deadline [Conn.Do] gives the operation ctx belongs
// to, for a caller that waits between that operation's requests.
func (c *Conn) Bound(ctx context.Context) (context.Context, context.CancelFunc) {
	return c.withDeadline(ctx)
}

// acquire bounds concurrency per instance, more for reads than for mutations.
func (c *Conn) acquire(ctx context.Context, req *Request) error {
	slots := c.readSlots
	if req.mutates() {
		slots = c.writeSlots
	}
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Conn) release(req *Request) {
	slots := c.readSlots
	if req.mutates() {
		slots = c.writeSlots
	}
	<-slots
}

// pace holds the minimum interval between consecutive mutations, which is
// upstream's own separate instruction rather than something a consumer has to
// discover from a secondary limit.
//
// The wait selects on the operation's context, because the per-operation bound is a
// context deadline and a bound that cannot interrupt every blocking phase is not a
// bound: a timer waited on alone holds the serialization lock past the deadline and
// returns a cancellation the caller reads long after its own clock expired.
func (c *Conn) pace(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.budget.MutationInterval <= 0 {
		c.lastMutate = time.Now()
		return nil
	}
	if !c.lastMutate.IsZero() {
		if wait := c.budget.MutationInterval - time.Since(c.lastMutate); wait > 0 {
			if err := sleep(ctx, wait); err != nil {
				return err
			}
		}
	}
	c.lastMutate = time.Now()
	return nil
}

// marshal encodes a request body. It is a separate function because a mutation's
// body has to be replayable, which means holding the bytes rather than streaming
// them.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := jsonEncoder(&buf)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// Decode reads one response body under the decode bounds: the bytes, the
// elements at every depth, the nesting depth and anything after the value.
// Nothing is built into v unless the whole body passes, so a refusal leaves v
// as it was.
func Decode(body []byte, v any) error {
	if len(body) == 0 {
		return errors.New("empty response body")
	}
	// MaxDepth is left zero to take jsonx's own default: a forge response
	// nests far below it, and a bound a later jsonx release adds is bounded
	// here too.
	err := jsonx.Unmarshal(body, v, jsonx.Limits{
		MaxBytes:    maxBodyBytes,
		MaxElements: maxDecodeElements,
	})
	if errors.Is(err, jsonx.ErrDuplicateKey) {
		// jsonx quotes the repeated name cut to a bound, and the exchange's
		// redactor matches a secret only whole, so a credential echoed as a
		// member name would reach the line as a prefix nothing redacts.
		err = jsonx.ErrDuplicateKey
	}
	if err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

// DecodeRefused reports whether err is [Decode] refusing a JSON body for a
// repeated member, a bound or data after the value: what a resend is answered
// with again, and what a body that is not JSON, or not the destination's
// shape, never reports.
func DecodeRefused(err error) bool {
	return errors.Is(err, jsonx.ErrDuplicateKey) || errors.Is(err, jsonx.ErrLimit) || errors.Is(err, jsonx.ErrTrailingData)
}

// fail builds this library's own refusal for one operation: it names the
// operation and the family, so it carries a diagnostic id.
func (c *Conn) fail(op, code string, kind forgeapi.ErrorKind, status int, message Quoted) *forgeapi.Error {
	return &forgeapi.Error{
		Op: op, Code: code, Family: c.family, Status: status, Kind: kind,
		Retryable: Retryable(kind, status), Message: message.String(), DiagID: diagID(),
	}
}

// Fail builds a failure the family reached after a request on ex, the exchange only
// the family knows it reached it on: it carries a diagnostic id, and the line that
// id names is recorded here. It carries answer's status and figures
// ([Conn.answered]), none where answer is nil because none arrived. message may
// hold the instance's words: [Conn.quoterOf] quotes it.
func (c *Conn) Fail(ctx context.Context, op string, ex Exchange, answer *Response, code string, kind forgeapi.ErrorKind, message string) *forgeapi.Error {
	said := c.quoterOf(answer).quote(message)
	fe := c.answered(op, code, kind, answer, said)
	c.record(ctx, op, ex, fe, said)
	return fe
}

// FailOn is [Conn.Fail] for a failure the family reached on cause, an earlier
// failure of the same exchange: it carries cause's status and figures, which
// cause took from its own answer where one arrived.
func (c *Conn) FailOn(ctx context.Context, op string, ex Exchange, cause *forgeapi.Error, code string, kind forgeapi.ErrorKind, message string) *forgeapi.Error {
	said := c.Quote(message)
	fe := c.fail(op, code, kind, cause.Status, said)
	fe.Pool, fe.Remaining, fe.Reset, fe.Secondary = cause.Pool, cause.Remaining, cause.Reset, cause.Secondary
	c.record(ctx, op, ex, fe, said)
	return fe
}

// quoterOf is answer's quoter, the connection's ([Conn.ambient]) where answer is
// nil or carries none.
func (c *Conn) quoterOf(answer *Response) *quoter {
	if answer == nil {
		return c.ambient()
	}
	return c.orAmbient(answer.quote)
}

// answered is [Conn.fail] for a failure reached on answer, the instance's answer:
// it carries that answer's status and its own figures ([Conn.figures]), so no
// failure built from an answer can carry a status without them. A nil answer is a
// failure no answer reached, with no status.
func (c *Conn) answered(op, code string, kind forgeapi.ErrorKind, answer *Response, message Quoted) *forgeapi.Error {
	if answer == nil {
		return c.fail(op, code, kind, 0, message)
	}
	fe := c.fail(op, code, kind, answer.Status, message)
	figures(fe, answer.Header, c.signal, c.quotedPool(c.quoterOf(answer)))
	return fe
}

// FailBody is what a response body that decoded but is not an answer earns. cause is
// the non-nil sentinel naming the check that failed, which the line carries as its
// error; the returned message is [bodyFailure]'s whatever the check.
func (c *Conn) FailBody(ctx context.Context, op string, ex Exchange, answer *Response, cause error) *forgeapi.Error {
	fe := c.bodyFailure(op, answer)
	c.emit(ctx, &Request{Op: op}, familyEntry(ctx, ex, fe, c.quoterOf(answer).quote(cause.Error())))
	return fe
}

// FailDecode is what a response body that did not decode earns, resp being the answer
// whose body it is. The line carries the decode error through the exchange's quoter,
// since a decode error can quote an instance string whole, and the body's content
// type and length beside it, never the body.
func (c *Conn) FailDecode(ctx context.Context, op string, ex Exchange, resp *Response, cause error) *forgeapi.Error {
	fe := c.bodyFailure(op, resp)
	e := familyEntry(ctx, ex, fe, decodeText(c.quoterOf(resp), cause))
	e.answer, e.undecoded = resp, true
	c.emit(ctx, &Request{Op: op}, e)
	return fe
}

// failDecode is [Conn.FailDecode] for [Conn.Do]'s own decode into [Request.Into], whose
// line is the exchange's one line, with that request's attempt, retry and duration.
func (c *Conn) failDecode(ctx context.Context, req *Request, resp *Response, cause error, started time.Time) *forgeapi.Error {
	fe := c.bodyFailure(req.Op, resp)
	c.emit(ctx, req, &entry{
		answer: resp, ex: exchange(req), code: fe.Code, diag: fe.DiagID,
		cause: decodeText(c.quoterOf(resp), cause), sent: requestSlot(ctx).since(started),
		status: fe.Status, kind: fe.Kind, failed: true, operation: true, undecoded: true,
	})
	return fe
}

// bodyFailure is the returned error both for a body that decoded but is not an answer
// and for a body that did not decode: the instance replied, so the failure is
// upstream's shape rather than a local refusal, and it carries the response's OWN
// status. Fabricating a 200 there would contradict the published invariant that the
// status is the real one always, and it is immediately wrong on a creation, which
// answers 201. The code is the validation one, so a consumer branching on it is
// handed the class a response this library will not accept already carries.
func (c *Conn) bodyFailure(op string, answer *Response) *forgeapi.Error {
	return c.answered(op, forgeapi.CodeValidation, forgeapi.KindUpstream, answer, own("response body did not decode"))
}

// decodeText is a decode error as a line carries it, quoted by q. A nil cause is a
// caller's bug, named rather than left an empty attribute.
func decodeText(q *quoter, cause error) Quoted {
	if cause == nil {
		return own("decode error missing")
	}
	return q.quote(cause.Error())
}

// refusal records a failure this library produced instead of a request and returns it,
// so the diagnostic id the caller sees names a line here too.
func (c *Conn) refusal(ctx context.Context, req *Request, fe *forgeapi.Error) *forgeapi.Error {
	c.log(ctx, req, exchange(req), fe.Status, fe.Code, fe.DiagID, fe.Kind, nil, time.Now(), own(fe.Message), true)
	return fe
}

// record is refusal for a failure reached with no request value in hand, which is the
// shape a family's own post-response refusals take; said is fe's message.
func (c *Conn) record(ctx context.Context, op string, ex Exchange, fe *forgeapi.Error, said Quoted) {
	c.emit(ctx, &Request{Op: op}, familyEntry(ctx, ex, fe, said))
}

// familyEntry is a family's failure line, with cause as its error and, on a line
// naming an exchange, its operation's last request ([lastSent]).
func familyEntry(ctx context.Context, ex Exchange, fe *forgeapi.Error, cause Quoted) *entry {
	var sent tally
	if ex != (Exchange{}) {
		sent = lastSent(ctx).load()
	}
	return &entry{
		ex: ex, code: fe.Code, diag: fe.DiagID, cause: cause, sent: sent,
		status: fe.Status, kind: fe.Kind, failed: true, operation: true,
	}
}

// Refuse is the capability refusal: no request, one dedicated code, and the
// operation, the capability and the evidence detection holds for the verdict.
// The message follows the support value, because a capability detected as absent
// and one detection could not establish (an instance with its document switched
// off) are different facts, and only the first says the forge lacks it.
func (c *Conn) Refuse(ctx context.Context, op string, capability forgeapi.Capability, support forgeapi.Support, ev forgeapi.Evidence) *forgeapi.Error {
	message := "no " + string(capability) + " capability could be established on this instance"
	if support == forgeapi.SupportNo {
		message = "this instance carries no " + string(capability) + " capability"
	}
	said := own(message)
	fe := &forgeapi.Error{
		Op:         op,
		Code:       forgeapi.CodeCapabilityUnsupported,
		Family:     c.family,
		Kind:       forgeapi.KindForbidden,
		Message:    said.String(),
		DiagID:     diagID(),
		Capability: capability,
		Evidence:   ev,
	}
	// No request was sent, so the record names no exchange: the zero value is
	// what says that, and a method here would describe one that never happened.
	c.record(ctx, op, Exchange{}, fe, said)
	return fe
}

// deferred is what a read the governor held back answers: the request was never
// issued, so it carries no status, and its kind is the rate-limited one because
// that is the reason a consumer renders. A caller that can carry a partial marker
// turns this into one rather than into a failure; one that cannot reports it.
// It carries the throttle kind with no code and no status, which is the same pair
// this family's mapper answers an upstream throttle with minus the status: a
// consumer tells the two apart by that status. It carries the held pool's name
// and figures, as an answer's own would.
func (c *Conn) deferred(op string, held heldPool) *forgeapi.Error {
	fe := c.fail(op, "", forgeapi.KindRateLimited, 0,
		own("this read was deferred: a rate-limit pool it draws on is at or under the mutation reserve"))
	fe.Pool, fe.Remaining, fe.Reset = held.name, held.figure.remaining, held.figure.reset
	return fe
}

// IsDeferred reports whether an error is the governor's deferral rather than an
// answer an instance gave, which is what lets a list report the rows it did not
// fetch as partial instead of failing the call.
func IsDeferred(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Kind == forgeapi.KindRateLimited && fe.Status == 0
}

// IsRefused reports whether an error is an attempt the attempt hook refused
// ([forgeapi.CodeAttemptRefused]). Nothing was sent, so it says nothing about the
// instance: a caller returns it unchanged rather than reading it as an answer.
func IsRefused(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Code == forgeapi.CodeAttemptRefused
}

// IsThrottled reports whether an error is a throttle the INSTANCE answered rather
// than a deferral this library chose, which the status is what separates: a deferral
// sent nothing and so carries none. It is what lets a fold refused by a throttle mark
// its row with the reason the envelope assigns that refusal instead of failing the
// list around it.
func IsThrottled(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Kind == forgeapi.KindRateLimited && fe.Status != 0
}

// OperationExpired reports whether err is the operation's own bound
// ([Conn.withDeadline]) running out while ctx, the context the operation was called
// with, is still live. It is what lets a list reading row by row mark the rows it did
// not reach [forgeapi.PartialBudget] rather than fail; the caller's own deadline or
// cancellation still fails it.
func OperationExpired(ctx context.Context, err error) bool {
	return ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)
}

// Local re-exports the local-refusal shape for a family's own pre-request checks.
func Local(code, message string) *forgeapi.Error { return local(code, message) }

// local builds a refusal reached before any operation began: no operation, no
// family, no status and no diagnostic id, because none of the four exists for a
// validator to report.
func local(code, message string) *forgeapi.Error {
	return &forgeapi.Error{Code: code, Kind: forgeapi.KindUnknown, Message: message}
}

// ContextSentinel re-exports the context-sentinel test for a package that reads a
// transport failure before choosing its own answer.
func ContextSentinel(err error) error { return contextSentinel(err) }

// contextSentinel reports the context sentinel to return unchanged, because the
// error contract is three-way: nil, a *Error, or a context sentinel.
func contextSentinel(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	return nil
}

// upstreamError maps a non-2xx the instance answered, by family plus operation
// plus status plus selected headers rather than by status alone.
func (c *Conn) upstreamError(ctx context.Context, req *Request, resp *Response, started time.Time) *forgeapi.Error {
	answer := readRefusal(resp.Body)
	verdict := Verdict{Kind: forgeapi.KindNotFound, Code: forgeapi.CodeOwnerUnresolved}
	if req.OwnerStatus == 0 || resp.Status != req.OwnerStatus {
		verdict = c.verdict(req.Op, resp, &answer)
	}
	kind, code := verdict.Kind, verdict.Code
	q := c.quoterOf(resp)
	said := q.quote(answer.text(code))
	fe := c.answered(req.Op, code, kind, resp, said)
	fe.Needs = q.quote(verdict.Needs).String()
	fe.Secondary = kind == forgeapi.KindRateLimited && verdict.Secondary
	if kind == forgeapi.KindRateLimited {
		fe.RetryAfter = RetryAfter(resp.Header)
		if c.counters.RateLimited != nil {
			c.counters.RateLimited(c.family)
		}
	}
	c.log(ctx, req, exchange(req), resp.Status, code, fe.DiagID, kind, resp, started, said, false)
	return fe
}

// verdict is the family's reading of a refusal: its limit reader's, else its
// mapper's.
func (c *Conn) verdict(op string, resp *Response, answer *refusal) Verdict {
	if c.limit != nil {
		if limited, secondary := c.limit(resp.Status, resp.Header, resp.Body); limited {
			return Verdict{Kind: forgeapi.KindRateLimited, Secondary: secondary}
		}
	}
	member := Member{Error: answer.Error, Scope: answer.Scope, Class: c.classOf(answer.instanceText()), Unread: answer.unread}
	return c.mapper(op, resp.Status, resp.Header, member)
}

// AnswerFigures sets fe's Remaining, Reset and Pool from answer's own budget
// signal and pool, as the governor reads them off every answer, raw, the pool's
// name quoted by answer's quoter: what a limit holds is the consumer's to read
// from them and Secondary.
func AnswerFigures(fe *forgeapi.Error, answer *Response, signal budgetSignal, pool budgetPool) {
	quoted := pool
	if pool != nil {
		quoted = func(header http.Header) (string, int) {
			name, limit := pool(header)
			return answer.Quote(name).String(), limit
		}
	}
	figures(fe, answer.Header, signal, quoted)
}

// figures is [AnswerFigures] with pool's name already quoted.
func figures(fe *forgeapi.Error, header http.Header, signal budgetSignal, pool budgetPool) {
	fe.Remaining, fe.Reset = forgeapi.BudgetRemainingUnknown, time.Time{}
	if signal != nil {
		remaining, reset, ok := signal(header)
		if fe.Reset = reset; ok {
			fe.Remaining = remaining
		}
	}
	if pool != nil {
		fe.Pool, _ = pool(header)
	}
}

// classOf is the family's class for a refusal's message member, empty where the
// family reads none.
func (c *Conn) classOf(message string) string {
	if c.class == nil {
		return ""
	}
	return c.class(strings.TrimSpace(message))
}

// refusal is the part of a refusal's body this package reads: the instance's own
// message, and RFC 6750's error code, its description and the scope it names.
//
// The message is held as the raw value it arrived as, because GitLab answers it as
// a string, a list of strings or an object of field errors depending on the route,
// and a member decoded as one shape would fail the whole decode on the others,
// losing the error code beside it.
type refusal struct {
	Error       string          `json:"error"`
	Description string          `json:"error_description"`
	Scope       string          `json:"scope"`
	Message     json.RawMessage `json:"message"`
	unread      bool
}

// readRefusal decodes what a refusal's body states, the zero refusal where the
// body is not JSON, marked unread where the decode refused it.
func readRefusal(body []byte) refusal {
	var r refusal
	if err := Decode(body, &r); err != nil {
		return refusal{unread: DecodeRefused(err)}
	}
	return r
}

// text is upstream's own words for a refusal mapped to code, which the caller
// quotes at the emit site and nothing branches on.
//
// The instance's message member comes first, then RFC 6750's description, then
// its bare error code. A scope refusal reads the description first instead, since
// that is the text naming what the credential lacks and so the promise
// [forgeapi.CodeScopeInsufficient] makes: the instance's message stands in where no
// description came, and the error code only where neither did.
func (r *refusal) text(code string) string {
	instance := r.instanceText()
	if code == forgeapi.CodeScopeInsufficient {
		return r.scoped(cmp.Or(r.Description, instance, r.Error))
	}
	return cmp.Or(instance, r.scoped(cmp.Or(r.Description, r.Error)))
}

// instanceText is the message member as text: a string as it came, and any other
// shape as its canonical JSON, which keeps a field error's field name beside its
// complaint.
//
// The shape is decoded and re-encoded rather than compacted, so a secret it holds is
// spelled only as [jsonForm] spells it, whichever escapes the instance chose.
func (r *refusal) instanceText() string {
	if len(r.Message) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(r.Message, &text); err == nil {
		return text
	}
	dec := json.NewDecoder(bytes.NewReader(r.Message))
	dec.UseNumber()
	var shape any
	if err := dec.Decode(&shape); err != nil || shape == nil {
		return ""
	}
	text, err := canonicalJSON(shape)
	if err != nil {
		return ""
	}
	return text
}

// scoped is text led by the scope an RFC 6750 body names, so the bound the caller's
// message is cut to can never cut the scope off behind a long description.
func (r *refusal) scoped(text string) string {
	if r.Scope == "" {
		return text
	}
	return strings.TrimSpace("(scope: " + r.Scope + ") " + text)
}

// jsonForm is s as a JSON string's contents spell it in [canonicalJSON].
func jsonForm(s string) string {
	text, err := canonicalJSON(s)
	if err != nil {
		return s
	}
	return strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`)
}

// canonicalJSON is v encoded with no HTML escapes and no trailing newline.
func canonicalJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// log records one exchange [Conn.Do] had, or a refusal it reached instead, with the
// attempt, retry and duration of that request. cause is the line's error attribute,
// never a raw error, whose *url.Error would carry the full URL; failed marks the line
// a failure whatever its status.
func (c *Conn) log(ctx context.Context, req *Request, ex Exchange, status int, code, diag string, kind forgeapi.ErrorKind, answer *Response, started time.Time, cause Quoted, failed bool) {
	c.emit(ctx, req, &entry{
		answer: answer, ex: ex, code: code, diag: diag, cause: cause,
		sent: requestSlot(ctx).since(started), status: status, kind: kind, failed: failed,
	})
}

// entry is one per-request line. answer is the answer it records, nil for none,
// whose headers name the request id and whose quoter quotes them. operation adds
// the operation's own elapsed time, and undecoded the size and type of a body that
// did not decode.
type entry struct {
	answer    *Response
	ex        Exchange
	code      string
	diag      string
	cause     Quoted
	sent      tally
	status    int
	kind      forgeapi.ErrorKind
	failed    bool
	operation bool
	undecoded bool
}

// emit writes the line. It never carries a token, a URL's userinfo, a header value
// or an unbounded body. The transport and method are empty, and the attempt absent,
// on a line that describes no exchange ([Exchange]). The diagnostic id is retained
// only here, so it is on every failure line but a context sentinel's, which names no
// operation. A success the retry seam retried is logged at Info, so the retry's
// cause reaches a log at that level.
func (c *Conn) emit(ctx context.Context, req *Request, e *entry) {
	level := slog.LevelDebug
	switch {
	case e.status >= 400 || e.failed:
		level = slog.LevelWarn
	case e.sent.retriedOn.String() != "":
		level = slog.LevelInfo
	}
	var q *quoter
	var header http.Header
	if e.answer != nil {
		q, header = c.quoterOf(e.answer), e.answer.Header
	}
	attrs := []any{
		"op", req.Op,
		"family", c.family.String(),
		"instance", c.apiBase.Host,
		"transport", e.ex.arm,
		"status", e.status,
		"kind", e.kind.String(),
		"code", e.code,
		"diag_id", e.diag,
		"method", e.ex.method,
	}
	if e.ex != (Exchange{}) {
		attrs = append(attrs, "attempt", e.sent.attempt)
	}
	attrs = append(attrs,
		"page", max(req.Page, 1),
		"duration_ms", e.sent.elapsed.Milliseconds(),
		"cache", cacheNoted(ctx),
		"upstream_request_id", q.quote(upstreamRequestID(header)),
	)
	if e.cause.String() != "" {
		attrs = append(attrs, "error", e.cause)
	}
	if e.sent.retriedOn.String() != "" {
		attrs = append(attrs, "retried_on", e.sent.retriedOn)
	}
	if start, ok := ctx.Value(startKey{}).(time.Time); ok && e.operation {
		attrs = append(attrs, "op_elapsed_ms", time.Since(start).Milliseconds())
	}
	if e.undecoded && e.answer != nil {
		attrs = append(attrs, "content_type", q.quote(header.Get("Content-Type")), "body_bytes", len(e.answer.Body))
	}
	// A fresh context, because most of these lines describe a context that is
	// already done, and a handler that honours cancellation would drop them.
	c.logger.Log(context.Background(), level, "forgeapi request", attrs...)
}

// upstreamRequestIDHeaders is every name an in-scope product returns its own
// request id under, in the order the evidence rule reads them. A product that
// returns none leaves the attribute empty, which is not an omission.
var upstreamRequestIDHeaders = []string{"X-Request-Id", "X-GitHub-Request-Id", "X-Gitlab-Meta"}

// upstreamRequestID is the id the instance named for this exchange, as it named
// it, empty where it named none.
func upstreamRequestID(header http.Header) string {
	for _, name := range upstreamRequestIDHeaders {
		if v := header.Get(name); v != "" {
			return v
		}
	}
	return ""
}

// familyFields are the fields a family reads from a served answer. GitHub's 304
// omits Link (measured); [Response.Revalidated] tells the family so.
var familyFields = []httpcache.HeldField{
	{Name: "Link"},
	{Name: "X-Next-Page", Required: true},
	{Name: "X-Total-Count", Required: true},
	{Name: "X-Gitlab-Meta", Required: true},
	{Name: "X-Gitea-Version", Required: true},
	{Name: "X-Forgejo-Version", Required: true},
}

// ownedBody encodes v for the cache and copies it out of the encoder's backing
// array. A served 304 is decoded from this projection under the decode bounds,
// which it can exceed where the wire did not, since every row gains each member
// its type encodes; one [Decode] refuses is not kept, so the 304 is never
// refused where the 200 was answered.
func ownedBody(v any) ([]byte, error) {
	body, err := marshal(v)
	if err != nil {
		return nil, err
	}
	if err := Decode(body, new(checked)); err != nil {
		return nil, err
	}
	return bytes.Clone(body), nil
}

// checked is a destination that builds nothing, for a body read only for
// whether [Decode] accepts it.
type checked struct{}

func (*checked) UnmarshalJSON([]byte) error { return nil }

// shapeOf names the Go type a body decodes into, which is what the kept projection
// answers for.
func shapeOf(v any) string {
	return fmt.Sprintf("%T", v)
}

// cacheNoteKey carries the per-request record's cache attribute.
type cacheNoteKey struct{}

// The values of the record's cache attribute.
const (
	cacheMissed int32 = iota + 1
	cacheHit
)

func noteCache(ctx context.Context, v int32) {
	if note, ok := ctx.Value(cacheNoteKey{}).(*atomic.Int32); ok {
		note.Store(v)
	}
}

// cacheNoted is the record's cache attribute, as [httpcache.State] counts: hit for a
// read the held answer served, miss for any other cacheable read the instance
// answered in full, off for every other line, a failure in transit included.
func cacheNoted(ctx context.Context) string {
	note, ok := ctx.Value(cacheNoteKey{}).(*atomic.Int32)
	if !ok {
		return "off"
	}
	switch note.Load() {
	case cacheHit:
		return "hit"
	case cacheMissed:
		return "miss"
	}
	return "off"
}

// cacheable reports whether a request is a read the cache may revalidate: a GET of
// a REST route naming the value it decodes into, outside a write. A document is a
// POST; the cache leaves a no-store request uncached, and keeps nothing when off.
func cacheable(ctx context.Context, req *Request) bool {
	return req.Method == http.MethodGet && !req.Document && !writes(ctx) && req.Into != nil
}

// isValidator reports whether name is If-None-Match or If-Modified-Since, however
// it is cased.
func isValidator(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "If-None-Match", "If-Modified-Since":
		return true
	}
	return false
}

// carriesValidator reports whether h has a validator line with text under any
// name net/http sends it by; an empty line names nothing (RFC 9110 section 5.6.1).
func carriesValidator(h http.Header) bool {
	for name, lines := range h {
		if isValidator(name) && hasText(lines) {
			return true
		}
	}
	return false
}

// hasText reports whether any of a field's lines is not empty.
func hasText(lines []string) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return line != "" })
}
