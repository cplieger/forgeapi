package forgeapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

const staticSourceToken = "static-token-placeholder"

// bearerFake answers routes, 404 elsewhere, recording each request's path and
// Authorization header.
type bearerFake struct {
	srv    *httptest.Server
	routes map[string]string
	header http.Header
	seen   []string
	mu     sync.Mutex
}

func newBearerFake(t *testing.T, header http.Header, routes map[string]string) *bearerFake {
	t.Helper()
	f := &bearerFake{routes: routes, header: header}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		f.mu.Unlock()
		maps.Copy(w.Header(), f.header)
		w.Header().Set("Content-Type", "application/json")
		body, ok := f.routes[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"404 Not Found"}`
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// gitlabWitness is the header GitLab sends on every answer.
var gitlabWitness = http.Header{"X-Gitlab-Meta": {`{"version":"1"}`}}

func (f *bearerFake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func mustStatic(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) *forgeapi.StaticSource {
	t.Helper()
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(staticSourceToken), opts...)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	return src
}

// withStatic is conn with a static source built for it under opts as its
// credential, the source a client here is built with where the case reads no
// source of its own, because injection is mandatory.
func withStatic(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) forgeapi.Connection {
	t.Helper()
	conn.Credential = mustStatic(t, conn, opts...)
	return conn
}

// unboundCredential is a static token bound to no destination, for a case
// whose connection [forgeapi.NewStaticSource] refuses, so that the refusal
// the case reads is Open's own.
type unboundCredential struct{}

func (unboundCredential) Token(context.Context) (string, error) { return staticSourceToken, nil }
func (unboundCredential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (unboundCredential) State() forgeapi.CredState             { return forgeapi.CredValid }

func TestAStaticSourceSendsItsTokenAsABearerOnEveryForge(t *testing.T) {
	for _, tc := range []struct {
		header http.Header
		routes map[string]string
		name   string
		family forgeapi.Family
	}{
		{name: "github", family: forgeapi.FamilyGitHub, header: http.Header{"X-Github-Request-Id": {"EXAMPLE:REQUEST:ID"}}, routes: map[string]string{
			"GET /api/v3/versions": `["2026-03-10"]`, "GET /api/v3/user": `{"id":7,"login":"someone"}`,
		}},
		{name: "gitlab", family: forgeapi.FamilyGitLab, header: gitlabWitness, routes: map[string]string{
			"GET /api/v4/user": `{"id":7,"username":"someone"}`,
		}},
		{name: "gitea", family: forgeapi.FamilyGitea, routes: map[string]string{
			"GET /api/v1/version": `{"version":"1.22.0"}`, "GET /swagger.v1.json": giteaDocument, "GET /api/v1/user": `{"id":7,"login":"someone"}`,
		}},
		{name: "forgejo", family: forgeapi.FamilyGitea, header: http.Header{"X-Forgejo-Version": {"11.0.0"}}, routes: map[string]string{
			"GET /api/v1/version": `{"version":"11.0.0+gitea-1.22.0"}`, "GET /api/v1/user": `{"id":7,"login":"someone"}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBearerFake(t, tc.header, tc.routes)
			opts := fakeOpts(f.srv)
			conn := pin(forgeapi.Connection{WebBaseURL: f.srv.URL}, tc.family)
			src := mustStatic(t, conn, opts...)
			if src.Kind() != forgeapi.CredKindStatic || src.State() != forgeapi.CredValid {
				t.Errorf("Kind, State = %v, %v, want static and valid", src.Kind(), src.State())
			}
			conn.Credential = src
			client, err := forgeapi.Open(t.Context(), conn, opts...)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			defer client.Close()
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v, want the account", err)
			}
			got := f.requests()
			if len(got) == 0 {
				t.Fatal("Whoami sent nothing")
			}
			for _, r := range got {
				if strings.HasPrefix(r, "GET /swagger.v1.json ") {
					if r != "GET /swagger.v1.json " {
						t.Errorf("request %q, want the API document probe with no Authorization", r)
					}
					continue
				}
				if !strings.HasSuffix(r, " Bearer "+staticSourceToken) {
					t.Errorf("request %q, want Authorization: Bearer and the token", r)
				}
			}
		})
	}
}

func TestAStaticSourcesTokenGoesOnlyToTheAPIBase(t *testing.T) {
	web := newBearerFake(t, nil, nil)
	api := newBearerFake(t, gitlabWitness, map[string]string{"GET /api/v4/user": `{"id":7,"username":"someone"}`})
	opts := fakeOpts(api.srv)
	conn := pin(forgeapi.Connection{WebBaseURL: web.srv.URL, APIBaseURL: api.srv.URL + "/api/v4"}, forgeapi.FamilyGitLab)
	conn.Credential = mustStatic(t, conn, opts...)
	client, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("Open = %v, want a client", err)
	}
	defer client.Close()
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("Whoami = %v, want the account", err)
	}
	if got, want := api.requests(), []string{"GET /api/v4/user Bearer " + staticSourceToken}; !slices.Equal(got, want) {
		t.Errorf("the API host saw %q, want %q", got, want)
	}
	if got := web.requests(); len(got) != 0 {
		t.Errorf("the web host saw %q, want nothing", got)
	}
}

func TestNewStaticSourceRefusesBeforeAnyRequest(t *testing.T) {
	srv, sent := countingForge(t)
	opts := fakeOptions(srv)
	web := forgeapi.Connection{WebBaseURL: srv.URL}
	token := masked.NewSecret(staticSourceToken)
	for name, tc := range map[string]struct {
		token masked.Secret
		conn  forgeapi.Connection
	}{
		"a_zero_token":         {conn: web},
		"a_credential":         {token: token, conn: forgeapi.Connection{WebBaseURL: srv.URL, Credential: scriptedSource{token: "other"}}},
		"anonymous":            {token: token, conn: forgeapi.Connection{WebBaseURL: srv.URL, Anonymous: true}},
		"a_gitlab_root_off_v4": {token: token, conn: pin(forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + "/gitlab"}, forgeapi.FamilyGitLab)},
		"no_web_base":          {token: token},
	} {
		t.Run(name, func(t *testing.T) {
			src, err := forgeapi.NewStaticSource(tc.conn, tc.token, opts...)
			if src != nil || !isCode(err, forgeapi.CodeConnectionInvalid) {
				t.Errorf("NewStaticSource = (%v, %v), want %q", src, err, forgeapi.CodeConnectionInvalid)
			}
		})
	}
	t.Run("another_destination", func(t *testing.T) {
		conn := pin(forgeapi.Connection{WebBaseURL: srv.URL + "/other"}, forgeapi.FamilyGitLab)
		src := mustStatic(t, pin(web, forgeapi.FamilyGitLab), opts...)
		conn.Credential = src
		client, err := forgeapi.Open(t.Context(), conn, opts...)
		if client != nil {
			client.Close()
		}
		if !isCode(err, forgeapi.CodeConnectionInvalid) {
			t.Errorf("Open = %v, want %q", err, forgeapi.CodeConnectionInvalid)
		}
	})
	if n := sent.Load(); n != 0 {
		t.Errorf("the refusals sent %d requests, want none", n)
	}
}

func TestAStaticSourceIsAnsweredA401AfterOneSend(t *testing.T) {
	srv, sent := answering(t, http.StatusUnauthorized)
	conn := pin(forgeapi.Connection{WebBaseURL: srv.URL}, forgeapi.FamilyGitLab)
	src := mustStatic(t, conn, fakeOpts(srv)...)
	if _, ok := any(src).(forgeapi.Discarder); ok {
		t.Error("the static source is a Discarder, want none: its token is the same on a resend")
	}
	conn.Credential = src
	client, err := forgeapi.Open(t.Context(), conn, fakeOpts(srv)...)
	if err != nil {
		t.Fatalf("Open = %v, want a client", err)
	}
	defer client.Close()
	_, err = client.Whoami(t.Context())
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Kind != forgeapi.KindUnauthorized {
		t.Errorf("Whoami = %v, want the 401's %v", err, forgeapi.KindUnauthorized)
	}
	if n := sent.Load(); n != 1 {
		t.Errorf("Whoami sent %d requests, want 1", n)
	}
}

func TestAStaticSourcePrintsAndEncodesNoToken(t *testing.T) {
	conn := forgeapi.Connection{WebBaseURL: "https://forge.example.com"}
	src := mustStatic(t, conn)
	conn.Credential = src
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("opened", "source", src, "deref", *src, "connection", conn)
	srcJSON, err := json.Marshal(src)
	if err != nil {
		t.Fatalf("json.Marshal(source): %v", err)
	}
	connJSON, err := json.Marshal(conn)
	if err != nil {
		t.Fatalf("json.Marshal(connection): %v", err)
	}
	const want = "static for https://forge.example.com"
	for name, rendered := range map[string]string{
		"%v": fmt.Sprintf("%v", src), "%+v": fmt.Sprintf("%+v", src), "%#v": fmt.Sprintf("%#v", src),
		"%s": fmt.Sprintf("%s", src), "%#v_value": fmt.Sprintf("%#v", *src), "json": string(srcJSON),
		"connection_%+v": fmt.Sprintf("%+v", conn), "connection_json": string(connJSON), "log": log.String(),
	} {
		if strings.Contains(rendered, staticSourceToken) {
			t.Errorf("%s carries the token: %s", name, rendered)
		}
		if name != "connection_json" && !strings.Contains(rendered, want) {
			t.Errorf("%s = %s, want it to show %q", name, rendered, want)
		}
	}
}
