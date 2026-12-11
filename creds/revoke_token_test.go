package creds_test

import (
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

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

func TestRevokeRecordEndsAGitLabTokenByItsSelfRoute(t *testing.T) {
	for _, test := range []struct {
		name string
		rep  reply
		code string
	}{
		{name: "revoked", rep: reply{status: http.StatusNoContent}},
		{name: "already_ended", rep: reply{status: http.StatusUnauthorized, body: `{"message":"401 Unauthorized"}`}},
		{name: "refused", rep: reply{status: http.StatusForbidden, body: `{"message":"403 Forbidden"}`}, code: refusedCode},
		{name: "a_lost_answer", rep: reset, code: forgeapi.CodeUnreachable},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &tokenWire{routes: map[string]reply{gitlabSelf: test.rep}}
			opts := grantOpts(w)
			err := creds.RevokeRecord(t.Context(), gitlabConn(), staticRecord(t, gitlabConn(), "glpat-self", opts), opts...)
			if revokeCode(err) != test.code {
				t.Fatalf("RevokeRecord = %v (code %q), want code %q", err, revokeCode(err), test.code)
			}
			if test.code != "" && test.code != refusedCode {
				grantErr(t, err, test.code, 0)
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
	giteaUser        = "GET /api/v1/user"
	giteaList        = "GET /api/v1/users/example-user/tokens?limit=50&page=1"
	giteaDelete      = "DELETE /api/v1/users/example-user/tokens/7"
)

func giteaConn() forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: giteaWeb, Family: forgeapi.FamilyGitea}
}

// giteaRoutes is an instance naming itself by header, whose account holds
// the token as id 7 beside another, then edits.
func giteaRoutes(header, version string, edits map[string]reply) map[string]reply {
	routes := map[string]reply{
		giteaVersion: {status: http.StatusOK, body: `{"version":"` + version + `"}`, header: []string{header, version}},
		giteaUser:    {status: http.StatusOK, body: `{"id":3,"login":"example-user"}`},
		giteaList:    {status: http.StatusOK, body: `[{"id":6,"name":"ci","token_last_eight":"99999999"},{"id":7,"name":"app","token_last_eight":"a1b2c3d4"}]`},
		giteaDelete:  {status: http.StatusNoContent},
	}
	maps.Copy(routes, edits)
	return routes
}

func TestRevokeRecordEndsAGiteaTokenByItsID(t *testing.T) {
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("example-user:"+giteaPlaceholder))
	many := `[` + strings.Repeat(`{"id":1,"token_last_eight":"00000000"},`, 49) + `{"id":2,"token_last_eight":"00000000"}]`
	for _, test := range []struct {
		edits map[string]reply
		name  string
		code  string
		want  []string
	}{
		{name: "revoked", want: []string{giteaUser, giteaList, giteaDelete}},
		{name: "on_the_second_page", edits: map[string]reply{
			giteaList: {status: http.StatusOK, body: many},
			"GET /api/v1/users/example-user/tokens?limit=50&page=2": {status: http.StatusOK, body: `[{"id":7,"token_last_eight":"a1b2c3d4"}]`},
		}, want: []string{giteaUser, giteaList, "GET /api/v1/users/example-user/tokens?limit=50&page=2", giteaDelete}},
		{name: "already_ended_at_the_account_read", edits: map[string]reply{giteaUser: {status: http.StatusUnauthorized, body: `{"message":"token is required"}`}}, want: []string{giteaUser}},
		{name: "already_ended_at_the_list", edits: map[string]reply{giteaList: {status: http.StatusUnauthorized, body: `{"message":"auth required"}`}}, want: []string{giteaUser, giteaList}},
		{name: "deleted_meanwhile", edits: map[string]reply{giteaDelete: {status: http.StatusNotFound, body: `{"message":"not found"}`}}, want: []string{giteaUser, giteaList, giteaDelete}},
		{name: "no_write_user_scope", edits: map[string]reply{giteaDelete: {status: http.StatusForbidden, body: `{"message":"token does not have at least one of required scope(s)"}`}}, code: refusedCode, want: []string{giteaUser, giteaList, giteaDelete}},
		{name: "no_matching_row", edits: map[string]reply{giteaList: {status: http.StatusOK, body: `[{"id":6,"token_last_eight":"99999999"}]`}}, code: forgeapi.CodeGrantUnsupported, want: []string{giteaUser, giteaList}},
		{name: "two_matching_rows", edits: map[string]reply{giteaList: {status: http.StatusOK, body: `[{"id":6,"token_last_eight":"a1b2c3d4"},{"id":7,"token_last_eight":"a1b2c3d4"}]`}}, code: forgeapi.CodeGrantUnsupported, want: []string{giteaUser, giteaList}},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &tokenWire{routes: giteaRoutes("X-Gitea-Version", "1.27.3", test.edits)}
			opts := grantOpts(w)
			err := creds.RevokeRecord(t.Context(), giteaConn(), staticRecord(t, giteaConn(), giteaPlaceholder, opts), opts...)
			if revokeCode(err) != test.code {
				t.Fatalf("RevokeRecord = %v (code %q), want code %q", err, revokeCode(err), test.code)
			}
			var got []string
			for _, p := range w.paths() {
				if p != giteaVersion {
					got = append(got, p)
				}
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("requests = %q, want %q", got, test.want)
			}
			for _, route := range []string{giteaList, giteaDelete} {
				for _, a := range w.auth(route) {
					if a != basic {
						t.Errorf("%s Authorization = %q, want the token as the Basic password", route, a)
					}
				}
			}
		})
	}
}

func TestRevokeRecordRefusesAForgejoToken(t *testing.T) {
	w := &tokenWire{routes: giteaRoutes("X-Forgejo-Version", "11.0.1+gitea-1.22.0", nil)}
	opts := grantOpts(w)
	err := creds.RevokeRecord(t.Context(), giteaConn(), staticRecord(t, giteaConn(), giteaPlaceholder, opts), opts...)
	if codeOf(err) != forgeapi.CodeGrantUnsupported {
		t.Fatalf("RevokeRecord on Forgejo = %v, want grant_unsupported", err)
	}
	for _, p := range w.paths() {
		if p == giteaList || p == giteaDelete {
			t.Errorf("a Forgejo revoke sent %s, want no token route", p)
		}
	}
}

func TestRevokeRecordRefusesAStaticRecordBeforeSending(t *testing.T) {
	for _, test := range []struct {
		edit func(*creds.Record, *forgeapi.Connection)
		name string
		code string
	}{
		{name: "no_token", edit: func(r *creds.Record, _ *forgeapi.Connection) { r.Token = masked.Secret{} }},
		{name: "another_destination", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) {
			c.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("one")}}
		}},
		{name: "another_family", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) { c.Family = forgeapi.FamilyGitea }},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &tokenWire{routes: map[string]reply{gitlabSelf: {status: http.StatusNoContent}}}
			opts := grantOpts(w)
			rec, conn := staticRecord(t, gitlabConn(), "glpat-self", opts), gitlabConn()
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
