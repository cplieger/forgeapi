package creds_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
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
		return failedDial(r, rep.err)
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
		Token: masked.NewSecret(token), Account: "example-user", Destination: d, Binding: 1,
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
// Status 0, where it is the retryable lost answer and lost is not set, or the
// reverse, or where errors.Is finds the context's deadline and rep did not
// stall, or the reverse.
func unreachable(t *testing.T, err error, rep reply, lost bool) {
	t.Helper()
	fe := grantErr(t, err, forgeapi.CodeUnreachable, 0)
	if got := fe.Kind == forgeapi.KindTransient && fe.Retryable && fe.Message == textRevokeLost; got != lost {
		t.Errorf("RevokeRecord = kind %v, retryable %t, %q; want the retryable lost answer %t", fe.Kind, fe.Retryable, fe.Message, lost)
	}
	if got := errors.Is(err, context.DeadlineExceeded); got != rep.stall {
		t.Errorf("errors.Is(RevokeRecord, DeadlineExceeded) = %t, want %t", got, rep.stall)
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
			synctest.Test(t, func(t *testing.T) {
				w := &tokenWire{routes: map[string]reply{gitlabSelf: test.rep}}
				opts := grantOpts(w)
				err := creds.RevokeRecord(revokeCtx(t, test.rep), gitlabConn(), staticRecord(t, gitlabConn(), "glpat-self", opts), opts...)
				if revokeCode(err) != test.code {
					t.Fatalf("RevokeRecord = %v (code %q), want code %q", err, revokeCode(err), test.code)
				}
				if test.code == forgeapi.CodeUnreachable {
					unreachable(t, err, test.rep, test.lost)
				}
				if got := w.paths(); !slices.Equal(got, []string{gitlabSelf}) {
					t.Errorf("requests = %q, want the self route once", got)
				}
				if auth := w.auth(gitlabSelf); len(auth) != 1 || auth[0] != "Bearer glpat-self" {
					t.Errorf("Authorization = %q, want the record's token as a bearer", auth)
				}
			})
		})
	}
}

const (
	giteaWeb         = "https://gitea.example"
	giteaPlaceholder = "gitea-placeholder-a1b2c3d4"
	giteaSelf        = "DELETE /api/v1/token"
)

func giteaConn() forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: giteaWeb, Family: forgeapi.FamilyGitea}
}

func TestRevokeRecordEndsAGiteaTokenByItsSelfRoute(t *testing.T) {
	// Forgejo (v17.0.3) and Gitea before 1.27.0 route no DELETE /token, so
	// they answer it as any unrouted API path.
	unrouted := reply{status: http.StatusNotFound, body: `{"errors":null,"message":"not found","url":"https://gitea.example/api/swagger"}`}
	for _, test := range []struct {
		name   string
		rep    reply
		code   string
		status int
		lost   bool
	}{
		{name: "revoked", rep: reply{status: http.StatusNoContent}},
		{name: "already_ended", rep: reply{status: http.StatusUnauthorized, body: `{"message":"invalid username, password or token","url":"https://gitea.example/api/swagger"}`}},
		{name: "on_forgejo_or_gitea_before_1.27.0", rep: unrouted, code: forgeapi.CodeGrantUnsupported, status: http.StatusNotFound},
		{name: "a_method_not_allowed", rep: reply{status: http.StatusMethodNotAllowed, body: `{"message":"method not allowed"}`}, code: forgeapi.CodeGrantUnsupported, status: http.StatusMethodNotAllowed},
		{name: "refused", rep: reply{status: http.StatusForbidden, body: `{"message":"forbidden"}`}, code: refusedCode, status: http.StatusForbidden},
		{name: "a_server_failure", rep: reply{status: http.StatusInternalServerError, body: `{"message":"internal error"}`}, code: "", status: http.StatusInternalServerError},
		{name: "unsent", rep: refusedDial, code: forgeapi.CodeUnreachable},
		{name: "a_lost_answer", rep: reset, code: forgeapi.CodeUnreachable, lost: true},
		{name: "the_call_ended_after_sending", rep: stalled, code: forgeapi.CodeUnreachable, lost: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &tokenWire{routes: map[string]reply{giteaSelf: test.rep}}
				if test.rep.status == http.StatusNotFound {
					w.routes = nil
				}
				opts := grantOpts(w)
				err := creds.RevokeRecord(revokeCtx(t, test.rep), giteaConn(), staticRecord(t, giteaConn(), giteaPlaceholder, opts), opts...)
				if revokeCode(err) != test.code {
					t.Fatalf("RevokeRecord = %v (code %q), want code %q", err, revokeCode(err), test.code)
				}
				switch {
				case test.code == forgeapi.CodeUnreachable:
					unreachable(t, err, test.rep, test.lost)
				case err != nil:
					grantErr(t, err, codeOf(err), test.status)
				}
				if fe, ok := errors.AsType[*forgeapi.Error](err); ok && test.code == forgeapi.CodeGrantUnsupported {
					if fe.Kind != forgeapi.KindUnsupported || fe.Retryable {
						t.Errorf("RevokeRecord = kind %v, retryable %t, want unsupported and final", fe.Kind, fe.Retryable)
					}
					if want := "the instance ends no such credential by DELETE /token: Forgejo, Gitea before 1.27.0, or a credential that is not a Gitea access token"; fe.Message != want {
						t.Errorf("RevokeRecord message = %q, want %q", fe.Message, want)
					}
				}
				if got := w.paths(); !slices.Equal(got, []string{giteaSelf}) {
					t.Errorf("requests = %q, want the self route once", got)
				}
				if auth := w.auth(giteaSelf); len(auth) != 1 || auth[0] != "Bearer "+giteaPlaceholder {
					t.Errorf("Authorization = %q, want the record's token as a bearer", auth)
				}
			})
		})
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
					gitlabSelf: {status: http.StatusNoContent},
					giteaSelf:  {status: http.StatusNoContent},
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
