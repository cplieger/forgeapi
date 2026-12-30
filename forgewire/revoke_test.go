package forgewire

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
	"github.com/cplieger/go/core/masked"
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
	app  *app
	// conn is what the consumer's removal answers, and endToken whether it ends a
	// token that a person made.
	conn     forgeapi.Connection
	endToken bool
}

func newRevokeCase(t *testing.T, w *issuerWire, conn forgeapi.Connection) *revokeCase {
	t.Helper()
	opts := []forgeapi.Option{forgeapi.WithWireTransport(w), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	store := testStore(t)
	secret := w.secret
	if secret == nil {
		issued := time.Now().UTC().Truncate(time.Second)
		secret = &creds.Record{
			Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("gloas-access"), RefreshToken: masked.NewSecret("refresh-secret"),
			ClientID: "client-1", Issued: issued, Expiry: issued.Add(2 * time.Hour),
		}
	}
	saved := store.seedSecret(t, "forge", conn, opts, *secret)
	logs := &strings.Builder{}
	cfg := Config{Custody: store.custody, ClientOptions: opts, Logger: slog.New(slog.NewTextHandler(logs, nil))}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	return &revokeCase{c: c, wire: w, logs: logs, rec: saved, app: store}
}

// run is the consumer's removal, answering where the credential was used.
func (rc *revokeCase) run(ctx context.Context, r *Removing) error {
	r.Connection, r.EndToken = rc.conn, rc.endToken
	return rc.app.remove(ctx, r)
}

func (rc *revokeCase) remove(t *testing.T) Removed {
	t.Helper()
	removed, err := rc.c.Remove(t.Context(), person, "forge", VersionOf(rc.rec.Binding), rc.run)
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
	rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gitlabRevokeConn())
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
		removed, err := rc.c.Remove(t.Context(), person, "forge", VersionOf(rc.rec.Binding), rc.run)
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
			rc := newRevokeCase(t, test.wire, gitlabRevokeConn())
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
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gated)
		rc.conn = gated
		if removed := rc.remove(t); !removed.Revoked {
			t.Errorf("Remove = %+v; want revoked at the consumer's connection", removed)
		}
	})
	t.Run("not_answered", func(t *testing.T) {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gated)
		if removed := rc.remove(t); removed.Revoked || len(rc.wire.sent()) != 0 {
			t.Errorf("Remove = %+v after %d request(s); want not revoked and nothing sent to a connection the record was not saved for", removed, len(rc.wire.sent()))
		}
		if !strings.Contains(rc.logs.String(), "code=connection_invalid") {
			t.Errorf("logs = %q, want the refusal's code", rc.logs.String())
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
	removed, err := c.Remove(t.Context(), person, "forge", mustVersion(t, c, "forge"), func(ctx context.Context, r *Removing) error {
		r.EndToken = true
		return store.remove(ctx, r)
	})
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
			rc := newRevokeCase(t, &issuerWire{status: test.status, secret: static(test.token)}, test.conn)
			rc.endToken = true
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

// TestATokenAPersonMadeStays holds a pasted token against one of a sign-in that does
// not rotate, which names its application.
func TestATokenAPersonMadeStays(t *testing.T) {
	for client, want := range map[string]int{"": 0, "client-1": 1} {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusNoContent, secret: &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("glpat-saved"), ClientID: client}}, gitlabRevokeConn())
		if removed := rc.remove(t); removed.Revoked != (want > 0) || len(rc.wire.sent()) != want || rc.logs.Len() != 0 {
			t.Errorf("of the application %q: Remove = %+v after %q, logs %q; want %d revoke(s)", client, removed, rc.wire.sent(), rc.logs.String(), want)
		}
	}
}
