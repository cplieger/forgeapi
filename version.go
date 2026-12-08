package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// How long a held version state answers before the next operation that needs
// it reads again: a read a day, a refusal or a failure 10 minutes, under a
// poller's 15-minute floor so each poll may retry it.
const (
	versionReadWindow = 24 * time.Hour
	versionHeldWindow = 10 * time.Minute
)

// The held states' evidence details.
const (
	versionRefusedDetail = "the version endpoint refused this credential"
	versionFailedDetail  = "the instance's version could not be read"
)

// versionAnswer is one version read's outcome: the answer it came on, the
// version the body carried ("" where none) and as the answer quotes it.
type versionAnswer struct {
	resp       *transport.Response
	raw, shown string
}

// versionRead sends the family's version read as row ([spec.VersionRead] or
// [spec.VersionPreflight]) on ctx.
type versionRead func(ctx context.Context, preflight bool) (versionAnswer, error)

// versionHolder is a client's held instance version: its state, the window
// that state answers for, and one read in flight per row.
type versionHolder struct {
	at      time.Time
	now     func() time.Time
	read    versionRead
	conn    *transport.Conn
	failure *transport.Failure
	flights map[string]*versionFlight
	version string
	// order is the admission number of the flight last published, so an
	// answer from a flight admitted earlier never replaces a later one's.
	order uint64
	state VersionState
	mu    sync.Mutex
}

// versionFlight is one version read in flight. settled says it ended in a
// state, so a joiner may take its answer; otherwise each joiner sends its own.
type versionFlight struct {
	failure *transport.Failure
	done    chan struct{}
	version string
	settled bool
}

// versionOp is the version row a read or a preflight sends.
func versionOp(preflight bool) string {
	if preflight {
		return spec.VersionPreflight
	}
	return spec.VersionRead
}

func newVersionHolder(conn *transport.Conn, now func() time.Time, read versionRead) *versionHolder {
	return &versionHolder{conn: conn, now: now, read: read, flights: map[string]*versionFlight{}}
}

// held is the version and the state last held, for [Client.Caps].
func (h *versionHolder) held() (string, VersionState) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.version, h.state
}

// settled is the version and the state last held, with a copy of the
// refusal or failure held beside it, nil for none.
func (h *versionHolder) settled() (string, VersionState, *transport.Failure) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fe, _ := heldCopy(h.failure).(*transport.Failure)
	return h.version, h.state, fe
}

// need is the instance's version for a read that depends on it: the held one,
// or the held refusal or failure inside its window, else a read of
// [spec.VersionRead] it sends or joins. It answers ctx carrying the price the
// read counted in, on which the caller opens its own operation after, so the
// read spends its own bound and the caller's starts when the read ends.
func (h *versionHolder) need(ctx context.Context) (context.Context, string, error) {
	ctx = transport.Priced(ctx)
	version, err := h.await(ctx, spec.VersionRead)
	return ctx, version, err
}

// fresh is the version a write chooses its request from: never a held
// version, only the answer of a [spec.VersionPreflight] read it sends or
// joins, which it carries to its own request construction. A held refusal
// or failure inside its window answers with nothing sent. ctx is as need's.
func (h *versionHolder) fresh(ctx context.Context) (context.Context, string, error) {
	ctx = transport.Priced(ctx)
	version, err := h.await(ctx, spec.VersionPreflight)
	return ctx, version, err
}

func (h *versionHolder) await(ctx context.Context, row string) (string, error) {
	for {
		h.mu.Lock()
		if version, fe, ok := h.answer(row == spec.VersionRead); ok {
			h.mu.Unlock()
			return version, heldCopy(fe)
		}
		f := h.flights[row]
		if f == nil {
			f = &versionFlight{done: make(chan struct{})}
			h.flights[row] = f
			h.mu.Unlock()
			return h.send(ctx, row, f)
		}
		h.mu.Unlock()
		select {
		case <-f.done:
			if f.settled && row == spec.VersionPreflight {
				return f.version, heldCopy(f.failure)
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// answer is what the held state answers inside its window, false once it
// answers nothing; h.mu is held. A held version answers only a read, and a
// refresh refused or failed beside one keeps answering it until the next
// refresh is due.
func (h *versionHolder) answer(read bool) (string, *transport.Failure, bool) {
	age := h.now().Sub(h.at)
	switch h.state {
	case VersionRead:
		if read && age < versionReadWindow {
			return h.version, nil, true
		}
	case VersionRefused, VersionFailed:
		if age >= versionHeldWindow {
			break
		}
		if read && h.version != "" {
			return h.version, nil, true
		}
		return "", h.failure, true
	}
	return "", nil, false
}

// send runs f's read on a context derived from ctx under its own bound, then
// publishes and answers its outcome.
func (h *versionHolder) send(ctx context.Context, row string, f *versionFlight) (string, error) {
	var admitted atomic.Uint64
	order := transport.Admissions()
	got, err := h.read(transport.Admitted(transport.Nested(ctx), &admitted), row == spec.VersionPreflight)
	if n := admitted.Load(); n != 0 {
		order = n
	}
	state, held, out := h.outcome(ctx, row, got, err)
	version := ""
	if state == VersionRead {
		version = got.shown
	}
	h.mu.Lock()
	if state != VersionUnread {
		h.publish(order, state, version, held)
	}
	f.settled, f.version, f.failure = state != VersionUnread, version, held
	delete(h.flights, row)
	kept := h.version
	h.mu.Unlock()
	close(f.done)
	switch {
	case state == VersionUnread:
		return "", out
	case state != VersionRead && row == spec.VersionRead && kept != "":
		return kept, nil
	}
	return version, heldCopy(held)
}

// detected publishes Open's detection read, the family's version read sent
// as op's own.
func (h *versionHolder) detected(ctx context.Context, op string, got versionAnswer, err error) {
	state, held, _ := h.outcome(ctx, op, got, err)
	if state == VersionUnread {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.publish(transport.Admissions(), state, got.shown, held)
}

// publish holds state unless a later-admitted flight's is held; h.mu is held.
// A refusal or a failure keeps the version held before it.
func (h *versionHolder) publish(order uint64, state VersionState, version string, held *transport.Failure) {
	if order < h.order {
		return
	}
	h.order, h.state, h.at, h.failure = order, state, h.now(), held
	if state == VersionRead {
		h.version = version
	}
}

// outcome is the state a read on ctx ended in, with the failure that state
// holds, or, where it holds none, what the read answers its sender
// unchanged: not attempted (the sender's context ended, nothing reached the
// instance) or a limit answer, whose hold the governor keeps.
func (h *versionHolder) outcome(ctx context.Context, op string, got versionAnswer, err error) (VersionState, *transport.Failure, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return VersionUnread, nil, ctxErr
	}
	if err == nil {
		if got.raw != "" {
			return VersionRead, nil, nil
		}
		fe := h.conn.Fail(ctx, op, transport.REST(http.MethodGet), got.resp, "", codes.KindUpstream, "the version endpoint answered no version")
		return VersionFailed, h.failed(fe), nil
	}
	if transport.OperationExpired(ctx, err) {
		fe := h.conn.Fail(ctx, op, transport.REST(http.MethodGet), nil, CodeUnreachable, codes.KindTransient,
			"cannot reach "+h.conn.APIBase().Host+": the version read outlived its bound of "+h.conn.Budget().OperationTimeout.String())
		return VersionFailed, h.failed(fe), nil
	}
	fe, ok := errors.AsType[*transport.Failure](err)
	switch {
	case !ok, fe.Status == 0 && !fe.Wrote, fe.Kind == codes.KindRateLimited:
		return VersionUnread, nil, err
	case fe.Kind == codes.KindUnauthorized, fe.Kind == codes.KindForbidden:
		held := withEvidence(fe, versionRefusedDetail)
		held.Evidence.Needs = versionNeeds(h.conn.Product(), fe)
		return VersionRefused, held, nil
	}
	return VersionFailed, h.failed(fe), nil
}

// failed is fe held as a failed read: retryable, but for a body the bounded
// decode refused, which comes again.
func (h *versionHolder) failed(fe *transport.Failure) *transport.Failure {
	held := withEvidence(fe, versionFailedDetail)
	held.Retryable = !fe.BodyRefused
	return held
}

// versionNeeds is what a read p refused with fe needs: what the refusal
// named, else the version row's requirement in the credential form fe shows.
func versionNeeds(p transport.Product, fe *transport.Failure) []transport.Quoted {
	if len(fe.Needs) > 0 {
		return slices.Clone(fe.Needs)
	}
	needs := spec.VersionNeeds(specProduct(p))
	if p == transport.ProductGitLab {
		needs = gitlabVersionNeeds(fe.Form, needs)
	}
	var out []transport.Quoted
	for _, need := range needs {
		out = append(out, transport.Own(need))
	}
	return out
}

// gitlabVersionNeeds is GitLab's version requirement narrowed to the
// credential form a refusal named, needs where it named none.
func gitlabVersionNeeds(form transport.Form, needs []string) []string {
	switch form {
	case transport.FormLegacy:
		return []string{spec.NeedReadAPI}
	case transport.FormGranular:
		return []string{spec.NeedMetadataRead}
	}
	return needs
}

// withEvidence is a copy of fe carrying the held state's evidence.
func withEvidence(fe *transport.Failure, detail string) *transport.Failure {
	held := *fe
	held.Needs = slices.Clone(fe.Needs)
	held.Evidence = transport.Evidence{Source: string(EvidenceMetadata), Detail: transport.Own(detail)}
	return &held
}

// heldCopy answers fe, a held failure every caller shares, as a copy whose
// slices are its own, and nil for none.
func heldCopy(fe *transport.Failure) error {
	if fe == nil {
		return nil
	}
	out := *fe
	out.Needs, out.Evidence.Needs = slices.Clone(fe.Needs), slices.Clone(fe.Evidence.Needs)
	return &out
}
