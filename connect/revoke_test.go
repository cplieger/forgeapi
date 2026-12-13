package connect

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// issuerWire is a GitLab issuer in process answering every request with
// status, or failing it after it was written where lost is set, and
// recording each request's path and form.
type issuerWire struct {
	// secret is the credential the case saves, nil for a GitLab device
	// sign-in's.
	secret *creds.Record
	forms  []url.Values
	paths  []string
	status int
	lost   bool
	mu     sync.Mutex
}

func (w *issuerWire) RoundTrip(r *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	w.mu.Lock()
	w.paths, w.forms = append(w.paths, r.Method+" "+r.URL.Path), append(w.forms, form)
	w.mu.Unlock()
	if w.lost {
		return nil, errors.New("connection reset after the request was written")
	}
	return &http.Response{
		StatusCode: w.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{}`)), Request: r, ContentLength: -1,
	}, nil
}

func (w *issuerWire) sent() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.paths...)
}

const gitlabRevokeWeb = "https://gitlab.example"

// revokeCase is a Connector over a store holding a GitLab device sign-in's
// record under "forge", saved for conn, whose lines go to logs.
type revokeCase struct {
	c    *Connector
	wire *issuerWire
	logs *strings.Builder
	rec  creds.Record
}

func newRevokeCase(t *testing.T, w *issuerWire, conn forgeapi.Connection, mod func(*Config)) *revokeCase {
	t.Helper()
	opts := []forgeapi.Option{forgeapi.WithWireTransport(w), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	store := testStore(t)
	tg := mustTarget(t, conn, [32]byte{}, opts...)
	secret := w.secret
	if secret == nil {
		issued := time.Now().UTC().Truncate(time.Second)
		secret = &creds.Record{
			Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("gloas-access"), RefreshToken: masked.NewSecret("refresh-secret"),
			ClientID: "client-1", Issued: issued, Expiry: issued.Add(2 * time.Hour),
		}
	}
	rec := tg.record(secret, "person", settingsOf(t, `{}`))
	saved, ok, err := store.Create("forge", 0, rec)
	if err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	logs := &strings.Builder{}
	cfg := Config{Store: store, ClientOptions: opts, Logger: slog.New(slog.NewTextHandler(logs, nil))}
	if mod != nil {
		mod(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	return &revokeCase{c: c, wire: w, logs: logs, rec: saved}
}

func (rc *revokeCase) remove(t *testing.T) Removed {
	t.Helper()
	removed, err := rc.c.Remove(t.Context(), person, "forge", rc.c.VersionOf(rc.rec))
	if err != nil {
		t.Fatalf("Remove = %v", err)
	}
	if _, ok, err := rc.c.Version(t.Context(), "forge"); ok || err != nil {
		t.Errorf("Version after Remove = %v, %v; want an absence", ok, err)
	}
	return removed
}

// noSecretLogged fails t where logs name the record's secrets or its host.
func (rc *revokeCase) noSecretLogged(t *testing.T) {
	t.Helper()
	for _, s := range []string{"gloas-access", "refresh-secret", "glpat-saved", "gitea-saved", "gitlab.example", "gitea.example", "client-1"} {
		if strings.Contains(rc.logs.String(), s) {
			t.Errorf("logs = %q, want no %q", rc.logs.String(), s)
		}
	}
}

func gitlabRevokeConn() forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: gitlabRevokeWeb, Family: forgeapi.FamilyGitLab}
}

func TestRemoveRevokesTheRemovedTokenAtTheForge(t *testing.T) {
	rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gitlabRevokeConn(), nil)
	if removed := rc.remove(t); !removed.Revoked {
		t.Errorf("Remove = %+v, want the token revoked", removed)
	}
	if got := rc.wire.sent(); len(got) != 1 || got[0] != "POST /oauth/revoke" || rc.wire.forms[0].Get("token") != "refresh-secret" {
		t.Errorf("requests = %q, want one revoke of the removed record's grant", got)
	}
	if rc.logs.Len() != 0 {
		t.Errorf("logs = %q, want none", rc.logs.String())
	}
	t.Run("a_retry_after_it_landed_sends_nothing", func(t *testing.T) {
		removed, err := rc.c.Remove(t.Context(), person, "forge", rc.c.VersionOf(rc.rec))
		if err != nil || removed.Revoked || len(rc.wire.sent()) != 1 {
			t.Errorf("Remove again = %+v, %v after %d request(s); want nil, not revoked, nothing more sent", removed, err, len(rc.wire.sent()))
		}
	})
}

func TestARevokeThatFailsStillRemoves(t *testing.T) {
	for _, test := range []struct {
		name string
		wire *issuerWire
	}{
		{"a_refusal", &issuerWire{status: http.StatusForbidden}},
		{"a_lost_answer", &issuerWire{lost: true}},
		{"a_server_failure", &issuerWire{status: http.StatusBadGateway}},
	} {
		t.Run(test.name, func(t *testing.T) {
			rc := newRevokeCase(t, test.wire, gitlabRevokeConn(), nil)
			if removed := rc.remove(t); removed.Revoked {
				t.Errorf("Remove = %+v, want not revoked", removed)
			}
			if n := len(rc.wire.sent()); n != 1 {
				t.Errorf("%d request(s), want one revoke and no retry", n)
			}
			line := rc.logs.String()
			if strings.Count(line, "\n") != 1 || !strings.Contains(line, "level=WARN") || !strings.Contains(line, "family=gitlab") ||
				!strings.Contains(line, "op=Remove") || !strings.Contains(line, "diag_id=") {
				t.Errorf("logs = %q, want one Warn line naming the operation, family and a DiagID", line)
			}
			rc.noSecretLogged(t)
		})
	}
}

func TestRemoveRevokesAtTheConnectionTheConsumerAnswers(t *testing.T) {
	gated := gitlabRevokeConn()
	gated.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gate-secret")}}
	t.Run("answered", func(t *testing.T) {
		var asked *creds.Record
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gated, func(cfg *Config) {
			cfg.Connection = func(_ context.Context, rec *creds.Record) (forgeapi.Connection, error) {
				asked = rec
				return gated, nil
			}
		})
		if removed := rc.remove(t); !removed.Revoked || asked == nil || asked.Binding != rc.rec.Binding {
			t.Errorf("Remove = %+v, hook asked for %v; want revoked at the hook's connection for the removed record", removed, asked)
		}
	})
	t.Run("not_answered", func(t *testing.T) {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gated, nil)
		if removed := rc.remove(t); removed.Revoked || len(rc.wire.sent()) != 0 {
			t.Errorf("Remove = %+v after %d request(s); want not revoked and nothing sent to a connection the record was not saved for", removed, len(rc.wire.sent()))
		}
		if !strings.Contains(rc.logs.String(), "code=connection_invalid") {
			t.Errorf("logs = %q, want the refusal's code", rc.logs.String())
		}
		rc.noSecretLogged(t)
	})
	t.Run("refused", func(t *testing.T) {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gated, func(cfg *Config) {
			cfg.Connection = func(context.Context, *creds.Record) (forgeapi.Connection, error) {
				return forgeapi.Connection{}, errors.New("settings name gitlab.example and gate-secret")
			}
		})
		if removed := rc.remove(t); removed.Revoked || len(rc.wire.sent()) != 0 {
			t.Errorf("Remove = %+v after %d request(s); want not revoked and nothing sent", removed, len(rc.wire.sent()))
		}
		if !strings.Contains(rc.logs.String(), "level=WARN") || strings.Contains(rc.logs.String(), "gate-secret") {
			t.Errorf("logs = %q, want one Warn line without the hook's text", rc.logs.String())
		}
		rc.noSecretLogged(t)
	})
}

func TestRemoveDoesNotRevokeAKindThatCannotEndItself(t *testing.T) {
	f := newForge(t, 0)
	logs := &strings.Builder{}
	store := testStore(t)
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	removed, err := c.Remove(t.Context(), person, "forge", mustVersion(t, c, "forge"))
	if err != nil || removed.Revoked || len(f.Requests()) != 0 || logs.Len() != 0 {
		t.Errorf("Remove of a GitHub token = %+v, %v after %d request(s), logs %q; want removed, not revoked, nothing sent or logged",
			removed, err, len(f.Requests()), logs.String())
	}
}

func TestRemoveRevokesAStaticToken(t *testing.T) {
	static := func(token string) *creds.Record {
		return &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret(token)}
	}
	gitea := forgeapi.Connection{WebBaseURL: "https://gitea.example", Family: forgeapi.FamilyGitea}
	for _, test := range []struct {
		conn    forgeapi.Connection
		name    string
		sent    string
		token   string
		status  int
		revoked bool
		logged  bool
	}{
		{name: "gitlab", conn: gitlabRevokeConn(), token: "glpat-saved", status: http.StatusNoContent, sent: "DELETE /api/v4/personal_access_tokens/self", revoked: true},
		{name: "gitlab_already_ended", conn: gitlabRevokeConn(), token: "glpat-saved", status: http.StatusUnauthorized, sent: "DELETE /api/v4/personal_access_tokens/self", revoked: true},
		{name: "gitlab_refused", conn: gitlabRevokeConn(), token: "glpat-saved", status: http.StatusForbidden, sent: "DELETE /api/v4/personal_access_tokens/self", logged: true},
		{name: "gitea", conn: gitea, token: "gitea-saved", status: http.StatusNoContent, sent: "DELETE /api/v1/token", revoked: true},
		{name: "forgejo_or_an_older_gitea", conn: gitea, token: "gitea-saved", status: http.StatusNotFound, sent: "DELETE /api/v1/token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			rc := newRevokeCase(t, &issuerWire{status: test.status, secret: static(test.token)}, test.conn, nil)
			if removed := rc.remove(t); removed.Revoked != test.revoked {
				t.Errorf("Remove = %+v, want revoked %v", removed, test.revoked)
			}
			if got := rc.wire.sent(); len(got) != 1 || got[0] != test.sent {
				t.Errorf("requests = %q, want %q once", got, test.sent)
			}
			if logged := rc.logs.Len() != 0; logged != test.logged {
				t.Errorf("logs = %q, want a Warn line: %v", rc.logs.String(), test.logged)
			}
			rc.noSecretLogged(t)
		})
	}
}
