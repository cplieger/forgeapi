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
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/callmark"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/core/jsonx"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/go/httpcache/v2"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/ssrf/v2"
)

const (
	// maxBodyBytes bounds one response body before it is decoded, so a hostile
	// or misconfigured instance cannot cost the process more than this. A page
	// of 100 GitHub issues whose texts are as long as GitHub takes, 65,536
	// characters of up to 4 bytes, fits: anybody can write those.
	maxBodyBytes = 32 << 20

	// maxFileBytes bounds a file's content where the caller names no bound.
	maxFileBytes = 8 << 20

	// maxDecodeElements is the element bound Decode gives jsonx, charged
	// against every array element and object member at every depth, so a body
	// that is array-heavy or deeply nested is refused before the decode builds
	// it.
	maxDecodeElements = 100_000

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

	// schemeSOCKS5 is the SOCKS scheme a proxy may speak besides those two;
	// schemeSOCKS5H is refused by name, since its proxy resolves the forge.
	schemeSOCKS5  = "socks5"
	schemeSOCKS5H = "socks5h"
)

// errorMapper is how a family states its own error mapping. Mapping is by family plus
// operation plus status plus selected headers, never by status alone, so the
// family that knows those cells supplies the function and this package owns
// everything around it.
//
// member is what the body states; a mapper chooses the code from its
// machine-readable members only.
type errorMapper func(op string, status int, header http.Header, member Member) Verdict

// Member is the machine-readable part of a refusal's body: RFC 6750's error code
// and the scope it names, each empty where the body carries none, and Class, the
// family's name for the message member as [Options.MessageClass] answers it.
// Says is RFC 6750's description, else the message member, which a mapper reads
// only for the requirement a code it chose names. Unread reports a body the
// decode refused ([limits.DecodeRefused]), whose members are unknown rather
// than absent.
type Member struct {
	Error  string
	Scope  string
	Class  string
	Says   string
	Unread bool
}

// Verdict is a family's reading of one refusal: the code and kind the caller
// branches on, what the forge says the call needs, which becomes
// [Failure.Needs], and whether a rate limit is GitHub's secondary one,
// which becomes [Failure.Secondary].
type Verdict struct {
	Code      string
	Needs     []string
	Kind      codes.Kind
	Form      Form
	Secondary bool
}

// limitReader is how a family reads whether a refusal is its product's rate
// limit, and a secondary one, from the whole answer, where its body decides
// that.
type limitReader func(status int, header http.Header, body []byte) (limited, secondary bool)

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
type Conn struct {
	logger         *slog.Logger
	credential     Credential
	mapper         errorMapper
	limit          limitReader
	class          func(message string) string
	refused        func(status int, member Member) bool
	apiBase        *url.URL
	web            *url.URL
	wire           *wires
	store          *Conn
	read           *http.Client
	mutate         *http.Client
	gov            *governor
	registry       *Registry
	cache          *httpcache.Cache
	counters       Counters
	headers        []Header
	pin            atomic.Pointer[VersionPin]
	witness        atomic.Int32
	witnessHeader  string
	quotes         *quoter
	recent         recentTokens
	budget         Bounds
	readSlots      chan struct{}
	writeSlots     chan struct{}
	family         Product
	mutations      bool
	credentialless bool
	mu             sync.Mutex
	lastMutate     time.Time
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
	Limit      limitReader
	PoolParent budgetParent
	// Registry is the process's accounts, which every client of one quota
	// shares; nil gives the connection accounts of its own.
	Registry      *Registry
	DeriveAPIBase func(web *url.URL) string
	Clock         func() time.Time
	// MessageClass names the class of a refusal's message member, trimmed of
	// space, that its mapper reads in [Member.Class], empty for a message it does
	// not read; no other message text reaches the mapper. Nil reads none.
	MessageClass func(message string) string
	// Refused reports an answer the family maps as a refusal even at a status
	// its request reads as an answer, before the request's own reading; nil
	// reports none.
	Refused func(status int, member Member) bool
	// Resolver answers the names the transport resolves, the system's where
	// nil. Only a test sets it, to name a forge and a proxy no DNS holds.
	Resolver ssrf.Resolver
	// Witness is the header the connection's first answer must carry, set for
	// a pinned family or known instance whose product names itself on every
	// answer; empty checks nothing.
	Witness string
	// FixedHosts are the hosts a proxy tunnel names rather than a checked
	// address, so a proxy allowing by name admits them. They are compiled in;
	// a host from a setting, a request or an answer here would reach the
	// proxy unchecked.
	FixedHosts []string
	// StoreHost is the host the forge keeps files on that its answers name by
	// address, compiled in as FixedHosts are; empty where it keeps none
	// ([Conn.ReadStored]).
	StoreHost string
	Family    Product
	// FreeNotModified says the product bills nothing for a not-modified answer to
	// an authorized conditional request, as its spec.Revalidations row states.
	FreeNotModified bool
	// Credentialless opens a connection with neither a credential nor the
	// anonymous posture, for a credential's own exchanges, which carry their
	// secret in the request: [Conn.Do] refuses every request on it that does
	// not declare [Request.NoCredential].
	Credentialless bool
}

// Open validates one connection and builds its request core. It performs no I/O:
// what it refuses is a client it could not run honestly, and each refusal carries
// its own code so a consumer names the remedy rather than showing a warning.
func Open(conn *Config, set *Settings, opts *Options) (*Conn, error) {
	c, chain, err := newConn(conn, set, opts)
	if err != nil {
		return nil, err
	}
	c.retryClients(chain, set)
	return c, nil
}

// newConn is [Open] up to the retry layer: the validated connection and the
// per-attempt chain each retry client sends through.
func newConn(conn *Config, set *Settings, opts *Options) (*Conn, http.RoundTripper, error) {
	if fe := checkMode(set, opts); fe != nil {
		return nil, nil, fe
	}
	if err := checkBudget(set); err != nil {
		return nil, nil, err
	}
	if !ValidCursor(Cursor(set.RotationCursor)) {
		return nil, nil, local(codes.CursorInvalid, "rotation cursor is not well formed")
	}
	web, err := parseBase(conn.WebBaseURL, set)
	if err != nil {
		return nil, nil, err
	}
	if headerErr := CheckHeaders(conn.Headers); headerErr != nil {
		return nil, nil, headerErr
	}
	if fe := checkAnonymous(conn, set); fe != nil {
		return nil, nil, fe
	}
	apiBase, err := resolveAPIBase(conn, web, set, opts)
	if err != nil {
		return nil, nil, err
	}
	tlsCfg, err := buildTLS(conn)
	if err != nil {
		return nil, nil, err
	}
	// The store finds its own way out of what the caller stated, so it comes first.
	store, err := openStore(conn, set, opts)
	if err != nil {
		return nil, nil, err
	}
	proxy, conn, err := wayOut(conn, set, tlsCfg.RootCAs, web, apiBase)
	if err != nil {
		return nil, nil, err
	}

	wire := newWires(conn, set, opts, allowedPorts(set, web, apiBase), tlsCfg, proxy)

	base := http.RoundTripper(wire)
	if set.WireTransport != nil {
		base = httpclient.WitnessSend(set.WireTransport)
	}
	if set.WireTap != nil {
		base = tapped{next: base, tap: set.WireTap}
	}
	base = wireBody{next: base}
	// The price counter sits at the wire, beneath the retry round tripper, which
	// is the only position that sees what a call SENT rather than what it was
	// answered: a repeated attempt spends the user's quota exactly as an answered
	// one does.
	base = pricedTransport{next: base, freeNotModified: opts.FreeNotModified}
	base = httpcache.Guard(base)

	c := &Conn{
		logger:     loggerOf(set),
		credential: set.Credential,
		mapper:     opts.Mapper,
		limit:      opts.Limit,
		class:      opts.MessageClass,
		refused:    opts.Refused,
		apiBase:    apiBase,
		web:        web,
		wire:       wire,
		store:      store,
		counters:   set.Counters,
		// The header list is COPIED, as the CA and key material is, so the
		// validated set cannot change under a live connection: the caller keeps
		// the backing array of the slice it passed, and an entry rewritten there
		// would reach the wire with a name the constructor refuses, applied after
		// the credential and therefore able to replace it.
		headers:        slices.Clone(conn.Headers),
		quotes:         connectionQuoter(conn.Headers, conn.ProxyUsername, conn.ProxyPassword),
		budget:         set.Bounds,
		readSlots:      make(chan struct{}, set.Bounds.ReadConcurrency),
		writeSlots:     make(chan struct{}, set.Bounds.MutationConcurrency),
		family:         opts.Family,
		mutations:      set.Mutations,
		registry:       opts.Registry,
		witnessHeader:  opts.Witness,
		credentialless: opts.Credentialless,
	}
	c.witness.Store(witnessFirst(opts.Witness))
	c.gov = newGovernor(set, &c.counters, opts.Family, opts.Clock, opts.PoolParent)
	c.gov.bound.Store(c.firstBinding(set, web))
	c.cache = httpcache.New(httpcache.Config{Held: familyFields, MaxBytes: cmp.Or(set.ReadCacheBytes, -1), FreeNotModified: opts.FreeNotModified})

	// The attempt hook sits beneath the retry layer, so it sees one call per
	// attempt, and above the cache guard, so a 304 the cache serves is still the
	// wire's 304 to it.
	return c, hooked{next: base, conn: c, hook: set.AttemptHook}, nil
}

// retryClients builds the read and write clients over chain, the per-attempt
// round tripper [newConn] answered.
func (c *Conn) retryClients(chain http.RoundTripper, set *Settings) {
	policy := c.redirectPolicy(set)
	c.read = httpclient.NewRetry(chain, policy, httpclient.TransportConfig{
		MaxAttempts:        set.Bounds.Retries + 1,
		RetryNonIdempotent: true,
		CheckRetry:         retryCheck,
		OnRetry:            c.onRetry,
	})
	c.mutate = httpclient.NewRetry(chain, policy, httpclient.TransportConfig{
		MaxAttempts: -1,
		CheckRetry:  retryCheck,
		OnRetry:     c.onRetry,
	})
}

func (c *Conn) onRetry(attempt int, req *http.Request, resp *http.Response, err error) {
	ctx := context.Background()
	if req != nil {
		ctx = req.Context()
		requestSlot(ctx).retried(attempt, retriedOn(resp, err))
	}
	if c.counters.Retried != nil {
		op := own(opFrom(req))
		observe.Emit(ctx, func() { c.counters.Retried(c.family, op) })
	}
}

// retriedOn names what an attempt the retry seam retried failed on: its status, or
// its transport error's one word, or where that has none its code.
func retriedOn(resp *http.Response, err error) Quoted {
	if err != nil {
		v := failureOf(err)
		return own(cmp.Or(v.word, v.code))
	}
	return own(strconv.Itoa(resp.StatusCode))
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

// carriedKey carries one send's [carried] to every attempt beneath it.
type carriedKey struct{}

// carried is one send's authentication, chosen before any token is asked for,
// and the token its latest attempt carried. Its attempts run one at a time on
// the caller's goroutine, so it needs no lock.
type carried struct {
	prepare       func(*http.Request) *http.Request
	token         masked.Secret
	authenticated bool
}

func withCarried(ctx context.Context, c *carried) context.Context {
	return context.WithValue(ctx, carriedKey{}, c)
}

func carriedOn(ctx context.Context) *carried {
	c, _ := ctx.Value(carriedKey{}).(*carried)
	return c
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

// Priced is ctx carrying a call's price, the one it already carries or a
// new one, so a later [Call] on it and an operation [Nested] in it count in
// one price.
func Priced(ctx context.Context) context.Context { return withPrice(ctx) }

// Nested is ctx starting an operation deadline of its own, so its bound is
// spent by it alone; its price is ctx's.
func Nested(ctx context.Context) context.Context {
	return context.WithValue(ctx, startKey{}, time.Now())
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

// preflightsKey carries one call's preflight allowance.
type preflightsKey struct{}

// Preflights gives the call under ctx an allowance of n preflight attempts, the
// count its operation's row declares. Each [ExchangePreflight] attempt, a retry
// or 401 replay included, spends one and passes the mutation reserve; one past
// the allowance is held at the reserve like a read. A ctx already carrying an
// allowance is returned unchanged, so a nested call cannot raise it.
func Preflights(ctx context.Context, n int) context.Context {
	if _, ok := ctx.Value(preflightsKey{}).(*atomic.Int64); ok {
		return ctx
	}
	left := &atomic.Int64{}
	left.Store(int64(max(n, 0)))
	return context.WithValue(ctx, preflightsKey{}, left)
}

// returnPreflight gives back one preflight [takePreflight] spent on an attempt
// that was never sent.
func returnPreflight(ctx context.Context) {
	if left, ok := ctx.Value(preflightsKey{}).(*atomic.Int64); ok {
		left.Add(1)
	}
}

// preflighted reports a call given a preflight allowance ([Preflights]),
// whose writes rely on what its preflights read.
func preflighted(ctx context.Context) bool {
	_, ok := ctx.Value(preflightsKey{}).(*atomic.Int64)
	return ok
}

// takePreflight spends one of ctx's preflight allowance, and reports false
// where ctx carries none or it is spent.
func takePreflight(ctx context.Context) bool {
	left, ok := ctx.Value(preflightsKey{}).(*atomic.Int64)
	if !ok {
		return false
	}
	for {
		n := left.Load()
		if n <= 0 {
			return false
		}
		if left.CompareAndSwap(n, n-1) {
			return true
		}
	}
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
// never built is never counted. An attempt that failed with no answer still counts,
// but where nothing of it left.
type pricedTransport struct {
	next            http.RoundTripper
	freeNotModified bool
}

func (t pricedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	var costs bool
	if err != nil {
		costs = !httpclient.Unsent(err) || errors.Is(err, errThirdDial)
	} else {
		// A wire of the app's own may have sent another request than this one.
		costs = billed(t.freeNotModified, cmp.Or(resp.Request, r), resp.StatusCode)
	}
	if counter := priceOf(r.Context()); counter != nil && costs {
		counter.Add(1)
	}
	if free, ok := r.Context().Value(freeKey{}).(*atomic.Bool); ok {
		free.Store(!costs)
	}
	return resp, err
}

// freeKey carries where an attempt learns that its answer cost nothing: only
// beneath the cache's guard does a request show whether it was conditional.
type freeKey struct{}

func tellsFree(ctx context.Context) (context.Context, *atomic.Bool) {
	free := &atomic.Bool{}
	return context.WithValue(ctx, freeKey{}, free), free
}

// billed reports whether the product counts an answer of status to r against
// its budget: every answer, save a not-modified answer to an authorized
// conditional request on a product that bills none.
func billed(freeNotModified bool, r *http.Request, status int) bool {
	return !freeNotModified || status != http.StatusNotModified || !carriesValidator(r.Header) || r.Header.Get("Authorization") == ""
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
//   - a dial timeout: a second one ends as the operation's own deadline, so
//     the caller would read that rather than CodeUnreachable.
func retryCheck(ctx context.Context, resp *http.Response, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		if sentNowhere(err) {
			return false, nil
		}
		if own, ok := errors.AsType[*Failure](err); ok {
			return own.Retryable, nil
		}
		if contextSentinel(err) != nil {
			return false, nil
		}
		kind := failureOf(err).kind
		return Retryable(kind, 0), nil
	}
	if check := bodyCheckOn(ctx); check.cause() != nil || check.tooLarge() {
		return false, nil
	} else if check.cutShort() {
		return Retryable(codes.KindTransient, 0), nil
	}
	switch resp.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true, nil
	}
	return false, nil
}

// sentNowhere reports an attempt the hook refused, the governor held or its
// credential refused, none of which another attempt would change.
func sentNowhere(err error) bool {
	_, refused := errors.AsType[*refusedAttemptError](err)
	_, held := errors.AsType[*heldAttemptError](err)
	_, unsent := errors.AsType[*unsentAttemptError](err)
	return refused || held || unsent
}

// loggerOf is the injected logger with the documented fallback. This library
// supervises rather than computes, so it emits, and a nil option means the
// default sink rather than silence.
func loggerOf(set *Settings) *slog.Logger {
	if set.Logger != nil {
		return set.Logger
	}
	return slog.Default()
}

// checkBudget refuses a negative value on any budget knob, which is the one
// arithmetic a resolved budget cannot carry.
func checkBudget(set *Settings) error {
	b := set.Bounds
	negatives := []int{b.ListPages, b.StatusPages, b.StatusReadsPerInterval, b.Retries, b.ReadConcurrency, b.MutationConcurrency, set.MutationReserve}
	for _, n := range negatives {
		if n < 0 {
			return local(codes.BudgetInvalid, "a budget option is negative")
		}
	}
	durations := []time.Duration{b.OperationTimeout, b.StatusTimePerInterval, b.MutationInterval}
	for _, d := range durations {
		if d < 0 {
			return local(codes.BudgetInvalid, "a budget duration is negative")
		}
	}
	if set.ReadCacheBytes < 0 {
		return local(codes.BudgetInvalid, "the read cache bound is negative")
	}
	if b.ReadConcurrency == 0 || b.MutationConcurrency == 0 {
		return local(codes.BudgetInvalid, "a concurrency limit of zero admits no request")
	}
	return nil
}

// parseBase reads the connection's web base URL, refusing at entry the one form
// whose browser reading differs from net/url's and any form but an origin and a
// path, then the two postures a connection has to state for itself.
func parseBase(raw string, set *Settings) (*url.URL, error) {
	if raw == "" {
		return nil, local(codes.ConnectionInvalid, "no web base URL")
	}
	if urlform.Classify(raw).Class != urlform.ClassAbsolute {
		return nil, local(codes.ConnectionInvalid, "web base URL is not an absolute scheme-and-host URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, local(codes.ConnectionInvalid, "web base URL does not parse")
	}
	if !originAndPath(u, raw) {
		return nil, local(codes.ConnectionInvalid, "base URL carries userinfo, a query or a fragment: a base is an origin and a path")
	}
	if !asciiHost(u) {
		return nil, local(codes.ConnectionInvalid, "base URL's host is not in its ASCII (punycode) form")
	}
	if _, fe := basePath(u); fe != nil {
		return nil, local(codes.ConnectionInvalid, "base URL's path is ambiguous: "+fe.Message.String())
	}
	switch u.Scheme {
	case schemeHTTPS:
	case schemeHTTP:
		if !set.PlaintextHTTP {
			return nil, local(codes.PlaintextRefused, "instance URL is plaintext and this connection did not opt in")
		}
	default:
		return nil, local(codes.ConnectionInvalid, "instance URL carries a scheme this library does not speak")
	}
	if !set.PrivateAddresses && !publicHost(u.Hostname()) {
		return nil, local(codes.PrivateAddressRefused, "instance host is private or single label and this connection did not opt in")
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
func resolveAPIBase(conn *Config, web *url.URL, set *Settings, opts *Options) (*url.URL, error) {
	raw := conn.APIBaseURL
	if raw == "" && opts.DeriveAPIBase != nil {
		raw = opts.DeriveAPIBase(web)
	}
	if raw == "" {
		return nil, local(codes.ConnectionInvalid, "no API base URL and none could be derived")
	}
	u, err := parseBase(raw, set)
	if err != nil {
		return nil, err
	}
	u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/"), strings.TrimSuffix(u.RawPath, "/")
	return u, nil
}

// CheckHeaders refuses a malformed entry and a name something beneath the
// consumer writes, naming the header rather than dropping it: an operator whose
// setting was ignored believes something false about their traffic.
func CheckHeaders(headers []Header) error {
	reserved := ReservedHeaders()
	for _, h := range headers {
		if h.Name == "" || !validFieldName(h.Name) || !validFieldValue(h.Value.Reveal()) {
			return local(codes.ConnectionInvalid, "a header entry is not a well-formed field name and value")
		}
		for _, r := range reserved {
			if EqualASCIIFold(h.Name, r) {
				return &Failure{Code: codes.HeaderReserved, Message: own("header " + h.Name + " is written beneath the consumer")}
			}
		}
	}
	return nil
}

// validFieldName holds name to RFC 9110's token, so a mistyped name is refused
// here rather than failing at the wire as if the instance were unreachable.
func validFieldName(name string) bool {
	for i := range len(name) {
		if !tokenByte(name[i]) {
			return false
		}
	}
	return name != ""
}

func tokenByte(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", b) >= 0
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
func buildTLS(conn *Config) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(conn.CABytes) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(conn.CABytes) {
			return nil, local(codes.ConnectionInvalid, "CA bytes carry no PEM certificate")
		}
		cfg.RootCAs = pool
	}
	switch {
	case len(conn.ClientCert) > 0 && !conn.ClientKey.IsZero():
		pair, err := tls.X509KeyPair(conn.ClientCert, []byte(conn.ClientKey.Reveal()))
		if err != nil {
			return nil, local(codes.ConnectionInvalid, "client certificate and key do not form a pair")
		}
		cfg.Certificates = []tls.Certificate{pair}
	case len(conn.ClientCert) > 0 || !conn.ClientKey.IsZero():
		return nil, local(codes.ConnectionInvalid, "client certificate pair is half present")
	}
	return cfg, nil
}

// CheckProxy refuses the proxy statement [Open] refuses.
func CheckProxy(conn *Config) error {
	_, err := proxyFor(conn)
	return err
}

// proxyFor turns this connection's proxy statement into the transport's proxy
// function. The environment's proxy variables are consulted nowhere in this
// stack, so the connection record is the whole truth about where its traffic
// goes, and a URL the transport would refuse at every dial is refused here
// rather than dropped to a direct dial.
//
// The credentials join the URL only inside the returned function, rebuilt at
// each call, because the transport reads a proxy's login from its userinfo.
func proxyFor(conn *Config) (func(*http.Request) (*url.URL, error), error) {
	if conn.Proxy == "" {
		if conn.ProxyUsername != "" || !conn.ProxyPassword.IsZero() {
			return nil, local(codes.ConnectionInvalid, "proxy credentials are set with no proxy to send them to")
		}
		return nil, nil
	}
	u, err := url.Parse(conn.Proxy)
	if err != nil || u.Host == "" {
		return nil, local(codes.ConnectionInvalid, "proxy URL does not parse")
	}
	if u.User != nil {
		return nil, local(codes.ConnectionInvalid, "proxy URL carries userinfo, which ProxyUsername and ProxyPassword hold instead")
	}
	if err := ssrf.CheckProxyURL(u); err != nil {
		return nil, proxyURLRefusal(u.Scheme)
	}
	if err := checkProxyCredentials(u, conn.ProxyUsername, conn.ProxyPassword); err != nil {
		return nil, err
	}
	username, password := conn.ProxyUsername, conn.ProxyPassword
	return func(*http.Request) (*url.URL, error) {
		withUser := *u
		if username != "" {
			withUser.User = url.UserPassword(username, password.Reveal())
		}
		return &withUser, nil
	}, nil
}

// errPlaintextProxied fails a dial whose proxy would read what it carries.
var errPlaintextProxied = errors.New("forgeapi: a proxy for a server over plain http")

// wayOut is the proxy of conn: its own, verified against roots, its anchors, or else the
// machine's, verified against the machine's. It answers conn with the login of that one.
// A replaced wire has a way of its own.
func wayOut(conn *Config, set *Settings, roots *x509.CertPool, bases ...*url.URL) (proxyWay, *Config, error) {
	ask, err := proxyFor(conn)
	if err != nil || ask != nil || set.Proxy == nil || set.WireTransport != nil {
		return proxyWay{ask: ask, roots: roots}, conn, err
	}
	conn, err = behindProxy(conn, set.Proxy, bases...)
	return proxyWay{ask: func(r *http.Request) (*url.URL, error) {
		// Asked again for each dial, it may answer other than it did at Open.
		u, failed := set.Proxy(r)
		if failed == nil && u != nil && r.URL.Scheme != schemeHTTPS {
			return nil, errPlaintextProxied
		}
		return u, failed
	}}, conn, err
}

// behindProxy is conn with the login of the machine's proxy, which ask names for the bases, so
// that the login is protected on the wire and quoted in no error. The connection is refused
// where ask names no proxy the transport can use, and where that proxy would read what goes
// to a base over plain http.
func behindProxy(conn *Config, ask func(*http.Request) (*url.URL, error), bases ...*url.URL) (*Config, error) {
	with := *conn
	for _, base := range bases {
		u, err := ask(&http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/"}, Host: base.Host, Header: http.Header{}})
		switch {
		case err != nil || u != nil && u.Host == "":
			return nil, local(codes.ConnectionInvalid, "the machine's proxy settings name no usable proxy")
		case u == nil:
			continue
		case base.Scheme != schemeHTTPS:
			return nil, local(codes.ConnectionInvalid, "the machine's proxy would read the token on its way to a server over plain http: use https there, or except the server from the proxy")
		}
		if err := ssrf.CheckProxyURL(u); err != nil {
			return nil, proxyURLRefusal(u.Scheme)
		}
		if u.User != nil {
			password, _ := u.User.Password()
			with.ProxyUsername, with.ProxyPassword = u.User.Username(), masked.NewSecret(password)
		}
	}
	return &with, nil
}

// proxyURLRefusal is the refusal of a proxy URL [ssrf.CheckProxyURL] refuses,
// in words that name the rule and never the URL. A socks5h proxy is named apart
// because it resolves the forge's name itself, past the address check.
func proxyURLRefusal(scheme string) *Failure {
	switch scheme {
	case schemeHTTP, schemeHTTPS, schemeSOCKS5:
		return local(codes.ConnectionInvalid, "proxy URL is not scheme://host[:port] with a port from 1 to 65535 and a host that is an address without a zone or an ASCII DNS name whose last label is not a number")
	case schemeSOCKS5H:
		return local(codes.ConnectionInvalid, "a socks5h proxy resolves the forge's name itself, past the address check; use socks5")
	default:
		return local(codes.ConnectionInvalid, "proxy URL carries a scheme this library does not proxy over")
	}
}

// checkProxyCredentials refuses proxy credentials the transport will not send: a
// password with no username, which the dial would drop; a control character in
// Basic credentials to an http or https proxy (RFC 7617 section 2); and what
// [ssrf.CheckProxyURL] refuses of the URL the dial will send, with its userinfo:
// a colon in a Basic user-id, or a SOCKS5 username or password over 255 octets
// (RFC 1929).
func checkProxyCredentials(u *url.URL, username string, password masked.Secret) error {
	if username == "" {
		if !password.IsZero() {
			return local(codes.ConnectionInvalid, "proxy password is set with no username")
		}
		return nil
	}
	text := password.Reveal()
	basic := u.Scheme == schemeHTTP || u.Scheme == schemeHTTPS
	if basic && strings.ContainsFunc(username+text, isControl) {
		return local(codes.ConnectionInvalid, "proxy username or password carries a control character, which Basic credentials cannot")
	}
	withUser := *u
	withUser.User = url.UserPassword(username, text)
	if ssrf.CheckProxyURL(&withUser) == nil {
		return nil
	}
	if basic {
		return local(codes.ConnectionInvalid, "proxy username carries a colon, which Basic credentials cannot")
	}
	return local(codes.ConnectionInvalid, "proxy username or password is over the 255 octets SOCKS5 carries")
}

// isControl is RFC 5234's CTL.
func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// addressPolicy is this connection's address verdict, taken at the socket inside
// the transport's own control hook, which is where containment lives. The layer
// beneath logs each refusal through the connection's logger by [dialLogger];
// [countRefusals] counts it.
func addressPolicy(set *Settings) ssrf.AddressPolicy {
	if set.PrivateAddresses {
		return func(netip.Addr) bool { return true }
	}
	return ssrf.IsPublicAddr
}

// proxyWay is the proxy of a connection, nil in ask for none: the one ask names for a server,
// and the anchors an https proxy is verified against, nil for the system's.
type proxyWay struct {
	ask   func(*http.Request) (*url.URL, error)
	roots *x509.CertPool
}

// newWire is one of the connection's http.Transports: ssrf's dial under this
// connection's address policy and ports, through its proxy when one is set,
// with the dial bound on every dial path, and protected where it is to carry
// a secret ([protectWire]).
func newWire(set *Settings, opts *Options, ports []uint16, tlsCfg *tls.Config, proxy proxyWay, protected bool) *http.Transport {
	dialOpts := []ssrf.TransportOption{
		ssrf.WithAddressPolicy(addressPolicy(set)),
		ssrf.WithAllowedPorts(ports...),
		ssrf.WithDialer(&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}),
		ssrf.WithLogger(dialLogger(set.Logger)),
		ssrf.WithResolver(opts.Resolver),
	}
	if proxy.ask != nil {
		// The proxy is shown no client certificate, which is the forge's alone.
		dialOpts = append(dialOpts,
			ssrf.WithProxy(proxy.ask),
			ssrf.WithProxyTLS(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: proxy.roots}),
			ssrf.WithFixedHosts(opts.FixedHosts...),
		)
	}
	wire := ssrf.SafeTransport(dialOpts...)
	// Each wire takes its own copy: Go's HTTP/2 setup adds "h2" to the
	// config's NextProtos, which would make a later HTTP/1 wire offer it.
	wire.TLSClientConfig = tlsCfg.Clone()
	wire.TLSHandshakeTimeout = handshakeTimeout
	wire.ResponseHeaderTimeout = headerTimeout
	wire.MaxIdleConnsPerHost = set.Bounds.ReadConcurrency + set.Bounds.MutationConcurrency
	if protected {
		protectWire(wire, loggerOf(set))
	}
	// Under a proxy net/http dials https through DialTLSContext alone, so the
	// bound wraps both; each wrapper calls through to the transport's own dial,
	// which carries the address and port checks.
	wire.DialContext = boundDials(countRefusals(wire.DialContext, &set.Counters, opts.Family))
	if wire.DialTLSContext != nil {
		wire.DialTLSContext = boundDials(countRefusals(wire.DialTLSContext, &set.Counters, opts.Family))
	}
	return wire
}

// allowedPorts is this connection's port set: the explicit port each of its
// bases carries, the API base's on a split-host connection too, plus the
// default port of every scheme the connection permits, so a plaintext
// instance answering a redirect to https can work at all.
//
// The socket and every redirect hop are held to it. A proxy's own port is
// outside it: the transport dials the proxy itself, unjudged by this set, so
// adding that port would only open it to the forge and to a hop.
func allowedPorts(set *Settings, bases ...*url.URL) []uint16 {
	ports := []uint16{443}
	if set.PlaintextHTTP {
		ports = append(ports, 80)
	}
	for _, base := range bases {
		if n, err := strconv.ParseUint(base.Port(), 10, 16); err == nil && !slices.Contains(ports, uint16(n)) {
			ports = append(ports, uint16(n))
		}
	}
	return ports
}

// checkMode refuses a client naming neither a credential nor an anonymous
// connection, so a forgotten credential never reads as an anonymous one, and
// a client naming both.
func checkMode(set *Settings, opts *Options) *Failure {
	switch {
	case opts.Credentialless && (set.Credential != nil || set.Anonymous):
		return local(codes.ConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous")
	case opts.Credentialless:
	case set.Credential == nil && !set.Anonymous:
		return local(codes.ConnectionInvalid, "the connection sets neither Credential nor Anonymous")
	case set.Credential != nil && set.Anonymous:
		return local(codes.ConnectionInvalid, "the connection sets both Credential and Anonymous")
	}
	return nil
}

// checkAnonymous refuses an anonymous connection carrying a header, a client
// certificate or a proxy login, naming the field: a gateway can map any of
// them to an account, which would read as anonymous while it is not.
func checkAnonymous(conn *Config, set *Settings) *Failure {
	if !set.Anonymous {
		return nil
	}
	var field string
	switch {
	case len(conn.Headers) > 0:
		field = "Headers"
	case len(conn.ClientCert) > 0:
		field = "ClientCert"
	case !conn.ClientKey.IsZero():
		field = "ClientKey"
	case conn.ProxyUsername != "":
		field = "ProxyUsername"
	case !conn.ProxyPassword.IsZero():
		field = "ProxyPassword"
	default:
		return nil
	}
	return local(codes.ConnectionInvalid, "an anonymous connection carries no headers, client certificate or proxy login: "+field+" is set")
}

// BudgetState is the governor's state for this connection, read-only and never
// written from outside.
func (c *Conn) BudgetState() Budget {
	state := c.gov.state()
	state.ReadCache = c.cache.State()
	return state
}

// Bind makes the client's quota known as the kind's account id on its
// instance, joining the account the registry holds for it. A client whose
// quota is already known keeps it.
func (c *Conn) Bind(kind QuotaKind, id int64) {
	q := Quota{Instance: c.gov.quota().Instance, Kind: kind, ID: id}
	c.gov.join(q, c.registry.account(q))
}

// firstBinding is the account a client's first attempt is admitted on: the
// instance's anonymous account, the one its credential names before any token
// ([Accounted]), or else a pending account of its own.
func (c *Conn) firstBinding(set *Settings, web *url.URL) *binding {
	q := Quota{Instance: instanceOf(web) + set.InstanceMount, Kind: QuotaAnonymous}
	if !set.Anonymous {
		q.Kind = QuotaPending
		if a, ok := set.Credential.(Accounted); ok {
			q.Kind, q.ID = a.Account()
		}
	}
	if q.Kind == QuotaPending {
		return &binding{acct: newQuotaAccount(), quota: pendingQuota(q.Instance)}
	}
	return &binding{acct: c.registry.account(q), quota: q}
}

// Logger is the injected logger, for the family's own lines.
func (c *Conn) Logger() *slog.Logger { return c.logger }

// Counters is the consumer's counter set.
func (c *Conn) Counters() Counters { return c.counters }

// Budget is the resolved budget.
func (c *Conn) Budget() Bounds { return c.budget }

// WebBase is the connection's web base URL, which is where a document served at
// the instance root rather than under the API root lives.
func (c *Conn) WebBase() *url.URL { return c.web }

// APIBase is the connection's API root, the one the connection named or the one its
// family derived, which is where a document served BESIDE the REST routes lives.
func (c *Conn) APIBase() *url.URL { return c.apiBase }

// Beside is the address of path on api's origin in place of root, the segments api's
// path ends with once each is decoded, the mount before them spelled as api escapes
// it. ok is false for an api whose path does not end with root's segments.
func Beside(api *url.URL, root, path string) (string, bool) {
	segments := strings.Split(strings.TrimSuffix(api.EscapedPath(), "/"), "/")
	want := strings.Split(strings.TrimPrefix(root, "/"), "/")
	cut := len(segments) - len(want)
	if cut < 1 {
		return "", false
	}
	for i, segment := range segments[cut:] {
		if decoded, err := url.PathUnescape(segment); err != nil || decoded != want[i] {
			return "", false
		}
	}
	return wireOrigin(api) + strings.Join(segments[:cut], "/") + path, true
}

// wireOrigin is u's scheme and host as a URL spells them, a zone in an IPv6 host
// escaped as it must be on the wire.
func wireOrigin(u *url.URL) string { return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String() }

// UnderAPI is the path an absolute address names beneath this connection's API
// root, as the one path comparison reads it ([pathSegments]), and whether it
// names one: a host outside ASCII or another origin, compared as the redirect
// policy compares them, a path outside the root, or a path the comparison
// refuses names nothing here.
func (c *Conn) UnderAPI(address string) (string, bool) { return under(c.apiBase, address, nil) }

// EndedUnderAPI is [Conn.UnderAPI]'s reading of where resp's exchange ended,
// which keeps the %2F the request's builder wrote ([declared.keptSlashes]).
func (c *Conn) EndedUnderAPI(resp *Response) (string, bool) {
	return under(c.apiBase, resp.Ended, resp.endedSlashes)
}

// UnderWeb is the path address names beneath this connection's web base, as
// [Conn.UnderAPI] reads one beneath the API root.
func (c *Conn) UnderWeb(address string) (string, bool) { return under(c.web, address, nil) }

// under is the path address names beneath base, as [Conn.UnderAPI] reads it.
func under(base *url.URL, address string, slashes []int) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || !asciiHost(u) || originOf(u) != originOf(base) {
		return "", false
	}
	root, rootFailed := basePath(base)
	path, pathFailed := pathSegments(u.EscapedPath(), slashes)
	if rootFailed != nil || pathFailed != nil || len(path) == len(root) || !pathUnder(path, root) {
		return "", false
	}
	return "/" + strings.Join(path[len(root):], "/"), true
}

// ForgeIDIn is the repository forge id where resp's exchange ended, as
// [Conn.forgeIDAt] reads one.
func (c *Conn) ForgeIDIn(resp *Response) int64 { return c.forgeIDAt(resp.Ended, resp.endedSlashes) }

// forgeIDAt is the repository forge id an address names, 0 where it names none:
// only an instance route under the API root, as the one path comparison reads
// it with slashes, names one (/repositories/{id} on GitHub, /projects/{id} on
// GitLab). The id is positive digits, because it goes back into a request path.
func (c *Conn) forgeIDAt(address string, slashes []int) int64 {
	var route string
	switch c.family {
	case ProductGitHub:
		route = "repositories"
	case ProductGitLab:
		route = "projects"
	default:
		return 0
	}
	rest, ok := under(c.apiBase, address, slashes)
	if !ok {
		return 0
	}
	segments := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	if len(segments) < 2 || segments[0] != route || strings.TrimLeft(segments[1], "0123456789") != "" {
		return 0
	}
	id, err := strconv.ParseInt(segments[1], 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// AdmitFold reports whether one folded-status read fits the current rolling
// interval's caps ([Bounds.StatusReadsPerInterval],
// [Bounds.StatusTimePerInterval]). The read itself still passes [Conn.Do]'s
// admission, which holds the mutation reserve.
func (c *Conn) AdmitFold() bool { return c.gov.admitFold() }

// SpendFold charges one admitted fold read's measured wall clock.
func (c *Conn) SpendFold(d time.Duration) { c.gov.spendFold(d) }

// Rotate records how far the rotation of fold reads got.
func (c *Conn) Rotate(cursor string) { c.gov.rotate(cursor) }

// Price replaces what the governor reports as the last call's cost, for the one
// product that prices a call by a figure in its own RESPONSE rather than by the
// number of requests that left. A family calls it after [Conn.Do], which published
// the wire count, returned. Measured: GitLab's GraphQL endpoint answers a
// complexity score beside the data, and the expectation table prices a document
// by that score and a REST request at one.
func (c *Conn) Price(cost int) { c.gov.price(cost) }

// Close releases this connection's pool, the idle connections of the ssrf
// transports Open built, and empties its read cache. A substitute
// wire is its author's, so Close never reaches it.
func (c *Conn) Close() {
	c.wire.CloseIdleConnections()
	if c.store != nil {
		c.store.Close()
	}
	c.cache.Clear()
}

// Request is one call this package makes for a family.
type Request struct {
	Body any
	// Form is an application/x-www-form-urlencoded body, sent only on a
	// [Request.NoCredential] request with no Body; [Conn.Do] refuses either
	// other pairing before anything is sent.
	Form url.Values
	// Raw is a body sent as these bytes under ContentType, a release
	// asset's own bytes or a multipart form the family built; [Conn.Do]
	// refuses it beside a JSON or form body, or with no ContentType,
	// before anything is sent.
	Raw         []byte
	ContentType string
	// Secrets are values the request carries beyond the connection's own, a
	// form's refresh token or device code, or a code in its path: every text
	// quoted from its answer ([Response.Quote], the failure's message)
	// redacts each, and the request takes the connection's protected wire
	// ([wires]).
	Secrets []masked.Secret
	// Into is the value [Conn.Do] decodes a successful answer's body into, inside
	// the operation's deadline; an undecodable body is the call's error. On a GET,
	// [Conn.Do] states which reads are revalidated; Into's type is part of the key,
	// because the cache keeps the decoded projection rather than the body.
	Into   any
	Query  url.Values
	Op     string
	Method string
	Path   string
	// Built is this request's path as [BuildPath] built it, taken in place of
	// Path; the one arm whose encoded "/" is sent, at the offsets the builder
	// wrote it.
	Built Path
	// EscapedPath is this request's path already percent-encoded, taken in
	// place of Path. No encoded "/" or "\" passes in it.
	EscapedPath string
	AbsoluteURL string
	// Accept is the media type this request asks for, sent as its Accept
	// header; empty asks for application/json.
	Accept string
	// Answers are the non-2xx statuses this request reads as an ANSWER rather than
	// a refusal: [Conn.Do] returns such a response with its body and no error, and
	// the family decodes the outcome from it. A 304 is never one: the read cache
	// settles every 304.
	Answers []int
	// Problem is what an answer at a status of 400 or more Answers lists
	// decodes into, where its body is not Into's shape: an error object
	// beside a list's array. Nil decodes every answer into Into.
	Problem any
	// Row is the row the exchange sends, which names the pool it is charged
	// to and its price; the zero row is charged to no pool at estimate 1.
	Row Row
	// MaxBytes is the most of an answer's body this request reads, zero for
	// the client's bound. On a [Request.RawAnswer] request it bounds the 200
	// body alone.
	MaxBytes int64
	// OwnerStatus is the status this request's route answers for an owner
	// forgeapi.WithOwner named and the instance does not resolve, zero on a
	// request no owner scopes. [Conn] maps exactly that status to
	// [codes.OwnerUnresolved] before the family's [Mapper] is asked.
	OwnerStatus int
	// Page is which page of a paged read this request asks for, so the
	// per-request record carries it. One where the read is not paged.
	Page int
	// Document says this request carries a GraphQL document rather than a REST
	// route, which the per-request record's transport attribute names: one family
	// degrades from the document arm to REST at runtime, and the line recording
	// the refusal that degraded it must name the document arm.
	Document bool
	// NoCredential says its row never carries the connection's credential:
	// no attempt asks the source for a token, sends Authorization or tells a
	// [Discarder] of a 401.
	NoCredential bool
	// NoRedirect says its row follows no redirect: every hop is refused
	// [codes.RedirectRefused] before it is sent. The zero value follows a hop
	// inside the exchange's origin and endpoint root.
	NoRedirect bool
	// Unconditional says the read is sent with neither validator, and no
	// held answer is consulted or kept for it: every answer is the
	// instance's own 200, with the headers that answer carries.
	Unconditional bool
	// WholeGrant says the answer is read as the installation's whole grant:
	// each attempt is refused unsent, [codes.RequestInvalid], where the token
	// its source answered does not report that grant ([SourceFacts]).
	WholeGrant bool
	// RawAnswer says a 200 answer's body is the result as the instance sent
	// it: read under MaxBytes, never JSON-validated, decoded or held by the
	// read cache, and Into stays nil. Another 2xx is refused as an answer
	// this request cannot read whole. Any other status is read under the
	// client's bound and mapped as on every request, so a refusal keeps its
	// classification whatever the cap.
	RawAnswer bool
	// Exchange is what this exchange does on the instance, as its row declares;
	// the mutation gate, the client, the interval, the read cache, the reserve
	// and the hook's write mark read it, never the method or the context. The
	// zero value is refused with [codes.RequestInvalid] before anything is sent.
	Exchange ExchangeKind
	// Replay is the 401 resend policy its row declares; the zero value is
	// refused as Exchange's is.
	Replay Replay
}

// ExchangeKind is what one exchange does on the instance.
type ExchangeKind int

// The ExchangeKind members. The zero value declares no kind.
const (
	// ExchangeRead changes nothing and is held at the reserve.
	ExchangeRead ExchangeKind = iota + 1
	// ExchangePreflight is a read a write operation sends and relies on: never
	// served from the cache, refused on a read-only client, and past the
	// reserve only within its call's [Preflights] allowance.
	ExchangePreflight
	// ExchangeWrite changes the instance: one attempt, paced, never held.
	ExchangeWrite
	// ExchangeMint is a credential source's own request: one attempt, no
	// write mark and no interval, held at the reserve without spending any
	// allowance.
	ExchangeMint
)

// Replay is how a 401 answer may be resent with a fresh token.
type Replay int

// The Replay members. The zero value declares no policy.
const (
	// ReplayNone sends the request once; the only policy a mint takes.
	ReplayNone Replay = iota + 1
	// ReplayRead resends a read at most twice, three sends in all.
	ReplayRead
	// ReplayOnce resends at most once, two sends in all.
	ReplayOnce
)

// mutates reports whether this request is declared a write, which is what the
// mutation gate, the write slots, the inter-mutation interval and the
// single-attempt client govern.
func (r *Request) mutates() bool { return r.Exchange == ExchangeWrite }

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

// ExchangeOf is what a request in flight is, for the record: its own method on
// the arm it goes out over.
func ExchangeOf(req *Request) Exchange {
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
// second witness: it locates the new home once a hop is recorded.
type Response struct {
	Header http.Header
	quote  *quoter
	Ended  string
	// endedSlashes is the offsets in Ended's escaped path of the %2F the
	// request's builder wrote ([declared.keptSlashes]).
	endedSlashes []int
	// Refused is the address of a hop the redirect policy refused, with the status
	// and headers that asked for it: a write's hop is refused, so a family reads
	// the move here without sending the write again.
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

// Do issues one request, maps its outcome and records what it cost, on every
// arm: a call that sent nothing published 0. With the read cache on, an
// [ExchangeRead] REST GET naming [Request.Into] and no no-store
// ([httpcache.Guard]) is revalidated, a vouched 304 served from the held answer.
// A *Response answers a read status line ([DispatchAnswered]); a *Failure
// carries its latest attempt's [Failure.Dispatch]. An ended context answers its
// bare sentinel only where nothing sent may have acted: a read, a preflight, or
// a write or mint whose latest attempt left nothing.
func (c *Conn) Do(ctx context.Context, req *Request) (*Response, error) {
	last := lastSent(ctx)
	if fe := c.permit(ctx, req); fe != nil {
		return nil, c.unsent(ctx, fe)
	}
	target := c.urlFor(req)
	ctx, cancel := c.withDeadline(ctx)
	defer cancel()
	ctx = withBodyCheck(withTries(withRecord(ctx, req.Op)), req)
	// An attempt hook may keep its context past the call, so the answer the
	// exchange held to replay goes when the call does.
	defer triesOf(ctx).forget()
	ctx = c.withPin(withPrice(ctx), req)
	defer func() { c.gov.price(price(ctx)) }()
	var started time.Time
	defer func() { last.store(requestSlot(ctx).since(started)) }()

	// A deadline already exhausted is reported rather than raced against the
	// concurrency gate, whose select would otherwise admit the request as often
	// as not and send it on a context that is already done.
	if ctx.Err() != nil {
		return nil, dispatched(ctx, c.transportError(ctx, req, ctx.Err(), time.Now()))
	}

	if err := c.acquire(ctx, req); err != nil {
		return nil, dispatched(ctx, c.transportError(ctx, req, err, time.Now()))
	}
	defer c.release(req)

	started = time.Now()
	x := c.cache.Begin(readConfig(req))
	var token masked.Secret
	var refusal error
	//nolint:bodyclose // answer always reads the body through httpclient.ReadLimitedBody, which closes it
	resp, err := x.Send(func(prepare func(*http.Request) *http.Request) (*http.Response, error) {
		resp, err := c.sendReplaying(ctx, req, target, prepare, &token)
		if refused, ok := errors.AsType[*refusedAttemptError](err); ok && refused.previous != nil {
			refusal = refused.err
			return refused.previous.again()
		}
		return resp, err
	})
	q := c.quoterFor(append([]masked.Secret{token}, req.Secrets...)...)
	out, err := c.answer(ctx, req, target, resp, x, q, err, started)
	hit, ended := x.Finish(ctx, err == nil)
	if err == nil && req.Into != nil && ended != nil {
		out, err = nil, c.transportError(ctx, req, ended, started)
	}
	if hit {
		noteCache(ctx, cacheHit)
	}
	if bad, ok := errors.AsType[*undecodable](err); ok {
		fe := c.failDecode(ctx, req, out, bad.cause, started)
		fe.BodyRefused = limits.DecodeRefused(out.Body, bad.cause)
		return out, dispatched(ctx, withRefusal(fe, refusal))
	}
	if err != nil {
		return out, dispatched(ctx, withRefusal(err, refusal))
	}
	c.log(ctx, req, ExchangeOf(req), resp.StatusCode, "", "", codes.KindUnknown, out, started, Quoted{}, false)
	return out, nil
}

// dispatched puts the exchange's latest dispatch on err's [Failure]; a
// failure built before any attempt carries [DispatchUnsent].
func dispatched(ctx context.Context, err error) error {
	if fe, ok := errors.AsType[*Failure](err); ok {
		fe.Dispatch = triesOf(ctx).dispatched()
	}
	return err
}

// withRefusal puts the attempt hook's refusal of a retry or a 401 replay on
// the failure the exchange's previous attempt answered, so errors.Is still
// finds the hook's error beside that attempt's status, code and figures.
func withRefusal(err, refusal error) error {
	if fe, ok := errors.AsType[*Failure](err); ok && refusal != nil {
		fe.Refusal = refusal
	}
	return err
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
		return refusedHop(resp, q), c.transportError(ctx, req, sendErr, started)
	}
	out := &Response{Header: resp.Header, Status: resp.StatusCode, quote: q, Redirected: followed(resp, target)}
	out.Ended, out.endedSlashes = ended(resp, target)
	body, readErr := httpclient.ReadLimitedBody(resp.Body, bodyLimit(req, resp.StatusCode))
	if readErr != nil {
		// The answer goes back beside the failure, bodyless: the instance
		// answered, so a caller classifying by what the exchange produced
		// (an independent rate limit, a family's degradation rule) still has
		// the status and the headers to read it off.
		return out, c.bodyError(ctx, req, out, readErr, started)
	}
	out.Body = body
	if fe := c.witnessed(ctx, req, out, started); fe != nil {
		return out, fe
	}
	if x.Answered() {
		noteCache(ctx, cacheMissed)
	}
	header, held, served := x.Serve(out.Header)
	switch {
	case served:
		out.Header, out.Body, out.Status, out.Revalidated = header, held, http.StatusOK, true
	case resp.StatusCode == http.StatusNotModified, resp.StatusCode >= 300 && (!slices.Contains(req.Answers, resp.StatusCode) || retired(ctx, out) || c.refusedAnswer(req, out)),
		req.RawAnswer && resp.StatusCode != http.StatusOK:
		return out, c.upstreamError(ctx, req, out, started)
	}
	if refused := bodyCheckOn(ctx).cause(); refused != nil && !served {
		return out, &undecodable{cause: refused}
	}
	if into := answerInto(req, out.Status); into != nil {
		if err := decode(out.Body, into); err != nil {
			return out, &undecodable{cause: err}
		}
	}
	x.Keep(resp, body, func() ([]byte, error) { return ownedBody(req.Into) })
	return out, nil
}

// answerInto is where req's answer at status decodes.
func answerInto(req *Request, status int) any {
	if req.Problem != nil && status >= http.StatusBadRequest {
		return req.Problem
	}
	return req.Into
}

// bodyLimit is the most of an answer's body at status this request reads:
// MaxBytes where it is set, except on a raw answer's other statuses, which
// are refusals read under the client's bound.
func bodyLimit(req *Request, status int) int64 {
	switch {
	case req.RawAnswer && status != http.StatusOK:
		return maxBodyBytes
	case req.MaxBytes > 0:
		return req.MaxBytes
	case req.RawAnswer:
		return maxFileBytes
	}
	return maxBodyBytes
}

// rawBody says req's answer at status is raw bytes rather than JSON.
func rawBody(req *Request, status int) bool {
	return req.RawAnswer && status == http.StatusOK
}

// readConfig is the read cache's view of req: a REST GET whose 304 nothing held
// may serve is sent once more. A discarded answer's figures reached the
// governor at its attempt ([hooked]).
func readConfig(req *Request) httpcache.ReadConfig {
	return httpcache.ReadConfig{
		Variant: shapeOf(req.Into),
		Store:   cacheable(req),
		Resend:  req.Method == http.MethodGet && !req.Document,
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

// ended is where the exchange's last request went, with the encoded "/"
// offsets its path kept from the request ([declared.keptSlashes]).
func ended(resp *http.Response, target string) (address string, slashes []int) {
	if resp.Request == nil || resp.Request.URL == nil {
		return target, nil
	}
	d := exchangeOf(resp.Request.Context())
	return resp.Request.URL.String(), d.keptSlashes(resp.Request.URL.EscapedPath())
}

// permit is the refusals a request meets before anything is sent: a request
// declaring no exchange or replay its kind allows, an answer type that can
// read a member its row drops, an address the path comparison refuses, then
// the connection's own ([Conn.standing]). Each carries a diagnostic id, so
// each is recorded rather than returned with an id naming no line. The
// governor admits each attempt beneath ([Conn.admit]).
func (c *Conn) permit(ctx context.Context, req *Request) *Failure {
	if fe := c.undeclared(req); fe != nil {
		return c.refusal(ctx, req, fe)
	}
	if fe := c.readsDropped(req); fe != nil {
		return c.refusal(ctx, req, fe)
	}
	if fe := c.unroutable(req); fe != nil {
		return c.refusal(ctx, req, fe)
	}
	if fe := c.standing(ctx, req); fe != nil {
		return c.refusal(ctx, req, fe)
	}
	return nil
}

// standing is the refusal the connection gives req whatever its shape, in
// [Conn.permit]'s order: any request after an answer lacked the witness, a
// request carrying the credential on a credential's own connection, a call
// not served to an anonymous connection on one, and a write or preflight on
// a client that refuses mutations. It is nil where none applies.
func (c *Conn) standing(ctx context.Context, req *Request) *Failure {
	if fe := c.unwitnessed(req); fe != nil {
		return fe
	}
	if c.credentialless && !req.NoCredential {
		return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0,
			own("a credential's own connection sends only requests declaring no credential"))
	}
	if c.credential == nil && !c.credentialless && !servedAnonymously(ctx) {
		return c.fail(req.Op, codes.AnonymousRefused, codes.KindUnknown, 0,
			own("the forge does not serve this operation to an anonymous connection"))
	}
	if (req.Exchange == ExchangeWrite || req.Exchange == ExchangePreflight) && !c.mutations {
		return c.fail(req.Op, codes.MutationsDisabled, codes.KindForbidden, 0, own("mutations are disabled on this client"))
	}
	return nil
}

// RefuseWrite is the refusal [Conn.Do] answers a write of op, sent with
// method, for the connection it would be sent on ([Conn.standing]), recorded
// and counted as Do records and counts it, and nil where the connection
// permits it. A write that reads before its first request of its own meets it
// first, so a connection that would refuse the write sends nothing for it.
func (c *Conn) RefuseWrite(ctx context.Context, op, method string) *Failure {
	req := &Request{Op: op, Method: method, Exchange: ExchangeWrite}
	fe := c.standing(ctx, req)
	if fe == nil {
		return nil
	}
	return c.unsent(ctx, c.refusal(ctx, req, fe))
}

// unsent is fe, a refusal answered before any attempt, as [Conn.Do] answers
// one: the operation's last request is its first attempt, never dispatched,
// and the governor's last cost is what the call has spent so far.
func (c *Conn) unsent(ctx context.Context, fe *Failure) *Failure {
	lastSent(ctx).store(tally{attempt: 1})
	c.gov.price(price(ctx))
	fe.Dispatch = DispatchUnsent
	return fe
}

// undeclared refuses a request whose row declared no exchange kind or no replay
// policy, or a replay its kind never takes: a write is resent at most once and
// a mint never, by the transport. It refuses a form body beside a JSON body or
// on a request carrying the credential, which a form's own secrets replace,
// and a raw body beside either or naming no content type.
func (c *Conn) undeclared(req *Request) *Failure {
	var why string
	switch {
	case req.Exchange < ExchangeRead || req.Exchange > ExchangeMint:
		why = "the request declares no exchange kind"
	case req.Replay < ReplayNone || req.Replay > ReplayOnce:
		why = "the request declares no replay policy"
	case req.Exchange == ExchangeMint && req.Replay != ReplayNone:
		why = "a credential mint is never resent"
	case req.Exchange == ExchangeWrite && req.Replay == ReplayRead:
		why = "a write is resent at most once"
	case len(req.Form) > 0 && req.Body != nil:
		why = "the request names a JSON body and a form body"
	case len(req.Form) > 0 && !req.NoCredential:
		why = "a form body is never sent with the connection's credential"
	default:
		why = cmp.Or(rawRefusal(req), rawAnswerRefusal(req))
	}
	if why == "" {
		return nil
	}
	return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0, own(why))
}

// rawRefusal is why req's raw body cannot be sent as req names it, empty
// where it can or req names none.
func rawRefusal(req *Request) string {
	switch {
	case req.Raw == nil:
		return ""
	case req.Body != nil || len(req.Form) > 0:
		return "the request names a raw body beside a JSON or form body"
	case req.ContentType == "":
		return "the request names a raw body and no content type"
	}
	return ""
}

// rawAnswerRefusal is why req's answer cannot be read raw as req names it,
// empty where it can or req asks for no raw answer.
func rawAnswerRefusal(req *Request) string {
	if req.RawAnswer && (req.Into != nil || req.Problem != nil) {
		return "the request names a raw answer and a value to decode it into"
	}
	return ""
}

// unroutable refuses a request that names its path twice, or whose path the
// one path comparison refuses ([pathSegments]).
func (c *Conn) unroutable(req *Request) *Failure {
	if req.Built.text != "" && (req.Path != "" || req.EscapedPath != "" || req.AbsoluteURL != "") {
		return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0, own("the request names its path twice"))
	}
	escaped, slashes, ok := c.escapedPath(req)
	if !ok {
		return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0, own("the request's address does not parse"))
	}
	if _, fe := pathSegments(escaped, slashes); fe != nil {
		return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0, fe.Message)
	}
	return nil
}

// escapedPath is the escaped path [Conn.urlFor] sends req to, with the offsets
// of the %2F its builder wrote there. The API base's path keeps the escaping the
// connection gave it whichever way req names its own path.
func (c *Conn) escapedPath(req *Request) (path string, slashes []int, ok bool) {
	if req.AbsoluteURL != "" {
		u, err := url.Parse(req.AbsoluteURL)
		if err != nil {
			return "", nil, false
		}
		return u.EscapedPath(), nil, true
	}
	base := strings.TrimSuffix(c.apiBase.EscapedPath(), "/")
	if req.Built.text == "" && req.EscapedPath == "" {
		return base + (&url.URL{Path: req.Path}).EscapedPath(), nil, true
	}
	slashes = make([]int, len(req.Built.slashes))
	for i, at := range req.Built.slashes {
		slashes[i] = len(base) + at
	}
	return base + req.Built.text + req.EscapedPath, slashes, true
}

// boundary is the root an exchange's redirect hops stay under: an absolute
// address's own path, else the API root's. [parseBase] and [Conn.unroutable]
// refused, before anything was sent, a path the one comparison cannot read.
func (c *Conn) boundary(req *Request) []string {
	root := c.apiBase
	if req.AbsoluteURL != "" {
		root, _ = url.Parse(req.AbsoluteURL)
	}
	segments, _ := basePath(root)
	return segments
}

// admit reserves one attempt's estimate on the pool it is charged to, or
// answers the deferral that holds it. Under forgeapi.PersonAction a write and
// a preflight within its call's allowance must fit above zero, and so must a
// read while the action's bound lasts, spending one of it. Every other attempt
// must leave the pool's effective reserve: the reserve is a floor under what
// the action of a person about to click will need. An allowance
// spent on an attempt the governor then holds is given back, and so is one
// whose attempt Before refuses ([Conn.rollback]).
func (c *Conn) admit(ctx context.Context, d *declared, op, pool string) (*reservation, *Failure) {
	floor, giveback := c.gov.reserve, func() {}
	person := callmark.IsPerson(ctx)
	switch {
	case d.kind == ExchangeWrite && person:
		floor = 0
	case d.kind == ExchangePreflight && person && takePreflight(ctx):
		floor, giveback = 0, func() { returnPreflight(ctx) }
	case d.kind == ExchangeRead && c.mutations && callmark.TakeActionRead(ctx):
		floor, giveback = 0, func() { callmark.ReturnActionRead(ctx) }
	}
	res, held, ok := c.gov.take(pool, d.row.Estimate, floor)
	if !ok {
		giveback()
		observe.Emit(ctx, func() { c.gov.deferred(op) })
		return nil, c.deferred(op, d.kind, &held)
	}
	res.giveback = giveback
	return res, nil
}

// rollback undoes an admission whose attempt was never sent: its
// reservation and allowance where res is not nil, and its place in the
// mutation interval.
func (c *Conn) rollback(ctx context.Context, res *reservation) {
	if res != nil {
		c.gov.release(res)
		res.giveback()
	}
	if p, ok := ctx.Value(pacedKey{}).(paced); ok {
		c.unpace(p)
	}
}

// replayWaits are the pauses before each resend of a request answered 401 whose
// source asks for a retry, as many as its [Replay] allows ([resends]). GitHub's SDK waits the same steps for a just-minted
// token to replicate (octokit/auth-app.js, sendRequestWithRetries).
var replayWaits = [...]time.Duration{time.Second, 2 * time.Second}

// sendReplaying is [Conn.send], with every 401 whose body the decode did not
// refuse reported to a source that has Discard and the request resent after
// each of the waits its [Replay] allows while Discard asks for it. The 401's body is read before the wait is judged, so a resend the
// operation's deadline cannot wait for is not made and the caller reads the 401
// rather than a deadline; a body that cannot be read ends the request as it
// would with no Discard.
func (c *Conn) sendReplaying(ctx context.Context, req *Request, target string, prepare func(*http.Request) *http.Request, token *masked.Secret) (*http.Response, error) {
	source, hooked := c.credential.(Discarder)
	hooked = hooked && !req.NoCredential
	for _, wait := range replayWaits[:resends(req.Replay)] {
		resp, err := c.send(ctx, req, target, prepare, token)
		if !hooked || err != nil || !replayable(ctx, resp) || !source.Discard(*token) {
			return resp, err
		}
		body, readErr := httpclient.ReadLimitedBody(resp.Body, bodyLimit(req, resp.StatusCode))
		resp.Body = heldBody(body, readErr)
		if readErr != nil || !waitFits(ctx, wait) {
			return resp, nil
		}
		if err := httpclient.SleepCtx(ctx, wait); err != nil {
			return nil, err
		}
		requestSlot(ctx).replayed(own(strconv.Itoa(resp.StatusCode)))
		if c.counters.Retried != nil {
			op := own(req.Op)
			observe.Emit(ctx, func() { c.counters.Retried(c.family, op) })
		}
	}
	resp, err := c.send(ctx, req, target, prepare, token)
	if hooked && err == nil && replayable(ctx, resp) {
		source.Discard(*token)
	}
	return resp, err
}

// replayable reports a 401 a credential source may be told of: one whose body
// the decode did not refuse, since a refused body comes again on a resend.
func replayable(ctx context.Context, resp *http.Response) bool {
	return resp.StatusCode == http.StatusUnauthorized && bodyCheckOn(ctx).cause() == nil
}

// resends is how many times a request answered 401 may be resent: twice for
// [ReplayRead], once for [ReplayOnce], never otherwise.
func resends(r Replay) int {
	switch r {
	case ReplayRead:
		return len(replayWaits)
	case ReplayOnce:
		return 1
	case ReplayNone:
	}
	return 0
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

// waitFits reports whether ctx's deadline, if any, is past a wait from now.
func waitFits(ctx context.Context, wait time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) > wait
}

// BackOff waits before the attempt-th resend, base doubled attempt-1 times
// and jittered into its upper half, and reports whether the resend may be
// sent: not where ctx's deadline cannot hold the drawn wait, nor where ctx
// ends during it.
func BackOff(ctx context.Context, base time.Duration, attempt int) bool {
	wait := resendWait(base, attempt)
	return waitFits(ctx, wait) && httpclient.SleepCtx(ctx, wait) == nil
}

// resendWait is base doubled attempt-1 times, saturating rather than
// overflowing, with equal jitter.
func resendWait(base time.Duration, attempt int) time.Duration {
	wait := base
	for range attempt - 1 {
		next := httpclient.SafeDouble(wait)
		if next == wait {
			break
		}
		wait = next
	}
	return httpclient.JitteredBackoff(wait)
}

// send builds and issues the request on the client [Request.mutates] chooses,
// with no Authorization: each attempt beneath takes its token after its
// admission and Before, then passes through prepare, the read cache's
// ([hooked.authorize]). It writes the token the last attempt carried to token,
// so the instance's text is redacted of that attempt's token alone.
func (c *Conn) send(ctx context.Context, req *Request, target string, prepare func(*http.Request) *http.Request, token *masked.Secret) (*http.Response, error) {
	var payload []byte
	contentType := "application/json"
	switch {
	case req.Raw != nil:
		payload, contentType = req.Raw, req.ContentType
	case len(req.Form) > 0:
		payload, contentType = []byte(req.Form.Encode()), "application/x-www-form-urlencoded"
	case req.Body != nil:
		encoded, marshalErr := marshal(req.Body)
		if marshalErr != nil {
			return nil, marshalErr
		}
		payload = encoded
	}
	cell := &carried{prepare: prepare, authenticated: c.credential != nil && !req.NoCredential}
	marked := withCarried(withPayload(c.withExchange(ctx, req), req.Method, payload), cell)
	r, err := http.NewRequestWithContext(marked, req.Method, target, nil) //nolint:gocritic // wireBody attaches the body; above it Body and GetBody stay nil
	if err != nil {
		return nil, err
	}
	if payload != nil {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Accept", cmp.Or(req.Accept, "application/json"))
	r.Header.Set("User-Agent", userAgent)
	if p := pinOn(ctx); p != nil {
		r.Header.Set(p.Header, p.Version)
	}
	for _, h := range c.headers {
		r.Header.Set(h.Name, h.Value.Reveal())
	}
	client := c.read
	switch {
	case req.mutates():
		p, paceErr := c.pace(ctx)
		if paceErr != nil {
			return nil, paceErr
		}
		r = r.WithContext(context.WithValue(r.Context(), pacedKey{}, p))
		client = c.mutate
	case req.Exchange == ExchangeMint:
		client = c.mutate
	}
	resp, err := client.Do(r)
	*token = cell.token
	return resp, err
}

// authorize is r as its attempt sends it, asked for after the attempt's
// admission and Before, so no attempt waits in Before holding a token its
// source has since revoked: on an authenticated send, the source's token as a
// bearer ([Conn.token]); then the read cache's keying, which the token is part
// of, on all but a redirect hop, which no cache entry answers.
func (c *Conn) authorize(r *http.Request, op string, decl *declared) (*http.Request, error) {
	ctx := r.Context()
	cell := carriedOn(ctx)
	if cell == nil {
		return r, nil
	}
	if cell.authenticated {
		tok, err := c.token(ctx, op, decl)
		if err != nil {
			return nil, err
		}
		cell.token = tok
		c.recent.add(tok)
		r = r.Clone(ctx)
		// Bearer is the one scheme every product reads for every kind of token
		// it issues; gitlab.com refuses the token scheme the others also accept.
		r.Header.Set("Authorization", "Bearer "+tok.Reveal())
	}
	if r.Response == nil {
		r = cell.prepare(r)
	}
	return r, nil
}

// token is the source's token for one attempt, or the refusal that sends it
// nowhere: a write dispatched after its call's preflight whose source is not
// ready, which would wait on a refresh between the last read and the write; a
// source's failure; a zero token with no error, which would otherwise send
// an authenticated call as an anonymous one; or, on a whole-grant request, a
// token whose facts do not report the whole grant. The operation's own
// context ending answers its sentinel.
func (c *Conn) token(ctx context.Context, op string, decl *declared) (masked.Secret, error) {
	if decl.kind == ExchangeWrite && preflighted(ctx) && !c.credential.Ready() {
		return masked.Secret{}, &unsentAttemptError{err: c.sourceFail(op, codes.SourceFailed, codes.KindTransient,
			"the credential source is not ready to authorize a write")}
	}
	acq, err := c.credential.Token(ctx)
	switch {
	case err != nil && ctx.Err() != nil && contextSentinel(err) != nil:
		return masked.Secret{}, err
	case err != nil:
		return masked.Secret{}, &unsentAttemptError{err: credentialError(err)}
	case acq.Token.IsZero():
		return masked.Secret{}, &unsentAttemptError{err: c.sourceFail(op, codes.ReconnectRequired, codes.KindUnauthorized,
			"the credential source answered no token")}
	case decl.wholeGrant && !acq.Facts.WholeGrant:
		return masked.Secret{}, &unsentAttemptError{err: c.fail(op, codes.RequestInvalid, codes.KindUnknown, 0,
			own("the installation inventory needs the installation's whole grant: this client's source does not report it for its token"))}
	}
	switch f := acq.Facts; {
	case f.Installation > 0:
		c.Bind(QuotaInstallation, f.Installation)
	case f.App > 0:
		c.Bind(QuotaApp, f.App)
	}
	return acq.Token, nil
}

// sourceFail is the transport's own refusal of what the credential source
// answered: the source's failure, as a [SourceRefusal] is.
func (c *Conn) sourceFail(op, code string, kind codes.Kind, text string) *Failure {
	fe := c.fail(op, code, kind, 0, own(text))
	fe.Source = true
	return fe
}

// credentialError is a credential source's failure as a [SourceRefusal], so it
// never reads as an unreachable instance; the source's own deadline on a live
// call is the source's failure. An error of any other kind, which only a
// credential the root did not wrap can answer, is kept unrendered behind fixed
// text.
func credentialError(err error) error {
	if refusal, ok := errors.AsType[*SourceRefusal](err); ok {
		return refusal
	}
	return &SourceRefusal{Refusal: err, Failure: Failure{
		Code: codes.SourceFailed, Kind: codes.KindTransient, Retryable: true,
		Message: own("the credential source failed"),
	}}
}

// urlFor builds this request's absolute URL from the API base's origin, the
// escaped path [Conn.escapedPath] joins and the query. The path is joined as text:
// assigned to Path it would be encoded again, and net/http sends the escaping it
// parses unchanged.
func (c *Conn) urlFor(req *Request) string {
	if req.AbsoluteURL != "" {
		return req.AbsoluteURL
	}
	path, _, _ := c.escapedPath(req)
	target := wireOrigin(c.apiBase) + path
	if len(req.Query) > 0 {
		target += "?" + req.Query.Encode()
	}
	return target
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
func (c *Conn) pace(ctx context.Context) (paced, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := paced{prev: c.lastMutate}
	if c.budget.MutationInterval > 0 && !c.lastMutate.IsZero() {
		if wait := c.budget.MutationInterval - time.Since(c.lastMutate); wait > 0 {
			if err := httpclient.SleepCtx(ctx, wait); err != nil {
				return paced{}, err
			}
		}
	}
	c.lastMutate = time.Now()
	p.at = c.lastMutate
	return p, nil
}

// pacedKey carries a write's place in the mutation interval to its attempt,
// so an attempt Before refuses gives it back.
type pacedKey struct{}

// paced is the mutation interval's last write before and after one write
// took its place.
type paced struct{ prev, at time.Time }

// unpace gives a refused write's place back, unless a later write took one.
func (c *Conn) unpace(p paced) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastMutate.Equal(p.at) {
		c.lastMutate = p.prev
	}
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

// Decode reads body, or a part of it, from an answer to a request declared as
// row into v, for a caller that decodes the answer itself. It refuses a v that
// can fill a member row drops, as [Conn.Do] refuses such a [Request.Into], and
// a body over the decode bounds ([decode]); a refusal leaves v as it was.
func Decode(row *Row, body []byte, v any) error {
	if why := droppedRead(row, v); why != "" {
		return &readsDroppedError{why: why}
	}
	return decode(body, v)
}

// decode reads one response body under the decode bounds: the bytes, the
// elements at every depth, the nesting depth, anything after the value, a
// string that is not Unicode text, and a member name repeated in one object. A
// name counts as it is written, so a field takes no other case of its own
// unless its tag asks for that.
// Nothing is built into v unless the whole body passes, so a refusal leaves v
// as it was.
func decode(body []byte, v any) error {
	if len(body) == 0 {
		return errEmptyBody
	}
	// MaxDepth is left zero to take jsonx's own default: a forge response
	// nests far below it, and a bound a later jsonx release adds is bounded
	// here too.
	err := jsonx.Unmarshal(body, v, jsonx.Limits{
		MaxBytes:    maxBodyBytes,
		MaxElements: maxDecodeElements,
	})
	if err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

// bodyCheckKey carries one exchange's [bodyCheck], which [Conn.Do] opens.
type bodyCheckKey struct{}

// bodyCheck is the verdict on the latest attempt's body. Each attempt's answer is
// read whole under the exchange's cap and validated under [decode]'s bounds
// beneath the retry layer, so the hook's After, the retry check, the read cache
// and every caller's own decode see a body already judged.
type bodyCheck struct {
	refused error
	failed  error
	req     *Request
	mu      sync.Mutex
}

func withBodyCheck(ctx context.Context, req *Request) context.Context {
	return context.WithValue(ctx, bodyCheckKey{}, &bodyCheck{req: req})
}

// bodyCheckOn is the exchange's check, nil outside [Conn.Do].
func bodyCheckOn(ctx context.Context) *bodyCheck {
	b, _ := ctx.Value(bodyCheckKey{}).(*bodyCheck)
	return b
}

// cause is the decode refusal of the latest attempt's body, nil for none.
func (b *bodyCheck) cause() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.refused
}

// tooLarge says the latest attempt's body ran past the cap: the same answer
// comes again, so it is never retried.
func (b *bodyCheck) tooLarge() bool {
	_, over := errors.AsType[*httpclient.ResponseTooLargeError](b.failure())
	return over
}

// cutShort says the latest attempt's body read failed short of its end, a
// transient failure the retry check judges as any other.
func (b *bodyCheck) cutShort() bool {
	f := b.failure()
	return f != nil && !b.tooLarge() && contextSentinel(f) == nil
}

func (b *bodyCheck) failure() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failed
}

// unread says the latest attempt's body is not one a caller reads: refused by
// the validation, over its cap or cut short.
func (b *bodyCheck) unread() bool { return b.cause() != nil || b.failure() != nil }

// validate reads resp's body whole, records whether [decode] refuses it and
// answers its bytes, nil where none were read. resp keeps a body answering
// what the wire's did: its bytes, or the read's own failure, which
// [Conn.answer] reports. [limits.DecodeRefused] owns which bodies are refused;
// any other is mapped by its status as it was answered.
func (b *bodyCheck) validate(resp *http.Response) []byte {
	if b == nil || resp.Body == nil {
		return nil
	}
	if resp.StatusCode == http.StatusNotModified {
		// It has no body (RFC 9110 section 15.4.5), and one that fails to read says
		// nothing about the answer.
		_ = resp.Body.Close()
		resp.Body = http.NoBody
		b.mu.Lock()
		defer b.mu.Unlock()
		b.refused, b.failed = nil, nil
		return nil
	}
	var refused error
	data, err := httpclient.ReadLimitedBody(resp.Body, bodyLimit(b.req, resp.StatusCode))
	if err != nil {
		resp.Body = failedBody{err: err}
	} else {
		resp.Body = io.NopCloser(bytes.NewReader(data))
		// A raw answer's bytes are the result, which no JSON bound judges.
		if !rawBody(b.req, resp.StatusCode) {
			if derr := decode(data, new(checked)); limits.DecodeRefused(data, derr) {
				refused = derr
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refused, b.failed = refused, err
	return data
}

// failedBody answers every read with the failure the attempt's own read met.
type failedBody struct{ err error }

func (f failedBody) Read([]byte) (int, error) { return 0, f.err }

func (failedBody) Close() error { return nil }

// fail builds this library's own refusal for one operation: it names the
// operation and the family, so it carries a diagnostic id.
func (c *Conn) fail(op, code string, kind codes.Kind, status int, message Quoted) *Failure {
	return &Failure{
		Op: op, Code: code, Family: c.family, Status: status, Kind: kind,
		Retryable: Retryable(kind, status), Message: message, DiagID: diagID(),
	}
}

// Fail builds a failure the family reached after a request on ex, the exchange only
// the family knows it reached it on: it carries a diagnostic id, and the line that
// id names is recorded here. It carries answer's status and figures
// ([Conn.answered]), none where answer is nil because none arrived. message may
// hold the instance's words: [Conn.quoterOf] quotes it.
func (c *Conn) Fail(ctx context.Context, op string, ex Exchange, answer *Response, code string, kind codes.Kind, message string) *Failure {
	return c.FailQuoted(ctx, op, ex, answer, code, kind, c.quoterOf(answer).quote(message))
}

// Refused is the refusal this family's mapping gives answer, a status req
// listed among its Answers, as it would had req listed none.
func (c *Conn) Refused(ctx context.Context, req *Request, answer *Response) error {
	return c.upstreamError(ctx, req, answer, time.Now())
}

// FailQuoted is [Conn.Fail] for a message already quoted.
func (c *Conn) FailQuoted(ctx context.Context, op string, ex Exchange, answer *Response, code string, kind codes.Kind, said Quoted) *Failure {
	fe := c.answered(op, code, kind, answer, said)
	c.record(ctx, op, ex, fe, said)
	return fe
}

// FailOn is [Conn.Fail] for a failure the family reached on cause, an earlier
// failure of the same exchange: it carries cause's status and figures, which
// cause took from its own answer where one arrived.
func (c *Conn) FailOn(ctx context.Context, op string, ex Exchange, cause *Failure, code string, kind codes.Kind, message string) *Failure {
	said := c.Quote(message)
	fe := c.fail(op, code, kind, cause.Status, said)
	fe.Pool, fe.Remaining, fe.Reset, fe.Secondary, fe.Reading = cause.Pool, cause.Remaining, cause.Reset, cause.Secondary, cause.Reading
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
func (c *Conn) answered(op, code string, kind codes.Kind, answer *Response, message Quoted) *Failure {
	if answer == nil {
		return c.fail(op, code, kind, 0, message)
	}
	fe := c.fail(op, code, kind, answer.Status, message)
	figures(fe, answer, c.family)
	return fe
}

// FailBody is what a response body that decoded but is not an answer earns. cause is
// the non-nil sentinel naming the check that failed, which the line carries as its
// error; the returned message is [bodyFailure]'s whatever the check.
func (c *Conn) FailBody(ctx context.Context, op string, ex Exchange, answer *Response, cause error) *Failure {
	fe := c.bodyFailure(op, answer)
	c.emit(ctx, &Request{Op: op}, familyEntry(ctx, ex, fe, c.quoterOf(answer).quote(cause.Error())))
	return fe
}

// FailDecode is what a response body that did not decode earns, resp being the answer
// whose body it is and cause the error [Decode] answered. The line carries the
// decode error's class ([decodeText]) and the body's content type and length,
// never the body. [Decode]'s refusal of a destination
// reading a dropped member is [codes.RequestInvalid], as [Conn.Do]'s is.
func (c *Conn) FailDecode(ctx context.Context, op string, ex Exchange, resp *Response, cause error) *Failure {
	if rd, ok := errors.AsType[*readsDroppedError](cause); ok {
		fe := c.fail(op, codes.RequestInvalid, codes.KindUnknown, 0, own(rd.why))
		c.record(ctx, op, ex, fe, fe.Message)
		return fe
	}
	fe := c.bodyFailure(op, resp)
	e := familyEntry(ctx, ex, fe, decodeText(cause))
	e.answer, e.undecoded = resp, true
	c.emit(ctx, &Request{Op: op}, e)
	return fe
}

// failDecode is [Conn.FailDecode] for [Conn.Do]'s own decode into [Request.Into], whose
// line is the exchange's one line, with that request's attempt, retry and duration.
// It is [codes.OutcomeUnknown] on a write the status may show acted.
func (c *Conn) failDecode(ctx context.Context, req *Request, resp *Response, cause error, started time.Time) *Failure {
	fe := c.bodyFailure(req.Op, resp)
	if mayHaveActed(req, resp.Status) {
		outcomeUnknown(fe)
	}
	c.emit(ctx, req, &entry{
		answer: resp, ex: ExchangeOf(req), code: fe.Code, diag: fe.DiagID,
		cause: decodeText(cause), sent: requestSlot(ctx).since(started),
		status: fe.Status, kind: fe.Kind, failed: true, operation: true, undecoded: true,
	})
	return fe
}

// bodyFailure is the returned error both for a body that decoded but is not an answer
// and for a body that did not decode: the instance replied, so the failure is
// upstream's, with the validation code, and it carries the response's OWN status,
// never a fabricated 200 (a creation answers 201), because the status is published
// as the real one always. The same body fails the same way again, so it is never
// retryable whatever the status; it keeps the answer's stated wait.
func (c *Conn) bodyFailure(op string, answer *Response) *Failure {
	fe := c.answered(op, codes.Validation, codes.KindUpstream, answer, own("response body did not decode"))
	fe.Retryable = false
	if answer != nil {
		fe.RetryAfter = fe.Reading.RetryAfter
	}
	return fe
}

// errEmptyBody is [decode]'s refusal of a body with no bytes.
var errEmptyBody = errors.New("empty response body")

// decodeText is a decode error as a line carries it: its class and the byte
// offset or bound the error holds, never its text, since a typed value's parse
// error and a custom unmarshaler's error quote the input they refused. A nil
// cause is a caller's bug, named rather than left an empty attribute.
func decodeText(cause error) Quoted {
	const prefix = "decoding response: "
	switch {
	case cause == nil:
		return own("decode error missing")
	case errors.Is(cause, errEmptyBody):
		return own(errEmptyBody.Error())
	}
	refused, ok := errors.AsType[*jsonx.Error](cause)
	if !ok {
		return own(prefix + "a value its type refused")
	}
	return own(prefix + refusedWord(refused) + atByte(refused.Offset))
}

// refusedWord names what jsonx refused.
func refusedWord(e *jsonx.Error) string {
	switch e.Kind {
	case jsonx.Malformed:
		return "malformed JSON"
	case jsonx.InvalidUTF8:
		return "a string that is not Unicode text"
	case jsonx.DuplicateName:
		return "a member name repeated"
	case jsonx.TrailingData:
		return "data after the value"
	case jsonx.TooLong:
		return "body length over " + strconv.Itoa(e.Limit)
	case jsonx.TooManyElements:
		return "element count over " + strconv.Itoa(e.Limit)
	case jsonx.TooDeep:
		return "nesting depth over " + strconv.Itoa(e.Limit)
	case jsonx.WrongType:
		if e.Want != "" {
			return "a value of the wrong JSON type"
		}
	}
	return "a value its type refused"
}

// atByte is the offset suffix of a decode line, empty for none.
func atByte(offset int64) string {
	if offset <= 0 {
		return ""
	}
	return " at byte " + strconv.FormatInt(offset, 10)
}

// refusal records a failure this library produced instead of a request and returns it,
// so the diagnostic id the caller sees names a line here too.
func (c *Conn) refusal(ctx context.Context, req *Request, fe *Failure) *Failure {
	c.log(ctx, req, ExchangeOf(req), fe.Status, fe.Code, fe.DiagID, fe.Kind, nil, time.Now(), fe.Message, true)
	return fe
}

// record is refusal for a failure reached with no request value in hand, which is the
// shape a family's own post-response refusals take; said is fe's message.
func (c *Conn) record(ctx context.Context, op string, ex Exchange, fe *Failure, said Quoted) {
	c.emit(ctx, &Request{Op: op}, familyEntry(ctx, ex, fe, said))
}

// familyEntry is a family's failure line, with cause as its error and, on a line
// naming an exchange, its operation's last request ([lastSent]).
func familyEntry(ctx context.Context, ex Exchange, fe *Failure, cause Quoted) *entry {
	var sent tally
	if ex != (Exchange{}) {
		sent = lastSent(ctx).load()
	}
	return &entry{
		ex: ex, code: fe.Code, diag: fe.DiagID, cause: cause, sent: sent,
		status: fe.Status, kind: fe.Kind, failed: true, operation: true,
	}
}

// Refuse is the capability refusal, answered unsent as [Conn.Do] answers its
// own: no request, one dedicated code, and the operation, the capability and
// the evidence detection holds for the verdict. The message follows the support
// value: only a capability detected as absent says the forge lacks it.
func (c *Conn) Refuse(ctx context.Context, op, capability string, support Support, ev Evidence) *Failure {
	message := "no " + capability + " capability could be established on this instance"
	if support == SupportNo {
		message = "this instance carries no " + capability + " capability"
	}
	fe := &Failure{
		Op:         op,
		Code:       codes.CapabilityUnsupported,
		Family:     c.family,
		Kind:       codes.KindUnsupported,
		Message:    own(message),
		DiagID:     diagID(),
		Capability: capability,
		Evidence:   ev,
	}
	// No request was sent, so the record names no exchange: the zero value is
	// what says that, and a method here would describe one that never happened.
	c.record(ctx, op, Exchange{}, fe, fe.Message)
	return c.unsent(ctx, fe)
}

// deferred is what an attempt the governor held back answers:
// [codes.ReserveHeld] with no status, since nothing was sent, carrying the
// held pool's name and figures and the wait to its reset, or to the end of
// the hold an answer set, in RetryAfter, with Secondary where a secondary
// limit set that end.
func (c *Conn) deferred(op string, kind ExchangeKind, held *heldPool) *Failure {
	why := "this read was deferred: it would leave a rate-limit pool it draws on under its reserve"
	switch {
	case !held.until.IsZero():
		why = "this attempt was deferred: a rate limit an answer stated holds a pool it draws on"
	case held.serial:
		why = "this attempt was deferred: a rate-limit pool it draws on admits one attempt at a time after a request went unanswered"
	case held.spent:
		why = "this attempt was deferred: a rate-limit pool it draws on has less left than it needs"
	case kind == ExchangeWrite:
		why = "this write was deferred: outside a person's action, it would leave a rate-limit pool it draws on under its reserve"
	}
	reset := held.reset
	if !held.until.IsZero() {
		reset = held.until
	}
	fe := c.fail(op, codes.ReserveHeld, codes.KindDeferred, 0, own(why))
	fe.Pool, fe.Remaining, fe.Reset, fe.Secondary = own(held.name), held.remaining, reset, held.secondary
	if !reset.IsZero() {
		fe.RetryAfter = max(reset.Sub(c.gov.now()), 0)
	}
	return fe
}

// pollHeld is what a read the poll interval holds answers:
// [codes.PollIntervalHeld] with no status, and what remains of the interval
// in RetryAfter.
func (c *Conn) pollHeld(op string, until time.Time) *Failure {
	fe := c.fail(op, codes.PollIntervalHeld, codes.KindDeferred, 0,
		own("this read was held: the forge asked for a longer interval between reads of it"))
	fe.Reset, fe.RetryAfter = until, max(until.Sub(c.gov.now()), 0)
	return fe
}

// IsDeferred reports whether an error is an attempt the governor held with
// nothing sent, by the reserve or by a poll interval ([codes.KindDeferred]), so
// it says nothing about the instance. A credential source's own hold is the
// source's failure ([IsSource]), not one.
func IsDeferred(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && !fe.Source && fe.Kind == codes.KindDeferred
}

// IsSource reports whether an error is the credential source's failure: the
// attempt was never sent, so it says nothing about the instance.
func IsSource(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && fe.Source
}

// IsRefused reports whether an error is an attempt the attempt hook refused
// ([codes.AttemptRefused]). Nothing was sent, so it says nothing about the
// instance: a caller returns it unchanged rather than reading it as an answer.
func IsRefused(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && fe.Code == codes.AttemptRefused
}

// IsProxyRefused reports whether an error is the proxy's refusal
// ([codes.ProxyRefused]). The forge never saw the attempt, so it says nothing
// about the instance.
func IsProxyRefused(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && fe.Code == codes.ProxyRefused
}

// IsUnsent reports whether an error is a failure before any of the request
// reached the instance ([Failure.Unsent]), which says nothing about the
// instance's family and which every other path would meet the same way.
func IsUnsent(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && fe.Unsent
}

// UnsentWatch watches each exchange sent on its context ([WatchUnsent]): it
// records that one ended on that context before any of it was written, which
// the context sentinel it answers cannot carry, and runs its written callback
// as each attempt writes its first header, or as it ends where it may have.
type UnsentWatch struct {
	written func()
	ended   atomic.Bool
}

type unsentWatchKey struct{}

// WatchUnsent returns ctx carrying a new [UnsentWatch], and the watch. It
// watches each exchange sent on ctx itself, never a request an exchange's
// attempt hook or credential source sends on that exchange's context. A
// non-nil written runs once for each watched attempt that writes a header or
// may have, and never after the attempt has ended.
func WatchUnsent(ctx context.Context, written func()) (context.Context, *UnsentWatch) {
	w := &UnsentWatch{written: written}
	return context.WithValue(ctx, unsentWatchKey{}, w), w
}

// over is r telling the watch of its first header, and what the attempt's end
// calls with whether r may have been written. After a cancel Go may write that
// header later still, when the watch can be the next attempt's concern, so it
// is told by then or never.
func (w *UnsentWatch) over(r *http.Request) (told *http.Request, ended func(wrote bool)) {
	if w == nil || w.written == nil {
		return r, func(bool) {}
	}
	var first sync.Once
	r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		WroteHeaderField: func(string, []string) { first.Do(w.written) },
	}))
	return r, func(wrote bool) {
		first.Do(func() {
			if wrote {
				w.written()
			}
		})
	}
}

// Ended reports whether an exchange the watch watches ended on its context
// before any of it was written.
func (w *UnsentWatch) Ended() bool { return w.ended.Load() }

// IsThrottled reports whether an error is a throttle the INSTANCE answered the
// request, rather than a deferral this library chose, which sent nothing and
// carries no status, or a credential source's failure, whose status is the
// source's own request's. It is what lets a fold refused by a throttle mark its
// row with the reason the envelope assigns that refusal instead of failing the
// list around it.
func IsThrottled(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && !fe.Source && fe.Kind == codes.KindRateLimited && fe.Status != 0
}

// OperationExpired reports whether err is the operation's own bound
// ([Conn.withDeadline]) running out while ctx, the context the operation was called
// with, is still live. It is what lets a list reading row by row mark the rows it did
// not reach partial for the budget rather than fail; the caller's own deadline or
// cancellation still fails it.
func OperationExpired(ctx context.Context, err error) bool {
	return ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)
}

// Local re-exports the local-refusal shape for a family's own pre-request checks.
func Local(code, message string) *Failure { return local(code, message) }

// local builds a refusal reached before any operation began: no operation, no
// family, no status and no diagnostic id, because none of the four exists for a
// validator to report.
func local(code, message string) *Failure {
	return &Failure{Code: code, Kind: codes.KindUnknown, Message: own(message)}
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
// plus status plus selected headers rather than by status alone. A body the
// decode refused outranks every verdict its headers do not settle (a retired
// pin, a rate limit, the scopes a credential lacks): the same body comes again,
// so it answers the decode refusal ([undecodable]) beside its real status.
func (c *Conn) upstreamError(ctx context.Context, req *Request, resp *Response, started time.Time) error {
	answer := readRefusal(&req.Row, resp.Body)
	verdict := Verdict{Kind: codes.KindNotFound, Code: codes.OwnerUnresolved}
	switch {
	case retired(ctx, resp):
		verdict = retiredVerdict
	case req.OwnerStatus == 0 || resp.Status != req.OwnerStatus:
		verdict = c.verdict(req.Op, resp, &answer)
	}
	if refused := bodyCheckOn(ctx).cause(); refused != nil && verdict.Code != codes.APIVersionRetired && verdict.Kind != codes.KindRateLimited && len(verdict.Needs) == 0 {
		return &undecodable{cause: refused}
	}
	kind, code := verdict.Kind, verdict.Code
	said := own(RefusedText(kind))
	needs := c.Needed(resp, verdict.Needs)
	if code == codes.ScopeInsufficient {
		said = own(ScopeText(needs))
	}
	fe := c.answered(req.Op, code, kind, resp, said)
	fe.Form, fe.Needs = verdict.Form, needs
	fe.Secondary = kind == codes.KindRateLimited && verdict.Secondary
	if kind == codes.KindRateLimited {
		fe.RetryAfter = fe.Reading.RetryAfter
		if c.counters.RateLimited != nil {
			observe.Emit(ctx, func() { c.counters.RateLimited(c.family) })
		}
	}
	c.log(ctx, req, ExchangeOf(req), resp.Status, code, fe.DiagID, kind, resp, started, said, false)
	return fe
}

// refusedWords is the library's words for a refusal the forge answered, at the
// value of the kind it maps to.
var refusedWords = [...]string{
	codes.KindUnknown:      textRefused,
	codes.KindUnauthorized: "the forge refused the credential",
	codes.KindForbidden:    "the forge refused this operation to the credential",
	codes.KindNotFound:     "the forge found nothing the credential can see there",
	codes.KindNotMergeable: "the forge refused to merge",
	codes.KindConflict:     "the forge refused a conflicting change",
	codes.KindRateLimited:  "the forge rate-limited the request",
	codes.KindDeferred:     textRefused,
	codes.KindTransient:    "the forge could not answer the request now",
	codes.KindUpstream:     textRefused,
	codes.KindMoved:        "the forge answered that the repository moved",
	codes.KindUnsupported:  "the forge does not serve this operation",
}

// textRefused is the words of a refusal no narrower kind describes.
const textRefused = "the forge refused the request"

// RefusedText is the message of a refusal the forge answered that kind maps
// to. It never carries the forge's own text, which can name the request it
// refused, so a consumer printing the message prints no request operand.
func RefusedText(kind codes.Kind) string {
	if !kind.Known() {
		kind = codes.KindUnknown
	}
	return refusedWords[kind]
}

// verdict is the family's reading of a refusal: its limit reader's, else its
// mapper's.
func (c *Conn) verdict(op string, resp *Response, answer *refusal) Verdict {
	if c.limit != nil {
		if limited, secondary := c.limit(resp.Status, resp.Header, resp.Body); limited {
			return Verdict{Kind: codes.KindRateLimited, Secondary: secondary}
		}
	}
	return c.mapper(op, resp.Status, resp.Header, answer.member(c.classOf))
}

// refusedAnswer reports an answer at a status req reads as an answer that the
// family still maps as a refusal ([Options.Refused]).
func (c *Conn) refusedAnswer(req *Request, resp *Response) bool {
	if c.refused == nil {
		return false
	}
	answer := readRefusal(&req.Row, resp.Body)
	return c.refused(resp.Status, answer.member(c.classOf))
}

// figures sets fe's Reading, Remaining, Reset and Pool from answer, as
// [limits.Read] reads it for family.
func figures(fe *Failure, answer *Response, family Product) {
	r, pool := limits.Read(limits.Product(family), answer.Status, answer.Header, answer.Body)
	fe.Reading, fe.Remaining, fe.Reset, fe.Pool = r, r.Remaining, limits.ResetAt(r.Reset), own(pool)
}

// classOf is the family's class for a refusal's message member, empty where the
// family reads none.
func (c *Conn) classOf(message string) string {
	if c.class == nil {
		return ""
	}
	return c.class(strings.TrimSpace(message))
}

// refusal is the part of a refusal's body a family's mapper reads: the instance's
// own message, and RFC 6750's error code, its description and the scope it names.
// None of it reaches a failure's message ([RefusedText]).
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

// member is what a mapper reads of r, its message classed by class.
func (r *refusal) member(class func(string) string) Member {
	instance := r.instanceText()
	return Member{Error: r.Error, Scope: r.Scope, Class: class(instance), Says: cmp.Or(r.Description, instance), Unread: r.unread}
}

// readRefusal decodes what a refusal's body states, the zero refusal where the
// body is not JSON, marked unread where the decode refused it. On a row that
// drops a member, a message that is not a string is left out before anything
// reads it, since its members can be the answer's own.
func readRefusal(row *Row, body []byte) refusal {
	var r refusal
	if err := decode(body, &r); err != nil {
		return refusal{unread: limits.DecodeRefused(body, err)}
	}
	if len(row.Dropped) > 0 && !bytes.HasPrefix(bytes.TrimSpace(r.Message), []byte(`"`)) {
		r.Message = nil
	}
	return r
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
func (c *Conn) log(ctx context.Context, req *Request, ex Exchange, status int, code, diag string, kind codes.Kind, answer *Response, started time.Time, cause Quoted, failed bool) {
	c.emit(ctx, req, &entry{
		answer: answer, ex: ex, code: code, diag: diag, cause: cause,
		sent: requestSlot(ctx).since(started), status: status, kind: kind, failed: failed,
	})
}

// logNetwork writes the line of fe, a call the network ended, with its one word
// as cause.
func (c *Conn) logNetwork(ctx context.Context, req *Request, fe *Failure, status int, started time.Time) {
	c.emit(ctx, req, &entry{
		ex: ExchangeOf(req), code: fe.Code, diag: fe.DiagID, cause: fe.Message, word: fe.Word,
		sent: requestSlot(ctx).since(started), status: status, kind: fe.Kind, failed: true,
	})
}

// entry is one per-request line. answer is the answer it records, nil for none,
// whose headers name the request id. operation adds
// the operation's own elapsed time, and undecoded the size and type of a body that
// did not decode.
type entry struct {
	answer    *Response
	ex        Exchange
	code      string
	diag      string
	cause     Quoted
	word      string
	sent      tally
	status    int
	kind      codes.Kind
	failed    bool
	operation bool
	undecoded bool
}

// refused reports whether e records a refusal and not an answer. What a read that
// is [Asking] goes on from is an answer, and so is a 404 for an owner the instance
// does not resolve, where the caller takes the next route or gets the error. So is a
// status of 400 or more without a diagnostic id: the request lists it in
// [Request.Answers].
func (e *entry) refused(ctx context.Context) bool {
	if e.status == http.StatusNotFound && e.code == codes.OwnerUnresolved {
		return false
	}
	if accepts, asking := ctx.Value(askingKey{}).(Accepts); asking && accepts(e.kind, e.code, e.answer) {
		return false
	}
	return e.failed || e.status >= 400 && e.diag != ""
}

// emit writes the line. It never carries a token, a URL's userinfo, a header value
// outside a closed shape and free of the exchange's secrets ([requestID],
// [mediaType]) or an unbounded body. The transport and method are empty, and the attempt absent,
// on a line that describes no exchange ([Exchange]). The diagnostic id is retained
// only here, so it is on every failure line but a context sentinel's, which names no
// operation. A refusal is logged at Warn ([entry.refused]). A success the retry seam
// retried is logged at Info, so the retry's cause reaches a log at that level.
func (c *Conn) emit(ctx context.Context, req *Request, e *entry) {
	level := slog.LevelDebug
	switch {
	case e.refused(ctx):
		level = slog.LevelWarn
	case e.sent.retriedOn.String() != "":
		level = slog.LevelInfo
	}
	var header http.Header
	if e.answer != nil {
		header = e.answer.Header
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
		"upstream_request_id", requestID(c.quoterOf(e.answer), upstreamRequestID(header)),
	)
	if e.cause.String() != "" {
		attrs = append(attrs, "error", e.cause)
	}
	if e.word != "" {
		attrs = append(attrs, "cause", e.word)
	}
	if e.sent.retriedOn.String() != "" {
		attrs = append(attrs, "retried_on", e.sent.retriedOn)
	}
	if start, ok := ctx.Value(startKey{}).(time.Time); ok && e.operation {
		attrs = append(attrs, "op_elapsed_ms", time.Since(start).Milliseconds())
	}
	if e.undecoded && e.answer != nil {
		attrs = append(attrs, "content_type", mediaType(header.Get("Content-Type")), "body_bytes", len(e.answer.Body))
	}
	// A fresh context, because most of these lines describe a context that is
	// already done, and a handler that honours cancellation would drop them.
	observe.Emit(ctx, func() { c.logger.Log(context.Background(), level, "forgeapi.request.ended", attrs...) })
}

// upstreamRequestIDHeaders is every name an in-scope product returns its own
// request id under, in the order the evidence rule reads them. GitLab answers
// X-Request-Id on every response, so its X-Gitlab-Meta, a JSON object, is not
// read. A product that returns none leaves the attribute empty.
var upstreamRequestIDHeaders = []string{"X-Request-Id", "X-GitHub-Request-Id"}

// upstreamRequestID is the id the instance named for this exchange, as it named
// it, empty where it named none; the line carries it only in a request id's
// shape ([requestID]).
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
	{Name: "X-Total", Required: true},
	{Name: "X-Gitlab-Meta", Required: true},
	{Name: "X-Gitea-Version", Required: true},
	{Name: "X-Forgejo-Version", Required: true},
}

// ownedBody encodes v for the cache and copies it out of the encoder's backing
// array. A served 304 is decoded from this projection under the decode bounds,
// which it can exceed where the wire did not, since every row gains each member
// its type encodes; one [decode] refuses is not kept, so the 304 is never
// refused where the 200 was answered.
func ownedBody(v any) ([]byte, error) {
	body, err := marshal(v)
	if err != nil {
		return nil, err
	}
	if err := decode(body, new(checked)); err != nil {
		return nil, err
	}
	return bytes.Clone(body), nil
}

// checked is a destination that builds nothing, for a body read only for
// whether [decode] accepts it: the check runs before the destination is known.
type checked struct{}

func (*checked) UnmarshalJSON([]byte) error { return nil }

// shapeOf names the Go type a body decodes into, which is what the kept projection
// answers for.
func shapeOf(v any) string {
	return fmt.Sprintf("%T", v)
}

type askingKey struct{}

// Accepts reports whether a read goes on from a refusal of kind and code. at is the
// answer that carried it, nil where none did or its body was not read whole.
type Accepts func(kind codes.Kind, code string, at *Response) bool

// NotFound is the [Accepts] of a read that asks whether something is there.
func NotFound(kind codes.Kind, _ string, at *Response) bool {
	return kind == codes.KindNotFound && at != nil
}

// Asking is ctx for a read that goes on from the refusals accepts holds, a
// family's own route that is not served for example: the per-request record of
// one is no warning.
func Asking(ctx context.Context, accepts Accepts) context.Context {
	return context.WithValue(ctx, askingKey{}, accepts)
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
// a REST route naming the value it decodes into, declared [ExchangeRead] and not
// [Request.Unconditional]: a preflight is never served from the cache. A
// document is a POST; the cache leaves a no-store request uncached, and keeps
// nothing when off.
func cacheable(req *Request) bool {
	return req.Exchange == ExchangeRead && req.Method == http.MethodGet && !req.Document && req.Into != nil && !req.Unconditional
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
