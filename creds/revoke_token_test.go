package creds_test

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// tokenWire is a forge in process answering each "METHOD path" from its
// routes, 404 for any other, and recording every request that left.
type tokenWire struct {
	routes map[string]reply
	sent   []grantSent
	mu     sync.Mutex
}

func (w *tokenWire) RoundTrip(r *http.Request) (*http.Response, error) {
	_, _ = io.Copy(io.Discard, r.Body)
	route := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		route += "?" + r.URL.RawQuery
	}
	w.mu.Lock()
	w.sent = append(w.sent, grantSent{header: r.Header.Clone(), path: route})
	rep, ok := w.routes[route]
	w.mu.Unlock()
	if !ok {
		rep = reply{status: http.StatusNotFound, body: `{"message":"not found"}`}
	}
	if rep.err != nil && !rep.written {
		return nil, rep.err
	}
	if trace := httptrace.ContextClientTrace(r.Context()); trace != nil && trace.WroteHeaderField != nil {
		trace.WroteHeaderField("Host", []string{r.Host})
	}
	if rep.stall {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	if rep.err != nil {
		return nil, rep.err
	}
	h := http.Header{"Content-Type": {"application/json"}}
	for i := 0; i+1 < len(rep.header); i += 2 {
		h.Set(rep.header[i], rep.header[i+1])
	}
	return &http.Response{StatusCode: rep.status, Header: h, Body: io.NopCloser(strings.NewReader(rep.body)), Request: r, ContentLength: -1}, nil
}

func (w *tokenWire) paths() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, s := range w.sent {
		out = append(out, s.path)
	}
	return out
}

func (w *tokenWire) auth(route string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, s := range w.sent {
		if s.path == route {
			out = append(out, s.header.Get("Authorization"))
		}
	}
	return out
}

// staticRecord is a static token's record for conn under opts.
func staticRecord(t *testing.T, conn forgeapi.Connection, token string, opts []forgeapi.Option) creds.Record {
	t.Helper()
	d, err := creds.DigestDestination(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	return creds.Record{
		Family: conn.Family, WebBaseURL: conn.WebBaseURL, Kind: forgeapi.CredKindStatic,
		Token: masked.NewSecret(token), Account: "example-user", Destination: d, Binding: 1, Revision: 1,
	}
}

const gitlabSelf = "DELETE /gitlab/api/v4/personal_access_tokens/self"

// refusedCode stands for a forge's 403, which names no code: a refusal of
// KindForbidden from the revoke at the forge's own status.
const refusedCode = "403"

// revokeCode is err's code, or refusedCode for a 403 the revoke answers.
func revokeCode(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == "" && fe.Kind == forgeapi.KindForbidden && fe.Source && fe.Status == http.StatusForbidden {
		return refusedCode
	}
	return codeOf(err)
}

const textRevokeLost = "the revoke's answer was lost; revoking again is safe"

// revokeCtx is the context a revoke over a wire answering rep runs under: one
// that ends soon where rep stalls.
func revokeCtx(t *testing.T, rep reply) context.Context {
	if !rep.stall {
		return t.Context()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

// unreachable fails t where err is not code unreachable from the revoke at
// Status 0, or where it is the retryable lost answer and lost is not set, or
// the reverse.
func unreachable(t *testing.T, err error, lost bool) {
	t.Helper()
	fe := grantErr(t, err, forgeapi.CodeUnreachable, 0)
	if got := fe.Kind == forgeapi.KindTransient && fe.Retryable && fe.Message == textRevokeLost; got != lost {
		t.Errorf("RevokeRecord = kind %v, retryable %t, %q; want the retryable lost answer %t", fe.Kind, fe.Retryable, fe.Message, lost)
	}
}

func TestRevokeRecordEndsAGitLabTokenByItsSelfRoute(t *testing.T) {
	for _, test := range []struct {
		name string
		rep  reply
		code string
		lost bool
	}{
		{name: "revoked", rep: reply{status: http.StatusNoContent}},
		{name: "already_ended", rep: reply{status: http.StatusUnauthorized, body: `{"message":"401 Unauthorized"}`}},
		{name: "refused", rep: reply{status: http.StatusForbidden, body: `{"message":"403 Forbidden"}`}, code: refusedCode},
		{name: "unsent", rep: refusedDial, code: forgeapi.CodeUnreachable},
		{name: "a_lost_answer", rep: reset, code: forgeapi.CodeUnreachable, lost: true},
		{name: "the_call_ended_after_sending", rep: stalled, code: forgeapi.CodeUnreachable, lost: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &tokenWire{routes: map[string]reply{gitlabSelf: test.rep}}
			opts := grantOpts(w)
			err := creds.RevokeRecord(revokeCtx(t, test.rep), gitlabConn(), staticRecord(t, gitlabConn(), "glpat-self", opts), opts...)
			if revokeCode(err) != test.code {
				t.Fatalf("RevokeRecord = %v (code %q), want code %q", err, revokeCode(err), test.code)
			}
			if test.code == forgeapi.CodeUnreachable {
				unreachable(t, err, test.lost)
			}
			if got := w.paths(); !slices.Equal(got, []string{gitlabSelf}) {
				t.Errorf("requests = %q, want the self route once", got)
			}
			if auth := w.auth(gitlabSelf); len(auth) != 1 || auth[0] != "Bearer glpat-self" {
				t.Errorf("Authorization = %q, want the record's token as a bearer", auth)
			}
		})
	}
}

const (
	giteaWeb         = "https://gitea.example"
	giteaPlaceholder = "gitea-placeholder-a1b2c3d4"
	giteaVersion     = "GET /api/v1/version"
	giteaSelf        = "DELETE /api/v1/token"
)

func giteaConn() forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: giteaWeb, Family: forgeapi.FamilyGitea}
}

// giteaRoutes is an instance answering version on its version route and
// ending the token on its self route, then edits.
func giteaRoutes(version string, edits map[string]reply) map[string]reply {
	routes := map[string]reply{
		giteaVersion: {status: http.StatusOK, body: `{"version":"` + version + `"}`},
		giteaSelf:    {status: http.StatusNoContent},
	}
	maps.Copy(routes, edits)
	return routes
}

func TestRevokeRecordEndsAGiteaTokenByItsSelfRoute(t *testing.T) {
	both := []string{giteaVersion, giteaSelf}
	for _, test := range []struct {
		edits   map[string]reply
		name    string
		version string
		code    string
		want    []string
		lost    bool
	}{
		{name: "revoked", version: "1.27.3", want: both},
		{name: "on_the_first_release", version: "1.27.0", want: both},
		{name: "on_a_development_build", version: "1.28.0+dev-954-g1f3981a301", want: both},
		{name: "already_ended", version: "1.27.3", edits: map[string]reply{giteaSelf: {status: http.StatusUnauthorized, body: `{"message":"token is required"}`}}, want: both},
		{name: "already_ended_at_the_version_read", version: "1.27.3", edits: map[string]reply{giteaVersion: {status: http.StatusUnauthorized, body: `{"message":"Only signed in user is allowed to call APIs."}`}}, want: []string{giteaVersion}},
		{name: "refused", version: "1.27.3", edits: map[string]reply{giteaSelf: {status: http.StatusForbidden, body: `{"message":"forbidden"}`}}, code: refusedCode, want: both},
		{name: "before_the_self_route", version: "1.26.1", code: forgeapi.CodeGrantUnsupported, want: []string{giteaVersion}},
		{name: "no_release_in_the_version_body", version: "main", code: forgeapi.CodeGrantUnsupported, want: []string{giteaVersion}},
		{name: "a_lost_answer", version: "1.27.3", edits: map[string]reply{giteaSelf: reset}, code: forgeapi.CodeUnreachable, lost: true, want: both},
		{name: "the_call_ended_after_sending", version: "1.27.3", edits: map[string]reply{giteaSelf: stalled}, code: forgeapi.CodeUnreachable, lost: true, want: both},
		{name: "a_lost_version_read", version: "1.27.3", edits: map[string]reply{giteaVersion: reset}, code: forgeapi.CodeUnreachable, want: []string{giteaVersion}},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &tokenWire{routes: giteaRoutes(test.version, test.edits)}
			opts := grantOpts(w)
			err := creds.RevokeRecord(revokeCtx(t, test.edits[giteaSelf]), giteaConn(), staticRecord(t, giteaConn(), giteaPlaceholder, opts), opts...)
			if revokeCode(err) != test.code {
				t.Fatalf("RevokeRecord = %v (code %q), want code %q", err, revokeCode(err), test.code)
			}
			if test.code == forgeapi.CodeUnreachable {
				unreachable(t, err, test.lost)
			}
			if got := w.paths(); !slices.Equal(got, test.want) {
				t.Errorf("requests = %q, want %q", got, test.want)
			}
			for _, route := range test.want {
				if auth := w.auth(route); len(auth) != 1 || auth[0] != "Bearer "+giteaPlaceholder {
					t.Errorf("%s Authorization = %q, want the record's token as a bearer", route, auth)
				}
			}
		})
	}
}

func TestRevokeRecordRefusesAForgejoToken(t *testing.T) {
	w := &tokenWire{routes: giteaRoutes("11.0.1+gitea-1.22.0", nil)}
	opts := grantOpts(w)
	err := creds.RevokeRecord(t.Context(), giteaConn(), staticRecord(t, giteaConn(), giteaPlaceholder, opts), opts...)
	if codeOf(err) != forgeapi.CodeGrantUnsupported {
		t.Fatalf("RevokeRecord on Forgejo = %v, want grant_unsupported", err)
	}
	if got := w.paths(); !slices.Equal(got, []string{giteaVersion}) {
		t.Errorf("requests = %q, want the version read alone", got)
	}
}

func TestRevokeRecordRefusesAStaticRecordBeforeSending(t *testing.T) {
	type edit func(*creds.Record, *forgeapi.Connection)
	cases := []struct {
		edit edit
		name string
		code string
	}{
		{name: "no_token", edit: func(r *creds.Record, _ *forgeapi.Connection) { r.Token = masked.Secret{} }},
		{name: "another_host", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) {
			c.WebBaseURL = "https://other.example"
		}},
		{name: "another_destination", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) {
			c.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("one")}}
		}},
	}
	for _, family := range []struct {
		conn  func() forgeapi.Connection
		other forgeapi.Family
		name  string
		token string
	}{
		{name: "gitlab", conn: gitlabConn, other: forgeapi.FamilyGitea, token: "glpat-self"},
		{name: "gitea", conn: giteaConn, other: forgeapi.FamilyGitLab, token: giteaPlaceholder},
	} {
		other := family.other
		all := append(slices.Clone(cases), struct {
			edit edit
			name string
			code string
		}{name: "another_family", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) { c.Family = other }})
		for _, test := range all {
			t.Run(family.name+"/"+test.name, func(t *testing.T) {
				w := &tokenWire{routes: map[string]reply{
					gitlabSelf:   {status: http.StatusNoContent},
					giteaVersion: {status: http.StatusOK, body: `{"version":"1.27.3"}`},
					giteaSelf:    {status: http.StatusNoContent},
				}}
				opts := grantOpts(w)
				rec, conn := staticRecord(t, family.conn(), family.token, opts), family.conn()
				test.edit(&rec, &conn)
				err := creds.RevokeRecord(t.Context(), conn, rec, opts...)
				if test.code == "" && err != creds.ErrRecordInvalid || test.code != "" && codeOf(err) != test.code {
					t.Errorf("RevokeRecord = %v, want %q", err, test.code)
				}
				if got := w.paths(); len(got) != 0 {
					t.Errorf("requests = %q, want none", got)
				}
			})
		}
	}
}
