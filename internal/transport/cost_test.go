package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// costs installs an After that keeps every answer it is told of.
func costs(seen *[]Answered) option {
	return withAttemptHook(AttemptHook{After: func(_ context.Context, _ Attempt, ans Answered) { *seen = append(*seen, ans) }})
}

func checkCost(t *testing.T, got *Answered, billed bool, cost int, known bool) {
	t.Helper()
	if got.Billed != billed || got.Cost != cost || got.CostKnown != known {
		t.Errorf("After was told billed %t, cost %d, known %t, want %t, %d, %t", got.Billed, got.Cost, got.CostKnown, billed, cost, known)
	}
}

// TestEachAnswerStatesWhatItCost: the cost After is told is measured, never an
// estimate; 1 for a billed REST request, 0 for a GitHub 304 to an authorized
// conditional read, a gitlab.com or Gitea 304 still 1, a GitHub query its own
// rateLimit.cost, and a mutation or an attempt no answer arrived for unknown.
func TestEachAnswerStatesWhatItCost(t *testing.T) {
	t.Run("a_not_modified_answer_is_billed_as_the_product_bills_it", func(t *testing.T) {
		for _, test := range []struct {
			name string
			free bool
			cost int
		}{
			{name: "github", free: true, cost: 0},
			{name: "a_product_billing_every_answer", free: false, cost: 1},
		} {
			t.Run(test.name, func(t *testing.T) {
				var seen []Answered
				o := newOrigin(`{"login":"octo"}`, `"v1"`)
				opts := testOptions()
				opts.FreeNotModified = test.free
				c := openConnWith(t, Config{WebBaseURL: serveOrigin(t, o).URL}, opts, costs(&seen))
				for range 2 {
					if _, _, err := read(t, c, nil); err != nil {
						t.Fatal(err)
					}
				}
				if len(seen) != 2 || !seen[1].NotModified {
					t.Fatalf("Setup: After was told %+v, want a 200 then a 304", seen)
				}
				checkCost(t, &seen[0], true, 1, true)
				checkCost(t, &seen[1], test.cost == 1, test.cost, true)
			})
		}
	})
	t.Run("a_github_document", func(t *testing.T) {
		for _, test := range []struct {
			name, body string
			cost       int
			known      bool
		}{
			{name: "a_query_reports_its_cost", body: `{"data":{"viewer":{"login":"octo"},"rateLimit":{"cost":7}}}`, cost: 7, known: true},
			{name: "a_mutation_reports_none", body: `{"data":{"enablePullRequestAutoMerge":{"clientMutationId":null}}}`},
			{name: "an_answer_with_no_data", body: `{"errors":[{"message":"bad"}]}`},
			{name: "a_negative_cost", body: `{"data":{"rateLimit":{"cost":-1}}}`},
		} {
			t.Run(test.name, func(t *testing.T) {
				var seen []Answered
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(test.body))
				}))
				t.Cleanup(srv.Close)
				c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), costs(&seen))
				req := &Request{Op: "Document", Method: http.MethodPost, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/graphql", Document: true, Body: map[string]string{"query": "{viewer{login}}"}}
				_, _ = c.Do(Call(t.Context(), req.Op), req)
				if len(seen) != 1 {
					t.Fatalf("After ran %d time(s), want 1", len(seen))
				}
				checkCost(t, &seen[0], true, test.cost, test.known)
			})
		}
	})
	t.Run("an_attempt_no_answer_arrived_for", func(t *testing.T) {
		var seen []Answered
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withRetries(0), costs(&seen))
		if _, _, err := read(t, c, nil); err == nil {
			t.Fatal("Setup: a read of a closed instance succeeded")
		}
		if len(seen) != 1 {
			t.Fatalf("After ran %d time(s), want 1", len(seen))
		}
		checkCost(t, &seen[0], false, 0, false)
	})
}
