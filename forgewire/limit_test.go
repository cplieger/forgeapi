package forgewire

import (
	"context"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// TestASlowForgeIsAnsweredForInTime asks a forge that takes the request and
// never answers. The bound of one request, 20 seconds, ends in another error.
func TestASlowForgeIsAnsweredForInTime(t *testing.T) {
	left := make(chan struct{})
	behind, err := url.Parse(newForge(t, 0).web)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	works := httputil.NewSingleHostReverseProxy(behind)
	var silent atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !silent.Load() {
			works.ServeHTTP(w, r)
			return
		}
		select {
		case <-r.Context().Done():
		case <-left:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(left) })
	conn := forgeapi.Connection{
		WebBaseURL: srv.URL, Family: forgeapi.FamilyGitHub,
		CABytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}),
	}
	var logs strings.Builder
	c := forgeConnector(t, testStore(t), func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	draft := &Draft{Key: "forge", Connection: conn, Credential: Credential{Token: masked.NewSecret("ghp_one")}}
	ticket := mustCheck(t, c, person, draft).Ticket
	silent.Store(true)
	c.within = 50 * time.Millisecond
	for name, call := range map[string]func() error{
		"detect": func() error {
			unnamed := conn
			unnamed.Family = 0
			_, err := c.Detect(t.Context(), unnamed, Reach{})
			return err
		},
		"check": func() error {
			_, err := c.Check(t.Context(), person, draft)
			return err
		},
		"save": func() error {
			_, err := c.Save(t.Context(), person, draft, ticket, func(context.Context, *Saving) error {
				t.Error("the save wrote; want nothing written without an answer of the forge")
				return nil
			})
			return err
		},
		"device": func() error {
			_, err := c.StartDevice(t.Context(), person, &Draft{Key: "forge", Connection: conn}, deviceRequest)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the call = %v; want it to end at the limit of the whole", err)
			}
		})
	}
	if !strings.Contains(logs.String(), "ok=false code=forge_unreachable") {
		t.Errorf("the log of the test = %q; want the code of a forge that gives no answer", logs.String())
	}
	silent.Store(false)
	c.within = time.Minute
	if _, err := c.Save(t.Context(), person, draft, ticket, func(ctx context.Context, _ *Saving) error {
		if _, limited := ctx.Deadline(); limited {
			t.Error("the write has a deadline; want it to end by itself")
		}
		return nil
	}); err != nil {
		t.Errorf("the same save, once the forge answers = %v", err)
	}
}
