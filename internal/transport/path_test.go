package transport

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestBuildPathChecksEachRawComponentBeforeEscaping: the placeholder builder
// checks each kind's rule on the raw value, escapes the value once as one
// argument, and records a %2F only between components.
func TestBuildPathChecksEachRawComponentBeforeEscaping(t *testing.T) {
	for _, test := range []struct {
		name string
		part Part
		want string
		code string
	}{
		{name: "a_project_path", part: ProjectPath("group/sub/repo"), want: "/x/group%2Fsub%2Frepo"},
		{name: "a_ref", part: Ref("release/1.x"), want: "/x/release%2F1.x"},
		{name: "a_ref_of_a_package", part: Ref("@biomejs/biome@2.6.10"), want: "/x/@biomejs%2Fbiome@2.6.10"},
		{name: "a_ref_past_ascii", part: Ref("fix/#12-é"), want: "/x/fix%2F%2312-%C3%A9"},
		{name: "a_segment", part: Segment("o-1.x"), want: "/x/o-1.x"},
		{name: "a_name", part: Name("review/pr 12"), want: "/x/review%2Fpr%2012"},
		{name: "a_name_with_a_percent", part: Name("50% EU"), want: "/x/50%25%20EU"},
		{name: "an_empty_name", part: Name(""), code: codes.RepoRefInvalid},
		{name: "a_name_walking_up", part: Name("review/../prod"), code: codes.RepoRefInvalid},
		{name: "a_name_with_an_empty_component", part: Name("review//prod"), code: codes.RepoRefInvalid},
		{name: "a_name_with_an_escape", part: Name("review%2Fprod"), code: codes.RepoRefInvalid},
		{name: "a_name_with_a_backslash", part: Name(`review\prod`), code: codes.RepoRefInvalid},
		{name: "a_name_with_a_control_character", part: Name("review\nprod"), code: codes.RepoRefInvalid},
		{name: "a_name_not_utf8", part: Name("review\xff"), code: codes.RepoRefInvalid},
		{name: "a_project_path_walking_up", part: ProjectPath("group/../repo"), code: codes.RepoRefInvalid},
		{name: "a_project_path_with_an_escape", part: ProjectPath("group%2Frepo"), code: codes.RepoRefInvalid},
		{name: "a_segment_with_a_separator", part: Segment("a/b"), code: codes.RepoRefInvalid},
		{name: "a_ref_with_an_escaped_separator", part: Ref("release%2F1.x"), code: codes.RefInvalid},
		{name: "a_ref_with_a_nested_escape", part: Ref("release%252F1.x"), code: codes.RefInvalid},
		{name: "a_ref_that_is_a_range", part: Ref("a..b"), code: codes.RefInvalid},
		{name: "a_ref_that_names_a_path", part: Ref("main:README"), code: codes.RefInvalid},
		{name: "a_ref_with_a_backslash", part: Ref(`release\1.x`), code: codes.RefInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := BuildPath(Literal("/x/"), test.part)
			if test.code != "" {
				if fe, ok := err.(*Failure); !ok || fe.Code != test.code {
					t.Errorf("BuildPath(%q) = %v, want %s", test.part, err, test.code)
				}
				return
			}
			if err != nil || got.text != test.want {
				t.Fatalf("BuildPath(%q) = %q, %v, want %q", test.part, got.text, err, test.want)
			}
			if _, fe := pathSegments(got.text, got.slashes); fe != nil {
				t.Errorf("the comparison refused the built path %q: %v", got.text, fe)
			}
			var at []int
			for i := 0; ; i++ {
				j := strings.Index(got.text[i:], "%2F")
				if j < 0 {
					break
				}
				at, i = append(at, i+j), i+j
			}
			if !slices.Equal(got.slashes, at) {
				t.Errorf("BuildPath(%q) recorded %v, want every %%2F it wrote, %v", test.part, got.slashes, at)
			}
		})
	}
}

// TestTheOnePathComparisonRefusesAnAmbiguousPath: pathSegments normalizes
// escapes (RFC 3986 §6.2.2.1, §6.2.2.2) and refuses every form a server in
// front of the forge could resolve to another mount; pathUnder compares whole
// segments, so a sibling mount is not under the root.
func TestTheOnePathComparisonRefusesAnAmbiguousPath(t *testing.T) {
	for _, test := range []struct {
		name, path string
		slashes    []int
		want       []string
	}{
		{name: "escapes_normalized", path: "/%61%7e/caf%c3%a9", want: []string{"a~", "caf%C3%A9"}},
		{name: "a_built_slash_admitted", path: "/p/a%2fb", slashes: []int{4}, want: []string{"p", "a%2Fb"}},
		{name: "a_dot_segment", path: "/a/./b"},
		{name: "an_encoded_dot_dot_segment", path: "/a/%2e%2E/b"},
		{name: "a_half_encoded_dot_dot_segment", path: "/a/.%2E"},
		{name: "an_encoded_slash", path: "/a/b%2Fc"},
		{name: "an_encoded_slash_beside_a_built_one", path: "/p/a%2Fb%2Fc", slashes: []int{4}},
		{name: "a_built_slash_after_a_dot_dot", path: "/p/..%2Fb", slashes: []int{5}},
		{name: "an_encoded_backslash", path: "/a/b%5Cc"},
		{name: "a_literal_backslash", path: `/a/b\c`},
		{name: "an_empty_segment", path: "/a//b"},
		{name: "a_trailing_separator", path: "/a/"},
		{name: "a_nested_escaped_slash", path: "/a/%252F"},
		{name: "a_nested_escaped_backslash", path: "/a/%255C"},
		{name: "a_nested_escaped_dot", path: "/a/%252e"},
		{name: "a_malformed_escape", path: "/a/%2"},
		{name: "a_relative_path", path: "a/b"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, fe := pathSegments(test.path, test.slashes)
			if test.want == nil {
				if fe == nil {
					t.Errorf("pathSegments(%q) = %q, want refused", test.path, got)
				}
				return
			}
			if fe != nil || !slices.Equal(got, test.want) {
				t.Errorf("pathSegments(%q) = %q, %v, want %q", test.path, got, fe, test.want)
			}
		})
	}
	if !pathUnder([]string{"gitlab", "api", "v4", "user"}, []string{"gitlab", "api", "v4"}) {
		t.Error("a path below the root does not lie under it")
	}
	if pathUnder([]string{"gitlab2", "api", "v4"}, []string{"gitlab"}) {
		t.Error("a sibling mount lies under the root, want not")
	}
}

// TestARequestWhosePathTheComparisonRefusesSendsNothing: Conn.Do refuses a
// path named twice, or with a %2F the builder did not write, before any
// request.
func TestARequestWhosePathTheComparisonRefusesSendsNothing(t *testing.T) {
	built, err := BuildPath(Literal("/projects/"), ProjectPath("group/sub"))
	if err != nil {
		t.Fatalf("Setup: BuildPath = %v", err)
	}
	inside := Path{text: "/projects/a%2Fb%2Fc", slashes: []int{11}}
	for _, test := range []struct {
		name string
		req  Request
	}{
		{name: "built_and_escaped", req: Request{Built: built, EscapedPath: "/projects/group"}},
		{name: "built_and_a_path", req: Request{Built: built, Path: "/projects/group"}},
		{name: "a_slash_inside_the_placeholder_the_builder_did_not_write", req: Request{Built: inside}},
		{name: "a_dot_dot_path", req: Request{Path: "/repos/o/../n"}},
		{name: "a_nested_escape_by_hand", req: Request{EscapedPath: "/projects/a%252Fb"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen := recordingInstance(t)
			c := openTestConn(t, Config{WebBaseURL: srv.URL})
			req := test.req
			req.Op, req.Method = "ReadRepo", http.MethodGet
			req.Exchange, req.Replay = ExchangeRead, ReplayRead
			_, err := c.Do(t.Context(), &req)
			got, _, _ := seen.read()
			checkRefusedUnsent(t, &test.req, err, got)
		})
	}
}

// checkRefusedUnsent holds a request's answer to a local refusal of its path
// with nothing reaching the instance.
func checkRefusedUnsent(t *testing.T, req *Request, err error, reached string) {
	t.Helper()
	if fe, ok := err.(*Failure); !ok || fe.Code != codes.RequestInvalid {
		t.Errorf("Do(%+v) = %v, want %s", *req, err, codes.RequestInvalid)
	}
	if reached != "" {
		t.Errorf("Do(%+v) reached %q, want nothing sent", *req, reached)
	}
}

// TestABaseWhosePathTheComparisonRefusesIsRefusedAtOpen: an encoded "/" or
// "\", a literal "\", a nested escape, a dot segment and an empty segment in
// a base make Open answer CodeConnectionInvalid.
func TestABaseWhosePathTheComparisonRefusesIsRefusedAtOpen(t *testing.T) {
	for _, base := range []string{
		"https://forge.example.com/a%2Fb",
		"https://forge.example.com/a%5Cb",
		`https://forge.example.com/a\b`,
		"https://forge.example.com/a%252Fb",
		"https://forge.example.com/a/../b",
		"https://forge.example.com/a/%2e%2e/b",
		"https://forge.example.com//a",
	} {
		t.Run(strconv.Quote(base), func(t *testing.T) {
			_, err := Open(&Config{WebBaseURL: base}, settingsFor(withCredentialSource(stubCredential{}), withLogger(discardLogger())), testOptions())
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
				t.Errorf("Open(%q) = %v, want %s", base, err, codes.ConnectionInvalid)
			}
		})
	}
}

// TestUnderAPIReadsAnAddressThroughTheOneComparison: Conn.UnderAPI answers
// the normalized path beneath the API root, and nothing for a sibling mount,
// another host, the root itself or a path the comparison refuses.
func TestUnderAPIReadsAnAddressThroughTheOneComparison(t *testing.T) {
	c := openTestConn(t, Config{WebBaseURL: "https://forge.example.com/gitea", APIBaseURL: "https://forge.example.com/gitea/api/v1"})
	for _, test := range []struct {
		address, want string
		ok            bool
	}{
		{address: "https://forge.example.com/gitea/api/v1/repos/o/n", want: "/repos/o/n", ok: true},
		{address: "https://FORGE.example.com:443/gitea/api/%76%31/repos/o/n", want: "/repos/o/n", ok: true},
		{address: "https://forge.example.com/gitea2/api/v1/repos/o/n"},
		{address: "https://forge.example.com/gitea/api/v1"},
		{address: "https://forge.example.com/gitea/api/v1/repos/o%2Fx/n"},
		{address: "https://forge.example.com/gitea/api/v1/repos/../../x"},
		{address: "https://other.example.com/gitea/api/v1/repos/o/n"},
	} {
		got, ok := c.UnderAPI(test.address)
		if got != test.want || ok != test.ok {
			t.Errorf("UnderAPI(%q) = %q, %t, want %q, %t", test.address, got, ok, test.want, test.ok)
		}
	}
}

// TestUnderWebReadsAnAddressBeneathTheWebBase: Conn.UnderWeb reads an address
// against the web base as UnderAPI reads one against the API root.
func TestUnderWebReadsAnAddressBeneathTheWebBase(t *testing.T) {
	c := openTestConn(t, Config{WebBaseURL: "https://forge.example.com/gitlab", APIBaseURL: "https://forge.example.com/gitlab/api/v4"})
	for _, test := range []struct {
		address, want string
		ok            bool
	}{
		{address: "https://forge.example.com/gitlab/oauth/device", want: "/oauth/device", ok: true},
		{address: "https://FORGE.example.com:443/gitlab/oauth/%64evice", want: "/oauth/device", ok: true},
		{address: "https://forge.example.com/gitlab2/oauth/device"},
		{address: "https://forge.example.com/gitlab"},
		{address: "http://forge.example.com/gitlab/oauth/device"},
		{address: "https://other.example.com/gitlab/oauth/device"},
	} {
		got, ok := c.UnderWeb(test.address)
		if got != test.want || ok != test.ok {
			t.Errorf("UnderWeb(%q) = %q, %t, want %q, %t", test.address, got, ok, test.want, test.ok)
		}
	}
}

// TestNoDriverEscapesItsOwnPath holds every request path outside this package
// to the placeholder builder: no non-test file calls url.PathEscape or sets a
// request's EscapedPath.
func TestNoDriverEscapesItsOwnPath(t *testing.T) {
	t.Run("a_planted_site_is_found", func(t *testing.T) {
		const planted = `package p

import "net/url"

func f(r *Request, s string) {
	_ = Request{EscapedPath: url.PathEscape(s)}
	r.EscapedPath = s
}`
		if got := escapeSites(t, "planted.go", planted); len(got) != 3 {
			t.Errorf("escapeSites(planted) = %q, want the call, the key and the assignment", got)
		}
	})
	root := filepath.Join("..", "..")
	own, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var sites []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		abs, _ := filepath.Abs(path)
		switch {
		case d.IsDir() && (abs == own || path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata")):
			return filepath.SkipDir
		case d.IsDir(), !strings.HasSuffix(path, ".go"), strings.HasSuffix(path, "_test.go"):
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sites = append(sites, escapeSites(t, path, string(src))...)
		return nil
	})
	if err != nil {
		t.Fatalf("Setup: walking the module: %v", err)
	}
	for _, site := range sites {
		t.Errorf("%s escapes its own path; build it with transport.BuildPath", site)
	}
}

// escapeSites is every url.PathEscape reference, EscapedPath key and
// EscapedPath assignment in one file.
func escapeSites(t *testing.T, name, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatalf("Setup: parsing %s: %v", name, err)
	}
	urlName := ""
	for _, spec := range file.Imports {
		if spec.Path.Value == `"net/url"` {
			urlName = "url"
			if spec.Name != nil {
				urlName = spec.Name.Name
			}
		}
	}
	var sites []string
	at := func(n ast.Node, what string) { sites = append(sites, fset.Position(n.Pos()).String()+" "+what) }
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && urlName != "" && x.Name == urlName && n.Sel.Name == "PathEscape" {
				at(n, "url.PathEscape")
			}
		case *ast.KeyValueExpr:
			if k, ok := n.Key.(*ast.Ident); ok && k.Name == "EscapedPath" {
				at(n, "EscapedPath:")
			}
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if s, ok := lhs.(*ast.SelectorExpr); ok && s.Sel.Name == "EscapedPath" {
					at(n, "EscapedPath =")
				}
			}
		}
		return true
	})
	return sites
}
