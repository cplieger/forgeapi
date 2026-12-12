package conformance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// Every operation answers nil, a *forgeapi.Error or a context sentinel returned
// unchanged, and Open's detection read is no exception: a read its own context
// ended answers that context's sentinel, whatever header the cut answer carried
// or lacked, rather than reading the cut as the family's absence.
func TestADetectionReadEndedByItsContextAnswersTheContextsOwnSentinel(t *testing.T) {
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if foreignDetection(r, p) {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				cancel()
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
					t.Errorf("Setup: the request to %s outlived its cancelled context by ten seconds", r.URL.EscapedPath())
				}
			}))
			t.Cleanup(srv.Close)
			opts := offlineOptions(srv)
			conn, err := static(forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(p)}, placeholderToken, opts...)
			if err != nil {
				t.Fatalf("Setup: NewStaticSource: %v", err)
			}

			_, err = guard(func() (*forgeapi.Client, error) { return forgeapi.Open(ctx, conn, opts...) })
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Open on %s cancelled during its detection read = error %v, want %v", p, err, context.Canceled)
			}
			if fe, folded := errors.AsType[*forgeapi.Error](err); folded {
				t.Errorf("Open on %s cancelled during its detection read = code %q, want the context's sentinel unchanged", p, fe.Code)
			}
		})
	}
}
