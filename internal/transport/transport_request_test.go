package transport

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

type seenRequest struct {
	target      string
	body        string
	contentType string
	mu          sync.Mutex
}

func (s *seenRequest) see(r *http.Request, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.target, s.body, s.contentType = r.RequestURI, body, r.Header.Get("Content-Type")
}

func (s *seenRequest) read() (target, body, contentType string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.target, s.body, s.contentType
}

func recordingInstance(t *testing.T) (*httptest.Server, *seenRequest) {
	t.Helper()
	seen := &seenRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.see(r, readBody(t, r))
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func TestARequestReachesTheRouteItNames(t *testing.T) {
	built, err := BuildPath(Literal("/projects/"), ProjectPath("group/sub"))
	if err != nil {
		t.Fatalf("Setup: BuildPath(group/sub) = %v", err)
	}
	for _, test := range []struct {
		name    string
		req     Request
		want    string
		refused bool
	}{
		{name: "a_path", req: Request{Path: "/repos/o/n"}, want: "/api/v1/repos/o/n"},
		{name: "a_path_and_a_query", req: Request{Path: "/repos/o/n/labels", Query: url.Values{"page": {"2"}}}, want: "/api/v1/repos/o/n/labels?page=2"},
		{name: "an_escaped_path", req: Request{Built: built}, want: "/api/v1/projects/group%2Fsub"},
		{name: "an_escaped_path_by_hand", req: Request{EscapedPath: "/projects/group%2Fsub"}, refused: true},
		{name: "an_escaped_path_and_a_query", req: Request{Built: built, Query: url.Values{"per_page": {"2"}}}, want: "/api/v1/projects/group%2Fsub?per_page=2"},
		{name: "an_escaped_path_and_a_query_by_hand", req: Request{EscapedPath: "/projects/group%2Fsub", Query: url.Values{"per_page": {"2"}}}, refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen := recordingInstance(t)
			c := openTestConn(t, Config{WebBaseURL: srv.URL})
			req := test.req
			req.Op, req.Method = "ListLabels", http.MethodGet
			req.Exchange, req.Replay = ExchangeRead, ReplayRead
			_, err := c.Do(t.Context(), &req)
			got, _, _ := seen.read()
			if test.refused {
				checkRefusedUnsent(t, &test.req, err, got)
				return
			}
			if err != nil {
				t.Fatalf("Do(%+v) = %v, want nil", test.req, err)
			}
			if got != test.want {
				t.Errorf("Do(%+v) reached %q, want %q", test.req, got, test.want)
			}
		})
	}
}

// A request reaches the API base's mount as the connection spells it, with or
// without a trailing slash, whether it names its path built from escaped parts
// or decoded.
func TestARequestKeepsTheAPIBasesEscapedMount(t *testing.T) {
	built, err := BuildPath(Literal("/projects/"), ProjectPath("group/sub"))
	if err != nil {
		t.Fatalf("Setup: BuildPath(group/sub) = %v", err)
	}
	for _, test := range []struct {
		name, want string
		req        Request
	}{
		{name: "built", req: Request{Built: built}, want: "/projects/group%2Fsub"},
		{name: "decoded", req: Request{Path: "/version"}, want: "/version"},
	} {
		for _, base := range []struct{ name, api, mount string }{
			{name: "escaped", api: "/team%3Ablue/api/v1", mount: "/team%3Ablue/api/v1"},
			{name: "escaped_trailing_slash", api: "/team%3Ablue/api/v1/", mount: "/team%3Ablue/api/v1"},
			{name: "literal_sub_delimiter", api: "/team!blue/api/v1", mount: "/team!blue/api/v1"},
		} {
			t.Run(test.name+"_"+base.name, func(t *testing.T) {
				srv, seen := recordingInstance(t)
				c := openTestConn(t, Config{WebBaseURL: srv.URL, APIBaseURL: srv.URL + base.api})
				req := test.req
				req.Op, req.Method, req.Exchange, req.Replay = "ListLabels", http.MethodGet, ExchangeRead, ReplayRead
				if _, err := c.Do(t.Context(), &req); err != nil {
					t.Fatalf("Do = %v, want nil", err)
				}
				if got, _, _ := seen.read(); got != base.mount+test.want {
					t.Errorf("Do reached %q, want %s%s", got, base.mount, test.want)
				}
			})
		}
	}
}

// A request on a scoped IPv6 base hands the RoundTripper an address whose zone
// is escaped: Go's client refuses to parse one with a bare %.
func TestARequestOnAScopedIPv6BaseKeepsItsZone(t *testing.T) {
	var sent string
	wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sent = r.URL.String()
		return jsonAnswer(r, http.StatusOK, `{}`), nil
	})
	c := openTestConn(t, Config{WebBaseURL: "http://[fe80::1%25eth0]:8080", APIBaseURL: "http://[fe80::1%25eth0]:8080/api/v1"}, withWireTransport(wire))
	req := Request{Op: "ListLabels", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/version"}
	if _, err := c.Do(t.Context(), &req); err != nil {
		t.Fatalf("Do = %v, want nil", err)
	}
	if want := "http://[fe80::1%25eth0]:8080/api/v1/version"; sent != want {
		t.Errorf("the RoundTripper was handed %q, want %q", sent, want)
	}
}

// Beside places a route in place of the root a base's path ends with, the mount
// before it spelled as the base escapes it, and none where the path does not end
// with the root.
func TestBesideReplacesTheRootTheBaseEndsWith(t *testing.T) {
	for _, test := range []struct {
		name, api, want string
		ok              bool
	}{
		{name: "the_root", api: "https://forge.example/api/v1", want: "https://forge.example/api/forgejo/v1/version", ok: true},
		{name: "a_mount_a_port_and_a_trailing_slash", api: "https://forge.example:8443/git/api/v1/", want: "https://forge.example:8443/git/api/forgejo/v1/version", ok: true},
		{name: "an_escaped_mount", api: "https://forge.example/team%3Ablue/api/v1", want: "https://forge.example/team%3Ablue/api/forgejo/v1/version", ok: true},
		{name: "an_escaped_root", api: "https://forge.example/api/%76%31", want: "https://forge.example/api/forgejo/v1/version", ok: true},
		{name: "a_scoped_ipv6_host", api: "https://[fe80::1%25eth0]/api/v1", want: "https://[fe80::1%25eth0]/api/forgejo/v1/version", ok: true},
		{name: "another_root", api: "https://forge.example/gitea-api"},
		{name: "a_root_inside_a_segment", api: "https://forge.example/xapi/v1"},
		{name: "a_root_across_an_escaped_slash", api: "https://forge.example/team/forge%2Fapi/v1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			api, err := url.Parse(test.api)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.api, err)
			}
			if got, ok := Beside(api, "/api/v1", "/api/forgejo/v1/version"); got != test.want || ok != test.ok {
				t.Errorf("Beside(%q) = %q, %t, want %q, %t", test.api, got, ok, test.want, test.ok)
			}
		})
	}
}

func TestARequestCarriesAJSONBodyExactlyWhenItHasOne(t *testing.T) {
	for _, test := range []struct {
		name        string
		req         Request
		body        string
		contentType string
	}{
		{name: "a_read", req: Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}},
		{
			name:        "a_mutation",
			req:         Request{Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/x", Body: map[string]any{"title": "<t>"}},
			body:        `{"title":"<t>"}`,
			contentType: "application/json",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen := recordingInstance(t)
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true))
			req := test.req
			if _, err := c.Do(t.Context(), &req); err != nil {
				t.Fatalf("Do(%s) = %v, want nil", test.req.Op, err)
			}
			_, body, contentType := seen.read()
			if body != test.body {
				t.Errorf("Do(%s) sent body %q, want %q", test.req.Op, body, test.body)
			}
			if contentType != test.contentType {
				t.Errorf("Do(%s) sent Content-Type %q, want %q", test.req.Op, contentType, test.contentType)
			}
		})
	}
}
