package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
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
	resp *transport.Response
	// enterprise is the edition the answer names, nil where it names none.
	enterprise *bool
	raw, shown string
}

// versionRead sends the family's version read, [spec.VersionRead], on ctx.
type versionRead func(ctx context.Context) (versionAnswer, error)

// versionHolder is a client's held instance version: its state, the window
// that state answers for, and the one read in flight.
type versionHolder struct {
	at      time.Time
	now     func() time.Time
	read    versionRead
	conn    *transport.Conn
	failure *transport.Failure
	// flight closes when the read in flight ends; nil while none is.
	flight  chan struct{}
	version string
	state   VersionState
	// admitted counts the reads begun and published the last one held, so
	// a read admitted earlier never replaces one admitted later.
	admitted, published uint64
	mu                  sync.Mutex
}

func newVersionHolder(conn *transport.Conn, now func() time.Time, read versionRead) *versionHolder {
	return &versionHolder{conn: conn, now: now, read: read}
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
	ctx, version, _, err := h.needState(ctx)
	return ctx, version, err
}

// needState is [versionHolder.need] with the state that answered it:
// VersionUnread where the error is one the holder does not hold, passed
// through from the read or the caller's context.
func (h *versionHolder) needState(ctx context.Context) (context.Context, string, VersionState, error) {
	ctx = transport.Priced(ctx)
	version, state, err := h.await(ctx)
	return ctx, version, state, err
}

// await answers from the held state, or sends the read, or waits for the one
// in flight and then asks the held state again.
func (h *versionHolder) await(ctx context.Context) (string, VersionState, error) {
	for {
		h.mu.Lock()
		if version, fe, ok := h.answer(); ok {
			state := h.state
			h.mu.Unlock()
			return version, state, heldCopy(fe)
		}
		done := h.flight
		if done == nil {
			h.flight = make(chan struct{})
			h.admitted++
			seq := h.admitted
			h.mu.Unlock()
			return h.send(ctx, seq)
		}
		h.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return "", VersionUnread, ctx.Err()
		}
	}
}

// answer is what the held state answers inside its window, false once it
// answers nothing; h.mu is held. A refresh refused or failed beside a held
// version keeps answering that version until the next refresh is due.
func (h *versionHolder) answer() (string, *transport.Failure, bool) {
	age := h.now().Sub(h.at)
	switch h.state {
	case VersionRead:
		if age < versionReadWindow {
			return h.version, nil, true
		}
	case VersionRefused, VersionFailed:
		if age >= versionHeldWindow {
			break
		}
		if h.version != "" {
			return h.version, nil, true
		}
		return "", h.failure, true
	case VersionUnread:
	}
	return "", nil, false
}

// send runs the read in flight on a context derived from ctx under its own
// bound, then publishes and answers its outcome.
func (h *versionHolder) send(ctx context.Context, seq uint64) (string, VersionState, error) {
	got, err := h.read(transport.Nested(ctx))
	state, held, out := h.outcome(ctx, spec.VersionRead, got, err)
	version := ""
	if state == VersionRead {
		version = got.shown
	}
	h.mu.Lock()
	if state != VersionUnread {
		h.publish(seq, state, version, held)
	}
	done := h.flight
	h.flight = nil
	kept := h.version
	h.mu.Unlock()
	close(done)
	switch {
	case state == VersionUnread:
		return "", state, out
	case state != VersionRead && kept != "":
		return kept, state, nil
	}
	return version, state, heldCopy(held)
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
	h.admitted++
	h.publish(h.admitted, state, got.shown, held)
}

// fresh is the instance's version for a write whose request the version
// chooses, sent by read as op's own preflight: the held refusal or failure
// inside its window with no request, else a read sent now, never the held
// version, since an upgrade or a rollback since it changes the request. It
// answers the read itself, which the caller chooses from, never what
// another read publishes meanwhile.
func (h *versionHolder) fresh(ctx context.Context, op string, read versionRead) (versionAnswer, error) {
	h.mu.Lock()
	if h.state == VersionRefused || h.state == VersionFailed {
		if h.now().Sub(h.at) < versionHeldWindow {
			fe := h.failure
			h.mu.Unlock()
			return versionAnswer{}, heldCopy(fe)
		}
	}
	h.admitted++
	seq := h.admitted
	h.mu.Unlock()
	got, err := read(ctx)
	state, held, out := h.outcome(ctx, op, got, err)
	h.mu.Lock()
	if state != VersionUnread {
		h.publish(seq, state, got.shown, held)
	}
	h.mu.Unlock()
	switch state {
	case VersionUnread:
		return versionAnswer{}, out
	case VersionRead:
		return got, nil
	case VersionRefused, VersionFailed:
	}
	return versionAnswer{}, heldCopy(held)
}

// publish holds state from the read admitted seq-th, unless a read admitted
// later already published; h.mu is held. A refusal or a failure keeps the
// version held before it.
func (h *versionHolder) publish(seq uint64, state VersionState, version string, held *transport.Failure) {
	if seq < h.published {
		return
	}
	h.published = seq
	h.state, h.at, h.failure = state, h.now(), held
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
			"cannot reach the forge: the version read outlived its bound of "+h.conn.Budget().OperationTimeout.String())
		return VersionFailed, h.failed(fe), nil
	}
	fe, ok := errors.AsType[*transport.Failure](err)
	switch {
	case !ok, fe.Source, fe.Status == 0 && fe.Dispatch != transport.DispatchPossible, fe.Kind == codes.KindRateLimited:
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
func (*versionHolder) failed(fe *transport.Failure) *transport.Failure {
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
