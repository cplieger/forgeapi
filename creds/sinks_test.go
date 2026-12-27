package creds_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
)

// captured is a logger's lines, safe for any goroutine.
type captured struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *captured) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *captured) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *captured) logger() *slog.Logger { return slog.New(slog.NewTextHandler(c, nil)) }

// TestAStoreErrorsTextReachesNoSurface fails an app's store with an error
// whose text names a place, as a database's does: the source's error, its log
// and git's helper name one diagnostic id and never that text, while
// errors.Is still reaches the app's error.
func TestAStoreErrorsTextReachesNoSurface(t *testing.T) {
	const planted = "/place/only-the-app-knows/app.db"
	broken := errors.New("open " + planted + ": permission denied")
	f := newForge(t, true)
	logs := &captured{}
	s := newStore(creds.WithLogger(logs.logger()))
	made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	s.FailLoads(broken)

	_, err := src.Token(t.Context())
	if !errors.Is(err, broken) {
		t.Fatalf("Token = %v, want an error reaching the store's", err)
	}
	rendered := renderings(t, err)
	rendered["the custody's log"] = logs.String()

	gitLogs := &captured{}
	h := gitcred.New(func(context.Context) ([]*creds.StoredSource, error) { return []*creds.StoredSource{src}, nil },
		forgeapi.WithLogger(gitLogs.logger()))
	var out, diag bytes.Buffer
	in := "protocol=https\nhost=" + strings.TrimPrefix(f.srv.URL, "https://") + "\npath=group/repo.git\n\n"
	if err := h.Serve(t.Context(), "get", strings.NewReader(in), &out, &diag); err != nil {
		t.Fatalf("Serve = %v", err)
	}
	if out.String() != "quit=1\n" || diag.Len() == 0 {
		t.Errorf("git was answered %q and a person %q, want quit=1 and a line", out.String(), diag.String())
	}
	rendered["the helper's line"], rendered["the helper's log"] = diag.String(), gitLogs.String()
	for how, got := range rendered {
		if strings.Contains(got, planted) {
			t.Errorf("%s carries the store's text: %s", how, got)
		}
	}
}
