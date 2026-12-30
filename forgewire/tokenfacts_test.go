package forgewire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// gitlabWire is a GitLab instance in process answering "METHOD path" from
// routes, 404 for any other, and recording what it was not asked to answer.
type gitlabWire struct {
	routes map[string]string
	status map[string]int
	missed []string
	mu     sync.Mutex
}

func (w *gitlabWire) RoundTrip(r *http.Request) (*http.Response, error) {
	_, _ = io.Copy(io.Discard, r.Body)
	route := r.Method + " " + r.URL.Path
	w.mu.Lock()
	body, ok := w.routes[route]
	status := w.status[route]
	if !ok {
		w.missed = append(w.missed, route)
	}
	w.mu.Unlock()
	if !ok {
		status, body = http.StatusNotFound, `{"message":"404 Not Found"}`
	}
	if status == 0 {
		status = http.StatusOK
	}
	h := http.Header{"Content-Type": {"application/json"}, "X-Gitlab-Meta": {`{"cid":"x"}`}}
	if strings.HasPrefix(body, "[") {
		// GitLab's offset pagination names the next page on every list page,
		// blank on the last (lib/gitlab/pagination/offset_header_builder.rb).
		h.Set("X-Next-Page", "")
	}
	return &http.Response{
		StatusCode: status, Header: h,
		Body: io.NopCloser(strings.NewReader(body)), Request: r, ContentLength: -1,
	}, nil
}

// The two addresses the token route states, which no log line, error or
// diagnostic may carry.
const (
	addrV4 = "192.0.2.10"
	addrV6 = "2001:db8::1"
)

func newGitLabWire() *gitlabWire {
	return &gitlabWire{routes: map[string]string{
		"GET /api/v4/metadata": `{"version":"19.6.0","revision":"abc","enterprise":false}`,
		"GET /api/v4/user":     `{"id":42,"username":"person","name":"Person","web_url":"https://gitlab.example/person"}`,
		"GET /api/v4/personal_access_tokens/self": `{"scopes":["api"],"created_at":"2026-01-02T03:04:05Z","last_used_at":"2026-06-07T08:09:10Z",` +
			`"expires_at":"2027-01-31","last_used_ips":["` + addrV4 + `","` + addrV6 + `"]}`,
		"GET /api/v4/groups": `[]`,
		"POST /api/graphql":  `{"data":{"currentUser":{"webUrl":"https://gitlab.example/person","namespace":{"id":"gid://gitlab/Namespaces::UserNamespace/42","fullPath":"person"}}}}`,
	}, status: map[string]int{}}
}

// recorder captures every line and attempt the check writes: forgewire's own
// logger, the base's logger, both at Debug in text and JSON, and the attempt
// hook's attempts and answers.
type recorder struct {
	buf bytes.Buffer
	mu  sync.Mutex
}

func (r *recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}

func (r *recorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func (r *recorder) logger() *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelDebug}
	return slog.New(teeHandler{slog.NewTextHandler(r, opts), slog.NewJSONHandler(r, opts)})
}

// teeHandler writes each record to both handlers.
type teeHandler struct{ a, b slog.Handler }

func (h teeHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.a.Enabled(ctx, l) }
func (h teeHandler) Handle(ctx context.Context, r slog.Record) error {
	return errors.Join(h.a.Handle(ctx, r.Clone()), h.b.Handle(ctx, r.Clone()))
}

func (h teeHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return teeHandler{h.a.WithAttrs(as), h.b.WithAttrs(as)}
}

func (h teeHandler) WithGroup(g string) slog.Handler {
	return teeHandler{h.a.WithGroup(g), h.b.WithGroup(g)}
}

func gitlabCheckConnector(t *testing.T, w *gitlabWire, rec *recorder) *Connector {
	t.Helper()
	hook := forgeapi.AttemptHook{
		Before: func(_ context.Context, a forgeapi.Attempt) error {
			_, _ = fmt.Fprintf(rec, "before %+v\n", a)
			return nil
		},
		After: func(_ context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
			_, _ = fmt.Fprintf(rec, "after %+v %+v\n", a, ans)
		},
	}
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(w), forgeapi.WithRetries(0), forgeapi.WithLogger(rec.logger()), forgeapi.WithAttemptHook(hook),
	}
	c, err := New(Config{Custody: testStore(t).custody, ClientOptions: opts, Logger: rec.logger()})
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	return c
}

func gitlabDraft() *Draft {
	return &Draft{
		Key:        "forge",
		Connection: forgeapi.Connection{WebBaseURL: "https://gitlab.example", Family: forgeapi.FamilyGitLab},
		Credential: Credential{Token: masked.NewSecret("glpat-checked")},
	}
}

func TestCheckAnswersTheGitLabTokensDatesAndAddresses(t *testing.T) {
	w, rec := newGitLabWire(), &recorder{}
	c := gitlabCheckConnector(t, w, rec)
	ck, err := c.Check(t.Context(), person, gitlabDraft())
	if err != nil {
		t.Fatalf("Check = %v (routes not answered: %q)", err, w.missed)
	}
	body, err := json.Marshal(ck.Result())
	if err != nil {
		t.Fatalf("Marshal = %v", err)
	}
	var wire struct {
		Token map[string]json.RawMessage `json:"token"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("Unmarshal = %v", err)
	}
	want := map[string]string{
		"created_at":    `"2026-01-02T03:04:05Z"`,
		"last_used_at":  `"2026-06-07T08:09:10Z"`,
		"expires_at":    `"2027-01-31"`,
		"last_used_ips": `["` + addrV4 + `","` + addrV6 + `"]`,
	}
	if len(wire.Token) != len(want) {
		t.Errorf("token = %s, want the four members", body)
	}
	for k, v := range want {
		if got := string(wire.Token[k]); got != v {
			t.Errorf("token.%s = %s, want %s", k, got, v)
		}
	}
	t.Run("never_used_and_never_expiring", func(t *testing.T) {
		w := newGitLabWire()
		w.routes["GET /api/v4/personal_access_tokens/self"] = `{"scopes":["api"],"created_at":"2026-01-02T03:04:05Z","last_used_at":null,"expires_at":null,"last_used_ips":[]}`
		ck := mustCheck(t, gitlabCheckConnector(t, w, &recorder{}), person, gitlabDraft())
		body, _ := json.Marshal(ck.Result().Token)
		if string(body) != `{"created_at":"2026-01-02T03:04:05Z","last_used_at":null,"expires_at":null,"last_used_ips":[]}` {
			t.Errorf("token = %s, want nulls and no addresses", body)
		}
	})
	t.Run("absent_for_another_family", func(t *testing.T) {
		f := newForge(t, 0)
		c := forgeConnector(t, testStore(t), nil)
		ck := mustCheck(t, c, person, patDraft(f, "ghp_one"))
		body, _ := json.Marshal(ck.Result())
		if ck.Caps.TokenFacts != nil || ck.Result().Token != nil || strings.Contains(string(body), `"token"`) {
			t.Errorf("GitHub check = %s, want no token member", body)
		}
	})
	t.Run("a_check_cannot_change_the_answer", func(t *testing.T) {
		w := newGitLabWire()
		c := gitlabCheckConnector(t, w, &recorder{})
		c.cfg.Checks = []Check{{Name: "edit", Run: func(_ context.Context, _ *forgeapi.Client, caps Caps) (any, error) {
			caps.TokenFacts.Created = caps.TokenFacts.Created.AddDate(1, 0, 0)
			return nil, nil
		}}}
		ck := mustCheck(t, c, person, gitlabDraft())
		if got := ck.Result().Token.Created.Year(); got != 2026 {
			t.Errorf("token created in %d after a check edited its copy, want 2026", got)
		}
	})
}

// TestCheckWritesNoAddressAnywhereButTheAnswer runs checks over a GitLab
// token whose route states two addresses, on success and on a failure after
// the route was read, and holds every log line, attempt, error text and
// rendering of the answer to carry neither.
func TestCheckWritesNoAddressAnywhereButTheAnswer(t *testing.T) {
	noAddress := func(t *testing.T, where, text string) {
		t.Helper()
		for _, a := range []string{addrV4, addrV6, "2001:db8:", "192.0.2."} {
			if strings.Contains(text, a) {
				t.Errorf("%s carries %s: %q", where, a, text)
			}
		}
	}
	t.Run("a_check_that_answers", func(t *testing.T) {
		w, rec := newGitLabWire(), &recorder{}
		c := gitlabCheckConnector(t, w, rec)
		ck := mustCheck(t, c, person, gitlabDraft())
		res := ck.Result()
		rec.logger().Info("answered", "result", res, "token", res.Token, "addresses", res.Token.LastUsedIPs, "checked", ck, "caps", ck.Caps)
		if rec.String() == "" {
			t.Fatal("Setup: nothing was recorded")
		}
		noAddress(t, "the log lines and attempts", rec.String())
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			noAddress(t, verb, fmt.Sprintf(verb, res)+fmt.Sprintf(verb, &res)+fmt.Sprintf(verb, ck)+fmt.Sprintf(verb, res.Token)+fmt.Sprintf(verb, res.Token.LastUsedIPs))
		}
		caps, _ := json.Marshal(ck.Caps)
		noAddress(t, "the Go answer's JSON", string(caps))
	})
	t.Run("a_check_that_fails_after_the_token_read", func(t *testing.T) {
		w, rec := newGitLabWire(), &recorder{}
		w.status["GET /api/v4/groups"] = http.StatusInternalServerError
		w.routes["GET /api/v4/groups"] = `{"message":"` + addrV4 + `"}`
		c := gitlabCheckConnector(t, w, rec)
		_, err := c.Check(t.Context(), person, gitlabDraft())
		if err == nil {
			t.Fatal("Check = nil, want the owner read's failure")
		}
		noAddress(t, "the error", fmt.Sprintf("%v %+v", err, err))
		noAddress(t, "the log lines and attempts", rec.String())
	})
	t.Run("a_consumer_check_that_fails", func(t *testing.T) {
		w, rec := newGitLabWire(), &recorder{}
		c := gitlabCheckConnector(t, w, rec)
		c.cfg.Checks = []Check{{Name: "fails", Run: func(_ context.Context, _ *forgeapi.Client, caps Caps) (any, error) {
			return nil, fmt.Errorf("refused for %v", caps.TokenFacts)
		}}}
		_, err := c.Check(t.Context(), person, gitlabDraft())
		if err == nil {
			t.Fatal("Check = nil, want the consumer check's error")
		}
		noAddress(t, "the error", err.Error())
		noAddress(t, "the log lines and attempts", rec.String())
	})
}
