package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/callmark"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/jsonx/v2"
)

// Attempt is one physical attempt as the attempt hook is told of it. It is a
// copy: nothing the hook writes to it reaches the exchange.
type Attempt struct {
	Op       string
	Variant  string
	Pool     string
	Instance string
	Quota    Quota
	Joined   Quota
	Family   Product
	Try      int
	Seq      uint64
	Estimate int
	Points   int
	Write    bool
	Person   bool
}

// Answered is how one attempt ended, as [AttemptHook.After] is told of it: the
// wire's own status, 0 where no answer arrived, the answer's figures, what it
// cost, whether the request left and how the attempt reads. The pool stays
// [Quoted] until the root's answerOf.
type Answered struct {
	Pool        Quoted
	Reading     limits.Reading
	Elapsed     time.Duration
	Status      int
	Cost        int
	Dispatch    Dispatch
	Result      Result
	NotModified bool
	Billed      bool
	CostKnown   bool
}

// Dispatch is whether an attempt's request left. The zero value is
// DispatchPossible, the reading that keeps an estimate spent.
type Dispatch int

// The Dispatch members.
const (
	// DispatchPossible is a request written in part or whole with no
	// complete status line read: a reset, a timeout, a cancellation after
	// the write.
	DispatchPossible Dispatch = iota
	// DispatchUnsent is a request of which no byte was written: the context
	// ended, the dial failed, or the address policy or the proxy refused.
	DispatchUnsent
	// DispatchAnswered is a request whose status line was read.
	DispatchAnswered
)

// Result is the bounded reading of how an attempt ended. The zero value is
// ResultUnknown, an answer that can follow an executed write.
type Result int

// The Result members.
const (
	// ResultUnknown is a write answered 5xx or with a status no row maps,
	// answered success with a body cut short, over its cap or refused by the
	// whole-body validation, or a mutation answered errors beside its data.
	ResultUnknown Result = iota
	// ResultOK is an answer the exchange reads as success: a 2xx, a 304, or a
	// status its row lists as an answer.
	ResultOK
	// ResultError is an answer mapped to an error that proves no change.
	ResultError
	// ResultLimited is a rate-limited answer that proves the exchange did not
	// run.
	ResultLimited
	// ResultLost is a request that may have left with no answer read
	// ([DispatchPossible]).
	ResultLost
	// ResultUnsent is a request that never left ([DispatchUnsent]).
	ResultUnsent
)

// AttemptHook is the consumer's hook on every physical attempt. A non-nil
// error from Before refuses the attempt: it is not sent, has no After and is
// never retried. After runs once for each attempt Before admitted.
type AttemptHook struct {
	Before func(ctx context.Context, a Attempt) error
	After  func(ctx context.Context, a Attempt, ans Answered)
}

// seq numbers every attempt of the process, so Before and After of one attempt
// carry the same number and no two attempts share one.
var seq atomic.Uint64

// triesKey carries one exchange's [tries], which [Conn.Do] opens so a retry
// and a 401 replay of the exchange number on from its first attempt.
type triesKey struct{}

// tries is one exchange's attempt count, how its latest admitted attempt
// ended, nil where none did or it ended on a redirect, which redirected
// records, its latest attempt's [Dispatch], and the [UnsentWatch] on it.
type tries struct {
	last       atomic.Pointer[ending]
	watch      *UnsentWatch
	dispatch   atomic.Int64
	n          atomic.Int32
	redirected atomic.Bool
}

// withTries opens the exchange's tries, taking the watch off ctx so a request
// sent on the exchange's context is not watched as the exchange's own.
func withTries(ctx context.Context) context.Context {
	t := new(tries)
	t.dispatch.Store(int64(DispatchUnsent))
	if w, _ := ctx.Value(unsentWatchKey{}).(*UnsentWatch); w != nil {
		t.watch = w
		ctx = context.WithValue(ctx, unsentWatchKey{}, (*UnsentWatch)(nil))
	}
	return context.WithValue(ctx, triesKey{}, t)
}

func (t *tries) watched() *UnsentWatch {
	if t == nil {
		return nil
	}
	return t.watch
}

// sent records d as the exchange's latest attempt's dispatch.
func (t *tries) sent(d Dispatch) {
	if t != nil {
		t.dispatch.Store(int64(d))
	}
}

// dispatched is the exchange's latest attempt's dispatch, [DispatchUnsent]
// where no attempt was sent.
func (t *tries) dispatched() Dispatch {
	if t == nil {
		return DispatchUnsent
	}
	return Dispatch(t.dispatch.Load())
}

func triesOf(ctx context.Context) *tries {
	t, _ := ctx.Value(triesKey{}).(*tries)
	return t
}

// nextTry is the attempt's Try: one more than the exchange's latest, or the
// same after a redirect, since neither the retry layer nor a 401 replay
// resends a 3xx and the next attempt is the hop net/http follows.
func nextTry(ctx context.Context) int {
	t := triesOf(ctx)
	switch {
	case t == nil:
		return 1
	case t.redirected.Load():
		return int(t.n.Load())
	}
	return int(t.n.Add(1))
}

// ended records how an admitted attempt ended. A redirect is no answer a
// retry or a 401 replay follows, so a refused hop answers
// [codes.AttemptRefused].
func (t *tries) ended(resp *http.Response, err error, body []byte, failed error, wrote bool) {
	if t == nil {
		return
	}
	t.redirected.Store(err == nil && resp.StatusCode/100 == 3)
	switch {
	case err != nil:
		t.last.Store(&ending{err: err, wrote: wrote})
	case resp.StatusCode/100 == 3:
		t.last.Store(nil)
	default:
		t.last.Store(&ending{resp: resp, body: body, failed: failed})
	}
}

// forget drops how the latest attempt ended, its answer's body included.
func (t *tries) forget() {
	if t != nil {
		t.last.Store(nil)
	}
}

func (t *tries) latest() *ending {
	if t == nil {
		return nil
	}
	return t.last.Load()
}

// lost reports an exchange whose latest admitted attempt was written, in part
// or whole, and read no answer ([DispatchPossible]).
func (t *tries) lost() bool {
	e := t.latest()
	return e != nil && e.err != nil && e.wrote
}

// ending is how one attempt ended: its answer with the body the attempt layer
// read, or the read's failure, or the attempt's own error and whether the
// request was written before it.
type ending struct {
	resp   *http.Response
	err    error
	failed error
	body   []byte
	wrote  bool
}

// again answers the ending once more as the exchange's own, over a fresh body.
func (e *ending) again() (*http.Response, error) {
	if e.err != nil {
		return nil, e.err
	}
	resp := *e.resp
	resp.Body = heldBody(e.body, e.failed)
	return &resp, nil
}

// exchangeKey carries the request's declaration to the attempt layer, which
// reads it, never the method or the call's context, on every send.
type exchangeKey struct{}

// declared is what the attempt layer reads of a [Request]: its row, its
// kind, the statuses its row reads as answers, whether it carries a
// document or a secret of its own, and whether it needs the whole grant.
type declared struct {
	sent       url.Values
	answers    []int
	root       []string
	path       string
	slashes    []int
	row        Row
	kind       ExchangeKind
	document   bool
	noRedirect bool
	secret     bool
	wholeGrant bool
}

func (c *Conn) withExchange(ctx context.Context, req *Request) context.Context {
	row := req.Row
	row.Estimate = max(row.Estimate, 1)
	path, slashes, _ := c.escapedPath(req)
	return context.WithValue(ctx, exchangeKey{}, declared{
		row: row, kind: req.Exchange, answers: req.Answers, document: req.Document,
		noRedirect: req.NoRedirect, root: c.boundary(req), sent: req.Query, path: path, slashes: slashes,
		secret: len(req.Secrets) > 0, wholeGrant: req.WholeGrant,
	})
}

// declares reports whether every key of a hop's query is one the row declares
// or the request sent; a query that does not parse declares nothing.
func (d *declared) declares(rawQuery string) bool {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return false
	}
	for key := range values {
		if !slices.Contains(d.row.Query, key) && !d.sent.Has(key) {
			return false
		}
	}
	return true
}

// outside is why u is off the exchange's endpoint root, empty where it is
// under it; a path the comparison refuses keeps that refusal's reason.
func (d *declared) outside(u *url.URL) string {
	escaped := u.EscapedPath()
	path, fe := pathSegments(escaped, d.keptSlashes(escaped))
	switch {
	case fe != nil:
		return "redirect hop's " + fe.Message.String()
	case !pathUnder(path, d.root):
		return "redirect hop leaves the request's endpoint root"
	}
	return ""
}

// keptSlashes is the offsets in escaped of the %2F the request's builder
// wrote, where both paths end in the same whole segments that hold them: a
// forge that moves a repository rewrites the route's head and sends the rest
// as it was sent (GitLab lib/api/helpers.rb url_with_project_id, Gitea
// services/context/repo.go RedirectToRepo). Any other encoded "/" stays
// refused.
func (d *declared) keptSlashes(escaped string) []int {
	n := 0
	for n < len(d.path) && n < len(escaped) && d.path[len(d.path)-1-n] == escaped[len(escaped)-1-n] {
		n++
	}
	from := strings.IndexByte(d.path[len(d.path)-n:], '/')
	if from < 0 {
		return nil
	}
	from += len(d.path) - n
	var kept []int
	for _, at := range d.slashes {
		if at > from {
			kept = append(kept, at+len(escaped)-len(d.path))
		}
	}
	return kept
}

func exchangeOf(ctx context.Context) declared {
	d, _ := ctx.Value(exchangeKey{}).(declared)
	return d
}

// hooked runs the hook around each attempt next sends. It sits beneath the
// retry layer and above the cache guard, so a 304 the cache serves is still the
// wire's 304 here; a refusal comes back as a [*refusedAttemptError].
type hooked struct {
	next http.RoundTripper
	conn *Conn
	hook AttemptHook
}

func (h hooked) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx := r.Context()
	// An attempt the governor or Before refuses leaves nothing, whatever an
	// earlier attempt of the exchange did.
	triesOf(ctx).sent(DispatchUnsent)
	decl, try, op := exchangeOf(ctx), nextTry(ctx), opFrom(r)
	key, row := h.conn.charge(op, &decl.row)
	a := Attempt{
		Op: op, Variant: variantOf(ctx), Pool: h.conn.gov.current(key, row), Family: h.conn.family,
		Instance: h.conn.gov.quota().Instance,
		Write:    decl.kind == ExchangeWrite, Person: callmark.IsPerson(ctx), Try: try, Estimate: decl.row.Estimate, Points: decl.row.Points,
	}
	if until, ok := h.conn.gov.polled(op, r.URL.Path); ok && decl.kind == ExchangeRead {
		h.conn.rollback(ctx, nil)
		return nil, &heldAttemptError{failure: h.conn.pollHeld(op, until)}
	}
	res, held := h.conn.admit(ctx, &decl, op, a.Pool)
	if held != nil {
		h.conn.rollback(ctx, nil)
		return nil, &heldAttemptError{failure: held}
	}
	a.Seq, a.Quota = seq.Add(1), h.conn.gov.quota()
	if err := h.gate(ctx, &a, res); err != nil {
		return nil, err
	}
	r, err := h.conn.authorize(r, op, &decl)
	if err == nil {
		err = h.conn.unheld(ctx, op, &decl, res)
	}
	if err != nil {
		return nil, h.unsent(ctx, &a, res, err)
	}
	ctx = r.Context()
	if watch := triesOf(ctx).watched(); watch != nil {
		var once sync.Once
		r = r.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteHeaderField: func(string, []string) { once.Do(watch.wrote) },
		}))
	}
	started := time.Now()
	resp, err := h.next.RoundTrip(r)
	// A refused third dial follows a stream a connection dropped, which the
	// forge may have processed.
	out := settlement{wrote: err == nil || !httpclient.Unsent(err) || errors.Is(err, errThirdDial), answered: err == nil}
	ans := Answered{Elapsed: time.Since(started), Dispatch: DispatchUnsent, Result: ResultUnsent}
	if out.wrote {
		ans.Dispatch, ans.Result = DispatchPossible, ResultLost
	}
	var body []byte
	if err == nil {
		body = bodyCheckOn(ctx).validate(resp)
		var pool string
		out.reading, pool = limits.Read(limits.Product(h.conn.family), resp.StatusCode, resp.Header, body)
		if decl.document && h.conn.family == ProductGitHub {
			limits.ReadDocument(&out.reading, resp.StatusCode, resp.Header, body)
		}
		ans.Pool, out.name = own(pool), pool
		ans.Status, ans.NotModified = resp.StatusCode, resp.StatusCode == http.StatusNotModified
		ans.Reading, ans.Dispatch = out.reading, DispatchAnswered
		ans.Result = resultOf(&decl, resp.StatusCode, out.reading.Limited, bodyCheckOn(ctx).unread(), body)
		ans.Billed = billed(h.conn.freeNotModified, r, resp.StatusCode)
		out.free = !ans.Billed
		ans.Cost, ans.CostKnown = h.conn.costOf(&decl, ans.Billed, body)
	}
	h.conn.gov.settle(res, key, row, out)
	h.conn.gov.poll(op, r.URL.Path, out.reading.PollInterval)
	triesOf(ctx).ended(resp, err, body, bodyCheckOn(ctx).failure(), out.wrote)
	triesOf(ctx).sent(ans.Dispatch)
	if h.hook.After != nil {
		h.hook.After(ctx, a, ans)
	}
	return resp, err
}

// gate runs the hook's Before for a through the handoff, rolling the
// admission back where either refuses the attempt.
func (h hooked) gate(ctx context.Context, a *Attempt, res *reservation) error {
	if h.hook.Before == nil {
		return nil
	}
	leave, err := h.conn.gov.handoff.enter(ctx, h.conn.gov, a)
	if err != nil {
		h.conn.rollback(ctx, res)
		return err
	}
	if err := h.before(ctx, a, leave); err != nil {
		h.conn.rollback(ctx, res)
		return &refusedAttemptError{err: KeepCause(err, textAttemptRefused), previous: triesOf(ctx).latest()}
	}
	return nil
}

// unheld is the deferral of an admitted attempt a hold now stands against:
// one on the account its token bound it to ([Conn.token]), or one an answer
// stated while it waited in Before or on its token, or the call's own end,
// which net/http answers before it asks for a connection and so without the
// proof that nothing left.
func (c *Conn) unheld(ctx context.Context, op string, d *declared, res *reservation) error {
	held, ok := c.gov.standing(res)
	if !ok {
		return ctx.Err()
	}
	observe.Emit(ctx, func() { c.gov.deferred(op) })
	return &heldAttemptError{failure: c.deferred(op, d.kind, &held)}
}

// unsent completes an admitted attempt its credential refused or a hold
// deferred: its admission rolled back and its one After, sent nothing.
func (h hooked) unsent(ctx context.Context, a *Attempt, res *reservation, err error) error {
	h.conn.rollback(ctx, res)
	triesOf(ctx).ended(nil, err, nil, nil, false)
	if h.hook.After != nil {
		h.hook.After(ctx, *a, Answered{Dispatch: DispatchUnsent, Result: ResultUnsent})
	}
	return err
}

// before runs the hook's Before for a, then leave, even when Before panics,
// so the handoff never waits on a Before that is gone.
func (h hooked) before(ctx context.Context, a *Attempt, leave func()) error {
	defer leave()
	return h.hook.Before(ctx, *a)
}

// resultOf reads an answered attempt: a limited answer first, a document's
// limit at 200 included, then success, a mutation's by its envelope, and on
// a write a status that cannot prove the forge did not act is unknown.
func resultOf(decl *declared, status int, limited, unread bool, body []byte) Result {
	success := status/100 == 2 || status == http.StatusNotModified || slices.Contains(decl.answers, status)
	write := decl.kind == ExchangeWrite
	switch {
	case limited && !slices.Contains(decl.answers, status):
		return ResultLimited
	case success && unread && write:
		return ResultUnknown
	case success && write && decl.document:
		return mutationResult(body)
	case success && !unread:
		return ResultOK
	case write && status/100 != 4:
		return ResultUnknown
	}
	return ResultError
}

// mutationResult reads a document write answered success by its envelope:
// errors with no data entry mean the document never executed, and errors
// beside a data entry, null included, or an envelope that does not decode, mean
// it may have
// (https://spec.graphql.org/October2021/#sec-Data).
func mutationResult(body []byte) Result {
	var envelope map[string]json.RawMessage
	if jsonx.Unmarshal(body, &envelope, jsonx.Limits{}) != nil {
		return ResultUnknown
	}
	errs, data := envelope["errors"], envelope["data"]
	switch {
	case len(errs) == 0 || string(errs) == "null" || string(errs) == "[]":
		return ResultOK
	case data == nil:
		return ResultError
	}
	return ResultUnknown
}

// costOf is what an answered attempt drew from its pool: 1 for a billed
// request, 0 for one the product does not bill, and on GitHub a document's own
// rateLimit.cost, unknown where it reports none.
func (c *Conn) costOf(decl *declared, billed bool, body []byte) (int, bool) {
	switch {
	case decl.document && c.family == ProductGitHub:
		return limits.DocumentCost(body)
	case billed:
		return 1, true
	}
	return 0, true
}

// textAttemptRefused is every rendering of an attempt hook's refusal, whose own
// error is kept behind a [Cause], since its text may name the request.
const textAttemptRefused = "the attempt hook refused this attempt"

// refusedAttemptError is the attempt hook's refusal of an attempt it sent nowhere,
// which [retryCheck] never retries. previous is how the exchange's last admitted
// attempt ended, which [Conn.Do] answers in place of [codes.AttemptRefused] for a
// refused retry or 401 replay, nil for a first attempt.
type refusedAttemptError struct {
	err      error
	previous *ending
}

func (e *refusedAttemptError) Error() string { return e.err.Error() }

func (e *refusedAttemptError) Unwrap() error { return e.err }

// unsentAttemptError is an admitted attempt its credential refused, completed
// unsent and never retried; [Conn.transportError] answers err.
type unsentAttemptError struct{ err error }

func (e *unsentAttemptError) Error() string { return e.err.Error() }

func (e *unsentAttemptError) Unwrap() error { return e.err }

// heldAttemptError is an attempt the governor held, sent nowhere and never
// retried; [Conn.transportError] answers its [Failure].
type heldAttemptError struct{ failure *Failure }

func (e *heldAttemptError) Error() string { return e.failure.Error() }

func (e *heldAttemptError) Unwrap() error { return e.failure }
