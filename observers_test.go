package forgeapi_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// TestTheAttemptHookSeesEveryAttemptBeneathTheRetryLayer holds the hook's
// position: a read the retry layer sent twice reaches Before and After twice,
// numbered by Try, with one Seq per attempt shared by its Before and After, and
// After told the wire's own status of each.
func TestTheAttemptHookSeesEveryAttemptBeneathTheRetryLayer(t *testing.T) {
	var served atomic.Int64
	srv := httptest.NewServer(answeringVersion(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if served.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			if _, err := io.WriteString(w, `{"message":"unavailable"}`); err != nil {
				t.Errorf("Setup: writing the first answer: %v", err)
			}
			return
		}
		if _, err := io.WriteString(w, `{"id":42,"login":"observed"}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	var before, after []forgeapi.Attempt
	var statuses []int
	client, err := forgeapi.Open(context.Background(), withStatic(t, pin(forgeapi.Connection{WebBaseURL: srv.URL}, forgeapi.FamilyGitea), forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true)),
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		afterOpen(forgeapi.AttemptHook{
			Before: func(_ context.Context, a forgeapi.Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				before = append(before, a)
				return nil
			},
			After: func(_ context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
				mu.Lock()
				defer mu.Unlock()
				after = append(after, a)
				statuses = append(statuses, ans.Status)
			},
		}),
	)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open(%q): %v", srv.URL, err)
	}
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("Whoami over one retried request = %v, want the answer", err)
	}
	if got := served.Load(); got != 2 {
		t.Fatalf("the instance served %d request(s), want 2: the unavailable answer and the one that followed it", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(before) != 2 || len(after) != 2 {
		t.Fatalf("the hook saw %d Before and %d After, want 2 of each: it sits beneath the retry layer", len(before), len(after))
	}
	for i, a := range before {
		if a.Op != "Whoami" || a.Try != i+1 || a.Write || a.Family != forgeapi.FamilyGitea {
			t.Errorf("Before %d = %+v, want Whoami, try %d, a read on %v", i, a, i+1, forgeapi.FamilyGitea)
		}
		if after[i].Seq != a.Seq {
			t.Errorf("After %d carries Seq %d, want its Before's %d", i, after[i].Seq, a.Seq)
		}
	}
	if before[0].Seq == before[1].Seq {
		t.Errorf("both attempts carry Seq %d, want one each", before[0].Seq)
	}
	if !slices.Equal(statuses, []int{http.StatusServiceUnavailable, http.StatusOK}) {
		t.Errorf("After was told statuses %v, want [503 200], each attempt's own", statuses)
	}
}

// TestARepositoryIdentifierRoundTripsAndAMalformedOneIsRefused holds the published
// decoder against the published encoder, and holds its refusal to the code it
// documents: a derived identifier is consumer-controlled input on its way into a
// request path, so a decode that let a bad one through would let it reach a URL.
func TestARepositoryIdentifierRoundTripsAndAMalformedOneIsRefused(t *testing.T) {
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	got, err := forgeapi.DecodeRepoRef(ref.Encode(), forgeapi.FamilyGitHub)
	if err != nil {
		t.Fatalf("DecodeRepoRef(%q, %q) = %v, want the reference", ref.Encode(), forgeapi.FamilyGitHub, err)
	}
	if got.Selector != ref.Selector || got.Family != forgeapi.FamilyGitHub || got.ID != ref.Encode() {
		t.Errorf("DecodeRepoRef(RepoRef.Encode()) = %+v, want the selector %q on %q with the identifier it decoded",
			got, ref.Selector, forgeapi.FamilyGitHub)
	}
	if got.DisplayPath != ref.Selector {
		t.Errorf("DecodeRepoRef(%q).DisplayPath = %q, want %q", ref.Encode(), got.DisplayPath, ref.Selector)
	}
	for _, id := range []string{
		"example/example",
		forgeapi.RepoIDPrefix + "zz",
		forgeapi.RepoIDPrefix + "2e2e",
		forgeapi.RepoIDPrefix + "612f622f63",
	} {
		_, err := forgeapi.DecodeRepoRef(id, forgeapi.FamilyGitHub)
		var fe *forgeapi.Error
		if !errors.As(err, &fe) || fe.Code != forgeapi.CodeRepoRefInvalid {
			t.Errorf("DecodeRepoRef(%q, %q) = %v, want %q", id, forgeapi.FamilyGitHub, err, forgeapi.CodeRepoRefInvalid)
		}
	}
}
