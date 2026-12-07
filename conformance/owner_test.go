package conformance

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// requireOwnerArm fails a case whose entry names no owner scope. Both
// cross-repository lists carry one on every product, so an entry without it has
// lost a ruled arm, and skipping there would let the table opt out of the ruling
// the case holds.
func requireOwnerArm(t *testing.T, e spec.Entry) {
	t.Helper()
	if !strings.Contains(e.Exercises, "owner scope") {
		t.Fatalf("the table names no owner scope for %s on %s, want one on every product: %q", e.Method, e.Product, e.Exercises)
	}
}

// unresolvableOwner is an owner name in the shared form that no instance the
// answers below were measured on holds a namespace for.
const unresolvableOwner = "no-such-owner"

// newAnswerServerWith is newAnswerServer whose one answer also carries header.
func newAnswerServerWith(t *testing.T, e spec.Entry, status int, header http.Header, body string) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	setup := setupRoutes(t, e)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxFixtureBody))
		if err != nil {
			raw = nil
		}
		rec.record(sent{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query(), body: raw})
		w.Header().Set("Content-Type", "application/json")
		witness(w.Header(), e.Product)
		for i := range setup {
			if setup[i].matches(r, raw) {
				w.WriteHeader(setup[i].Status)
				if _, err := w.Write(setup[i].Body); err != nil {
					t.Errorf("Setup: writing the connection read's answer to %s %s: %v", r.Method, r.URL.EscapedPath(), err)
				}
				return
			}
		}
		if answerWitness(w, r, e.Product) {
			return
		}
		maps.Copy(w.Header(), header)
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the answer to %s %s: %v", r.Method, r.URL.EscapedPath(), err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// checkOwnerUnresolved holds the refusal of an owner the instance does not resolve.
func checkOwnerUnresolved(t *testing.T, e spec.Entry, method string, err error, status int) {
	t.Helper()
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Errorf("%s on %s under an unresolved owner = error %v, want a *forgeapi.Error with code %q", method, e.Product, err, forgeapi.CodeOwnerUnresolved)
		return
	}
	if fe.Code != forgeapi.CodeOwnerUnresolved {
		t.Errorf("%s on %s under an unresolved owner = code %q, want %q", method, e.Product, fe.Code, forgeapi.CodeOwnerUnresolved)
	}
	if fe.Kind != forgeapi.KindNotFound {
		t.Errorf("%s on %s under an unresolved owner = kind %v, want %v", method, e.Product, fe.Kind, forgeapi.KindNotFound)
	}
	if fe.Status != status {
		t.Errorf("%s on %s under an unresolved owner = status %d, want %d, the status the instance answered", method, e.Product, fe.Status, status)
	}
	if _, name, _ := strings.Cut(method, "."); !strings.Contains(fe.Op, name) {
		t.Errorf("%s on %s under an unresolved owner = Op %q, want the Client method's own spelling", method, e.Product, fe.Op)
	}
	if want := family(e.Product); fe.Family != want {
		t.Errorf("%s on %s under an unresolved owner = family %v, want %v", method, e.Product, fe.Family, want)
	}
	if fe.DiagID == "" {
		t.Errorf("%s on %s under an unresolved owner = empty DiagID, want one: the operation failed", method, e.Product)
	}
}

// notFound is an answer no route of either cross-repository list retries, for a case
// that holds only where the request went.
const notFound = `{"message":"404 Not Found"}`
