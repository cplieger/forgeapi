package forgeapi_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func TestAttemptPersonReportsThePersonActionMark(t *testing.T) {
	srv := httptest.NewServer(answeringVersion(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"id":42,"login":"observed"}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	var mu sync.Mutex
	var person []bool
	client, err := forgeapi.Open(context.Background(), withStatic(t, pin(forgeapi.Connection{WebBaseURL: srv.URL}, forgeapi.FamilyGitea), forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true)),
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		afterOpen(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
			mu.Lock()
			defer mu.Unlock()
			person = append(person, a.Person)
			return nil
		}}),
	)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open(%q): %v", srv.URL, err)
	}
	if _, err := client.Whoami(forgeapi.PersonAction(t.Context(), 1)); err != nil {
		t.Fatalf("Whoami under PersonAction = %v, want the answer", err)
	}
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("Whoami with no mark = %v, want the answer", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(person) != 2 || !person[0] || person[1] {
		t.Errorf("Before saw Person %v, want [true false]: the marked call's attempt, then the unmarked one's", person)
	}
}
