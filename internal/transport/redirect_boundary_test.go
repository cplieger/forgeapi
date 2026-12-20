package transport

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// hopServer answers a request to from with status and the Location location
// names, written as is so no dot segment or escape is cleaned on the way out,
// and answers every other request 200. It records each request's URI.
type hopServer struct {
	srv    *httptest.Server
	uris   []string
	bodies []string
	mu     sync.Mutex
}

func newHopServer(t *testing.T, from string, status int, location func(*http.Request) string) *hopServer {
	t.Helper()
	h := &hopServer{}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readBody(t, r)
		h.mu.Lock()
		h.uris = append(h.uris, r.RequestURI)
		h.bodies = append(h.bodies, body)
		h.mu.Unlock()
		if r.URL.EscapedPath() == from {
			w.Header().Set("Location", location(r))
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{}`)); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hopServer) seen() (uris, bodies []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.uris...), append([]string(nil), h.bodies...)
}

func at(location string) func(*http.Request) string {
	return func(*http.Request) string { return location }
}

// checkRefusedHop holds a refused hop to its code's failure, with no status,
// not retryable and the code's kind, refused before the hop is sent, so the
// instance saw the first request alone.
func checkRefusedHop(t *testing.T, h *hopServer, err error, code string) {
	t.Helper()
	var fe *Failure
	if !asError(err, &fe) || fe.Code != code || fe.Status != 0 || fe.Retryable {
		t.Errorf("the hop = %v, want %q with no status, not retryable", err, code)
	} else if code == codes.RedirectRefused && fe.Kind != codes.KindUpstream {
		t.Errorf("the hop = kind %v, want %v", fe.Kind, codes.KindUpstream)
	} else if code == codes.RepoRefStale && (fe.Kind != codes.KindMoved || fe.Moved == nil) {
		t.Errorf("the hop = kind %v, move %+v, want %v with a move", fe.Kind, fe.Moved, codes.KindMoved)
	}
	if uris, _ := h.seen(); len(uris) != 1 {
		t.Errorf("the instance saw %v, want the first request alone: a refused hop is never sent", uris)
	}
}

// TestAHopIsFollowedOnlyInsideItsExchangesBoundary: on an instance mounted at
// /a, a REST read's hop is followed only to a path under the API root
// /a/api/v1, and a document endpoint's only under its own path; a sibling
// mount, the web base outside the root and every path the one comparison finds
// ambiguous are refused.
func TestAHopIsFollowedOnlyInsideItsExchangesBoundary(t *testing.T) {
	const (
		offRoot   = "redirect hop leaves the request's endpoint root"
		separator = "redirect hop's path carries an encoded separator"
		nested    = "redirect hop's path carries a nested escape"
		dots      = "redirect hop's path carries an empty, dot or dot-dot segment"
	)
	for _, test := range []struct {
		name, from, location string
		why                  string
		absolute             bool
		followed             bool
	}{
		{name: "under_the_api_root", from: "/a/api/v1/user", location: "/a/api/v1/elsewhere", followed: true},
		{name: "a_sibling_mount", from: "/a/api/v1/user", location: "/b/api/v1/elsewhere", why: offRoot},
		{name: "the_web_base_outside_the_api_root", from: "/a/api/v1/user", location: "/a/elsewhere", why: offRoot},
		{name: "an_encoded_dot_segment", from: "/a/api/v1/user", location: "/a/api/v1/%2e%2e/elsewhere", why: dots},
		{name: "an_encoded_slash", from: "/a/api/v1/user", location: "/a/api/v1/x%2Felsewhere", why: separator},
		{name: "an_encoded_backslash", from: "/a/api/v1/user", location: "/a/api/v1/x%5Celsewhere", why: separator},
		{name: "a_nested_escape", from: "/a/api/v1/user", location: "/a/api/v1/x%252Felsewhere", why: nested},
		{name: "a_nested_escape_of_escaped_digits", from: "/a/api/v1/user", location: "/a/api/v1/x%25%32%46elsewhere", why: nested},
		{name: "a_nested_dot_segment", from: "/a/api/v1/user", location: "/a/api/v1/%25%32e%25%32e/elsewhere", why: nested},
		{name: "an_empty_segment", from: "/a/api/v1/user", location: "/a/api/v1//elsewhere", why: dots},
		{name: "under_a_document_endpoint", from: "/a/api/graphql", location: "/a/api/graphql/next", absolute: true, followed: true},
		{name: "off_a_document_endpoint_under_the_api_root", from: "/a/api/graphql", location: "/a/api/v1/user", absolute: true, why: offRoot},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHopServer(t, test.from, http.StatusFound, at(test.location))
			c := openTestConn(t, Config{WebBaseURL: h.srv.URL + "/a"})
			req := &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}
			if test.absolute {
				req.Path, req.AbsoluteURL = "", h.srv.URL+test.from
			}
			_, err := c.Do(t.Context(), req)
			if !test.followed {
				checkRefusedHop(t, h, err, codes.RedirectRefused)
				if fe, ok := errors.AsType[*Failure](err); ok && fe.Message.String() != test.why {
					t.Errorf("the hop's reason = %q, want %q", fe.Message, test.why)
				}
				return
			}
			uris, _ := h.seen()
			if err != nil || len(uris) != 2 || uris[1] != test.location {
				t.Errorf("the hop = %v after %v, want it followed to %s", err, uris, test.location)
			}
		})
	}
}

func TestAHopKeepsOnlyTheEncodedSlashesItsRequestWrote(t *testing.T) {
	built, err := BuildPath(Literal("/repos/o/r/commits/"), Ref("feature/x"))
	if err != nil {
		t.Fatalf("Setup: BuildPath = %v", err)
	}
	for _, test := range []struct {
		name, location string
		followed       bool
	}{
		{name: "the_tail_under_a_new_head", location: "/a/api/v1/repositories/7/commits/feature%2Fx", followed: true},
		{name: "the_same_path_under_a_new_repository", location: "/a/api/v1/repos/o/r2/commits/feature%2Fx", followed: true},
		{name: "a_slash_the_request_did_not_write", location: "/a/api/v1/repositories/7%2Fx/commits/feature%2Fx"},
		{name: "a_changed_ref_segment", location: "/a/api/v1/repositories/7/commits/other%2Fx"},
		{name: "the_ref_in_another_segment", location: "/a/api/v1/repositories/7/feature%2Fx/commits"},
		{name: "a_rewritten_escape", location: "/a/api/v1/repositories/7/commits/feature%2fx"},
		{name: "the_tail_off_the_root", location: "/b/api/v1/repositories/7/commits/feature%2Fx"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHopServer(t, "/a/api/v1/repos/o/r/commits/feature%2Fx", http.StatusMovedPermanently, at(test.location))
			c := openTestConn(t, Config{WebBaseURL: h.srv.URL + "/a"})
			_, err := c.Do(t.Context(), &Request{Op: "ResolveRef", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Built: built})
			if !test.followed {
				checkRefusedHop(t, h, err, codes.RedirectRefused)
				return
			}
			if uris, _ := h.seen(); err != nil || len(uris) != 2 || uris[1] != test.location {
				t.Errorf("the hop = %v after %v, want it followed to %s", err, uris, test.location)
			}
		})
	}
	project, err := BuildPath(Literal("/projects/"), ProjectPath("ns/p"), Literal("/repository/commits/main"))
	if err != nil {
		t.Fatalf("Setup: BuildPath = %v", err)
	}
	for location, followed := range map[string]bool{
		"/a/api/v1/projects/9/repository/commits/main":      true,
		"/a/api/v1/projects/ab%2Fp/repository/commits/main": false,
	} {
		h := newHopServer(t, "/a/api/v1/projects/ns%2Fp/repository/commits/main", http.StatusMovedPermanently, at(location))
		c := openTestConn(t, Config{WebBaseURL: h.srv.URL + "/a"})
		_, err := c.Do(t.Context(), &Request{Op: "ResolveRef", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Built: project})
		if !followed {
			checkRefusedHop(t, h, err, codes.RedirectRefused)
			continue
		}
		if uris, _ := h.seen(); err != nil || len(uris) != 2 || uris[1] != location {
			t.Errorf("the hop = %v after %v, want it followed to %s", err, uris, location)
		}
	}
	label, err := BuildPath(Literal("/repos/o/r/labels/"), Name("50%/done"))
	if err != nil {
		t.Fatalf("Setup: BuildPath = %v", err)
	}
	const moved = "/a/api/v1/repositories/7/labels/50%25%2Fdone"
	h := newHopServer(t, "/a/api/v1/repos/o/r/labels/50%25%2Fdone", http.StatusMovedPermanently, at(moved))
	c := openTestConn(t, Config{WebBaseURL: h.srv.URL + "/a"})
	_, err = c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Built: label})
	if uris, _ := h.seen(); err != nil || len(uris) != 2 || uris[1] != moved {
		t.Errorf("a label holding a %% and a slash = %v after %v, want it followed to %s", err, uris, moved)
	}
}

// TestALocationCarryingACredentialIsRefusedOnEveryConnection: on an anonymous
// and a credentialed connection, a same-boundary 302 to a Location with
// userinfo, which net/http would send as Basic credentials, or with a query
// key the row does not declare (GitLab's private_token, access_token,
// job_token and sudo, the Gitea family's token) is refused with nothing sent
// to it, and one adding only a declared paging key beside the keys the request
// sent is followed.
func TestALocationCarryingACredentialIsRefusedOnEveryConnection(t *testing.T) {
	for name, mode := range map[string]option{"anonymous": anonymous(), "credentialed": withCredentialSource(stubCredential{})} {
		t.Run(name, func(t *testing.T) {
			for _, test := range []struct {
				name     string
				location func(*http.Request) string
				followed bool
			}{
				{name: "userinfo", location: func(r *http.Request) string {
					return "http://planted:planted@" + r.Host + "/api/v1/elsewhere?per_page=30"
				}},
				{name: "private_token", location: at("/api/v1/elsewhere?per_page=30&private_token=planted")},
				{name: "access_token", location: at("/api/v1/elsewhere?access_token=planted")},
				{name: "job_token", location: at("/api/v1/elsewhere?job_token=planted")},
				{name: "sudo", location: at("/api/v1/elsewhere?sudo=root")},
				{name: "token", location: at("/api/v1/elsewhere?token=planted")},
				{name: "a_declared_paging_key", location: at("/api/v1/elsewhere?per_page=30&page=2"), followed: true},
			} {
				t.Run(test.name, func(t *testing.T) {
					h := newHopServer(t, "/api/v1/user", http.StatusFound, test.location)
					c := openTestConn(t, Config{WebBaseURL: h.srv.URL}, mode)
					_, err := c.Do(WithAnonymous(t.Context(), true), &Request{
						Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead,
						Path: "/user", Query: url.Values{"per_page": {"30"}}, Row: Row{Name: "GET /user", Query: []string{"page", "per_page"}},
					})
					if !test.followed {
						checkRefusedHop(t, h, err, codes.RedirectRefused)
						return
					}
					uris, _ := h.seen()
					if err != nil || len(uris) != 2 || uris[1] != "/api/v1/elsewhere?per_page=30&page=2" {
						t.Errorf("the hop = %v after %v, want it followed", err, uris)
					}
				})
			}
		})
	}
}

// TestARowThatFollowsNoRedirectSendsNothingToItsLocation: on a request with
// NoRedirect set, a hop inside the boundary is refused with nothing sent to
// it, and the hop's form and address checks still answer first, so a hop to a
// port outside the allowlist keeps its own code.
func TestARowThatFollowsNoRedirectSendsNothingToItsLocation(t *testing.T) {
	for _, test := range []struct {
		name     string
		location func(*http.Request) string
		code     string
	}{
		{name: "inside_the_boundary", location: at("/api/v1/elsewhere"), code: codes.RedirectRefused},
		{name: "to_a_port_outside_the_allowlist", location: func(r *http.Request) string {
			return "http://" + hostOnly(r.Host) + ":9/api/v1/elsewhere"
		}, code: codes.RedirectPortRefused},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHopServer(t, "/api/v1/user", http.StatusFound, test.location)
			c := openTestConn(t, Config{WebBaseURL: h.srv.URL})
			resp, err := c.Do(t.Context(), &Request{
				Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", NoRedirect: true,
			})
			checkRefusedHop(t, h, err, test.code)
			if resp == nil || resp.Status != http.StatusFound {
				t.Errorf("the refused hop = response %+v, want the 302 that asked for it beside the refusal", resp)
			}
		})
	}
}

// TestAWriteIsRefusedAtAHopOfAnyStatusOnItsOwnOrigin: a write answered 301,
// 302, 303, 307 or 308 follows none, even inside its boundary, so the one
// target it addressed is the only one it reaches.
func TestAWriteIsRefusedAtAHopOfAnyStatusOnItsOwnOrigin(t *testing.T) {
	for _, status := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			h := newHopServer(t, "/api/v1/repos/example/old/issues", status, at("/api/v1/repos/example/new/issues"))
			c := openTestConn(t, Config{WebBaseURL: h.srv.URL}, withMutations(true))
			_, err := c.Do(t.Context(), &Request{
				Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone,
				Path: "/repos/example/old/issues", Body: map[string]any{"title": "t"},
			})
			checkRefusedHop(t, h, err, codes.RepoRefStale)
		})
	}
}

// TestAHopThatWouldDropARequestsBodyIsRefused holds a read that carries a
// body, a document's: net/http follows a 301, 302 or 303 by sending GET with
// no body (go1.27.4 net/http/client.go redirectBehavior), whose answer is not
// the read's, so the hop is refused; a 307 keeps the method and the body and
// is followed inside the boundary.
func TestAHopThatWouldDropARequestsBodyIsRefused(t *testing.T) {
	for _, test := range []struct {
		status   int
		followed bool
	}{
		{status: http.StatusFound},
		{status: http.StatusTemporaryRedirect, followed: true},
	} {
		t.Run(strconv.Itoa(test.status), func(t *testing.T) {
			h := newHopServer(t, "/api/v1/graphql", test.status, at("/api/v1/graphql/next"))
			c := openTestConn(t, Config{WebBaseURL: h.srv.URL})
			_, err := c.Do(t.Context(), &Request{
				Op: "ListRepos", Method: http.MethodPost, Exchange: ExchangeRead, Replay: ReplayRead, Document: true,
				Path: "/graphql", Body: map[string]any{"query": "q"},
			})
			if !test.followed {
				checkRefusedHop(t, h, err, codes.RedirectRefused)
				return
			}
			uris, bodies := h.seen()
			if err != nil || len(uris) != 2 || bodies[1] != `{"query":"q"}` {
				t.Errorf("the hop = %v after %v carrying %q, want it followed with the body", err, uris, bodies)
			}
		})
	}
}

// TestAHopToAHostOutsideASCIIIsRefused holds a hop's host to ASCII before the
// origin comparison: "evİl.example" lowercases to "evil.example", but Go dials
// its IDNA form, another name, so following it sends the credential off the
// connection's origin.
func TestAHopToAHostOutsideASCIIIsRefused(t *testing.T) {
	for name, location := range map[string]string{
		"written":   "http://evİl.example/api/v1/user",
		"escaped":   "http://ev%C4%B0l.example/api/v1/user",
		"uppercase": "http://EVİL.example/api/v1/user",
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var hosts []string
			wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				hosts = append(hosts, r.URL.Host)
				mu.Unlock()
				if r.URL.Host != "evil.example" {
					return jsonAnswer(r, http.StatusOK, `{}`), nil
				}
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {location}}, Body: http.NoBody, Request: r}, nil
			})
			c := openTestConn(t, Config{WebBaseURL: "http://evil.example"}, withWireTransport(wire))
			_, err := c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.RedirectRefused {
				t.Errorf("the hop to %q = %v, want %q", location, err, codes.RedirectRefused)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(hosts) != 1 {
				t.Errorf("the wire saw hosts %q, want the first request alone", hosts)
			}
		})
	}
}

// TestOriginOfFoldsANameAndKeepsAZone holds the origin comparison to what is
// dialed: a name's ASCII case and an address's spelling fold, and neither a
// non-ASCII letter nor an IPv6 zone, which names an interface
// case-sensitively, does.
func TestOriginOfFoldsANameAndKeepsAZone(t *testing.T) {
	for _, test := range []struct {
		a, b string
		same bool
	}{
		{"http://FORGE.example/", "http://forge.example:80/", true},
		{"http://[FE80::0001]/", "http://[fe80::1]/", true},
		{"http://[fe80::1%25eth0]/", "http://[fe80::1%25eth0]:80/", true},
		{"http://[fe80::1%25eth0]/", "http://[fe80::1%25ETH0]/", false},
		{"http://g\u0130thub.com/", "http://github.com/", false},
		{"http://bitbuc\u212Aet.org/", "http://bitbucket.org/", false},
	} {
		a, errA := url.Parse(test.a)
		b, errB := url.Parse(test.b)
		if errA != nil || errB != nil {
			t.Fatalf("Setup: parsing %q and %q: %v, %v", test.a, test.b, errA, errB)
		}
		if got := originOf(a) == originOf(b); got != test.same {
			t.Errorf("originOf(%q) == originOf(%q) is %t (%q, %q), want %t", test.a, test.b, got, originOf(a), originOf(b), test.same)
		}
	}
}
