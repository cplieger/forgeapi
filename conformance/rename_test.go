package conformance

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// movedSelector is the selector the canonical subject's repository moved to.
const movedSelector = owner + "/" + repository + "-moved"

// githubRepositoryID is the id GitHub's redirect addresses the moved repository by.
const githubRepositoryID = "/repositories/42"

// githubRepositoryForgeID is the forge id githubRepositoryID names.
const githubRepositoryForgeID = 42

// movedInstance serves one case's fixture where the canonical subject's repository
// moved: every request under from, the repository's old address, answers a 301
// whose Location is the same request under to, path and query kept, and a request
// under to is answered by the fixture's route for the same request under from.
// resolved is what GitHub's id-addressed record answers at to itself, nil on the
// Gitea family, whose location needs no further read.
func movedInstance(t *testing.T, f fixture, from, to string, resolved []byte) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{spent: make([]int, len(f.Routes))}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxFixtureBody))
		if err != nil {
			body = nil
		}
		path := r.URL.EscapedPath()
		rec.record(sent{method: r.Method, path: path, query: r.URL.Query(), body: body})
		w.Header().Set("Content-Type", "application/json")
		witness(w.Header(), spec.GitHub)
		if rest, ok := underRepository(path, from); ok {
			location := to + rest
			if r.URL.RawQuery != "" {
				location += "?" + r.URL.RawQuery
			}
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		if resolved != nil && path == to {
			if _, err := w.Write(resolved); err != nil {
				t.Errorf("Setup: writing the moved record: %v", err)
			}
			return
		}
		asked := r
		if rest, ok := underRepository(path, to); ok {
			asked = r.Clone(r.Context())
			asked.URL.Path, asked.URL.RawPath = from+rest, ""
		}
		route, how := rec.take(f, asked, body)
		if how != answered {
			rec.miss(r.Method, path)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		for k, v := range route.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(route.Status)
		if _, err := w.Write(route.payload()); err != nil {
			t.Errorf("Setup: writing %s %s: %v", r.Method, path, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// underRepository reports whether path addresses the repository at prefix, the
// repository itself or anything beneath it, and answers the part after the prefix.
func underRepository(path, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok || (rest != "" && !strings.HasPrefix(rest, "/")) {
		return "", false
	}
	return rest, true
}

// renamedCall is what one case's operation answered on an instance whose
// repository moved, and the requests it sent after its prelude.
type renamedCall struct {
	got    any
	err    error
	sent   []sent
	misses []string
}

// callOn runs one case's prelude and operation on a client of srv, and answers what
// the operation alone answered and sent.
func callOn(t *testing.T, e spec.Entry, srv *httptest.Server, rec *recorder) renamedCall {
	t.Helper()
	op, ok := operationFor(e.Method)
	if !ok {
		t.Fatalf("Setup: the contract declares no case for %s", e.Method)
	}
	client := pagedClient(t, e.Product, srv, forgeapi.WithMutations(true))
	s := canonicalSubject(e.Product)
	if prelude := op.prelude; prelude != "" {
		runPrelude(t, e, prelude, client, s)
	}
	before := rec.count()
	got, err := guard(func() (any, error) { return op.call(t.Context(), client, s) })
	return renamedCall{got: got, err: err, sent: rec.since(before), misses: rec.misses()}
}

// checkMove holds one carrier to the moved repository: the forge id the
// redirect's location names, and a new home of the family a consumer can store,
// whose id decodes to the selector the resolving read names.
func checkMove(t *testing.T, call string, p spec.Product, got *forgeapi.Move, forgeID int64) {
	t.Helper()
	if got == nil || got.To == nil {
		t.Errorf("%s = move %+v, want one naming %q: the resolving read names it", call, got, movedSelector)
		return
	}
	if got.ForgeID != forgeID {
		t.Errorf("%s = forge id %d, want %d from the redirect's location", call, got.ForgeID, forgeID)
	}
	ref := got.To.Ref
	if ref.Selector != movedSelector || ref.Family != family(p) {
		t.Errorf("%s = new home %+v, want selector %q on %v", call, ref, movedSelector, family(p))
	}
	decoded, err := forgeapi.DecodeRepoRef(ref.ID, family(p))
	if err != nil || decoded.Selector != movedSelector {
		t.Errorf("%s = new home id %q decoding to (%+v, %v), want a reference to %q a consumer can store", call, ref.ID, decoded, err, movedSelector)
	}
}

// checkPricedArm holds what a call sent on a moved repository to the request count
// the case names and to the price the table publishes for the entry.
func checkPricedArm(t *testing.T, e spec.Entry, call renamedCall, want int) {
	t.Helper()
	if len(call.misses) > 0 {
		t.Errorf("%s on %s reached route(s) the moved instance does not answer: %v", e.Method, e.Product, call.misses)
	}
	if len(call.sent) != want {
		t.Errorf("%s on %s on a moved repository sent %d request(s) [%s], want %d", e.Method, e.Product, len(call.sent), describeRequests(call.sent), want)
	}
	items, names := 1, 0
	if op, ok := operationFor(e.Method); ok {
		names = op.pricedNames(canonicalSubject(e.Product))
		if op.items != nil && call.err == nil {
			items = op.items(call.got)
		}
	}
	if low, high := price(&e, items, names); len(call.sent) < low || len(call.sent) > high {
		t.Errorf("%s on %s on a moved repository sent %d request(s), want %d to %d for %d item(s): the table prices the rename arm",
			e.Method, e.Product, len(call.sent), low, high, items)
	}
}

// staleCode is the error a call answered, which must be the stale reference's.
func staleCode(t *testing.T, call string, err error) *forgeapi.Error {
	t.Helper()
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) || fe.Code != forgeapi.CodeRepoRefStale || fe.Kind != forgeapi.KindMoved {
		t.Errorf("%s = error %v, want code %q on %v", call, err, forgeapi.CodeRepoRefStale, forgeapi.KindMoved)
		return nil
	}
	return fe
}

// githubCarrierlessReads are GitHub's REST reads whose answer declares no move,
// so the rename reaches the caller through the moved refusal.
var githubCarrierlessReads = []string{"Client.RepoAffordances"}

// movedRecord is the id-addressed repository record GitHub answers for the moved
// repository: the recorded one where the case reads it, naming the new home.
func movedRecord(t *testing.T, f fixture) []byte {
	t.Helper()
	record := map[string]any{}
	for _, w := range f.Routes {
		if w.Path == "/repos/"+selector {
			if err := json.Unmarshal(w.Body, &record); err != nil {
				t.Fatalf("Setup: %s's repository record is not a JSON object: %v", f.path, err)
			}
		}
	}
	record["full_name"] = movedSelector
	record["id"] = githubRepositoryForgeID
	out, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("Setup: encoding the moved record: %v", err)
	}
	return out
}

// GitHub's REST arm meets the redirect on each read, and the location is
// id-addressed, so the new home costs one further read: a one-read call sends its
// read, the hop and the resolving read, after the connection's versions read,
// which is the arm the table prices.
func TestARenamedGitHubRepositorysRESTReadCostsItsReadItsHopAndOneResolvingRead(t *testing.T) {
	for _, method := range githubCarrierlessReads {
		e := requireEntry(t, spec.GitHub, method)
		t.Run(caseName(e), func(t *testing.T) {
			f, err := loadFixture(spec.GitHub, method)
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			srv, rec := movedInstance(t, f, "/repos/"+selector, githubRepositoryID, movedRecord(t, f))

			call := callOn(t, e, srv, rec)
			var moved *forgeapi.Move
			if fe := staleCode(t, method+" on "+string(spec.GitHub)+" on a moved repository", call.err); fe != nil {
				moved = fe.Moved
			}
			checkMove(t, method+" on "+string(spec.GitHub), spec.GitHub, moved, githubRepositoryForgeID)
			checkPricedArm(t, e, call, 4)
		})
	}
}
