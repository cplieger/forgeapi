package forgeapi_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// openOn opens a client of family over srv with hook installed.
func openOn(t *testing.T, srv *httptest.Server, family forgeapi.Family, apiRoot string, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	opts = append([]forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}, opts...)
	client, err := forgeapi.Open(context.Background(), withStatic(t, pin(forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot}, family), opts...), opts...)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

// TestPoolOfAnswersEveryVariantFromItsRowBeforeAnyAnswer holds PoolOf to the
// spec on a client that has sent nothing: every variant of every operation on
// every product answers its row's pool, never empty; a bare name an
// operation's inputs choose under, every method that sends nothing and a name
// that is no operation answer no pool.
func TestPoolOfAnswersEveryVariantFromItsRowBeforeAnyAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/version" {
			_, _ = io.WriteString(w, forgejoVersion)
			return
		}
		t.Errorf("PoolOf sent %s %s, want nothing", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	families := map[spec.Product]forgeapi.Family{spec.GitHub: forgeapi.FamilyGitHub, spec.GitLab: forgeapi.FamilyGitLab, spec.Gitea: forgeapi.FamilyGitea}
	for product, family := range families {
		client := openOn(t, srv, family, "/api/v4")
		for _, e := range slices.Concat(spec.Table, spec.Versions) {
			if e.Product != product {
				continue
			}
			for _, v := range e.Variants {
				row, _ := e.Row(v.Row)
				if pool, ok := client.PoolOf(v.Name); !ok || pool == "" || pool != row.Pool {
					t.Errorf("PoolOf(%q) on %s = (%q, %t), want (%q, true)", v.Name, product, pool, ok, row.Pool)
				}
			}
		}
		for _, name := range append([]string{"ListRepos", "NoSuchOperation", ""}, localNames...) {
			if pool, ok := client.PoolOf(name); ok || pool != "" {
				t.Errorf("PoolOf(%q) on %s = (%q, %t), want no pool", name, product, pool, ok)
			}
		}
	}
}

// TestPoolOfAnswersOneVersionVariant holds the instance's version reads to the
// one variant the client sends: instanceVersion answers its row's pool on
// every family, and instanceVersionPreflight, a write's fresh read no
// operation sends, answers no pool.
func TestPoolOfAnswersOneVersionVariant(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/version" {
			_, _ = io.WriteString(w, forgejoVersion)
			return
		}
		t.Errorf("PoolOf sent %s %s, want nothing", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	for _, family := range []forgeapi.Family{forgeapi.FamilyGitHub, forgeapi.FamilyGitLab, forgeapi.FamilyGitea} {
		client := openOn(t, srv, family, "/api/v4")
		if pool, ok := client.PoolOf("instanceVersion"); !ok || pool == "" {
			t.Errorf("PoolOf(instanceVersion) on %v = (%q, %t), want a pool", family, pool, ok)
		}
		if pool, ok := client.PoolOf("instanceVersionPreflight"); ok || pool != "" {
			t.Errorf("PoolOf(instanceVersionPreflight) on %v = (%q, %t), want no pool", family, pool, ok)
		}
	}
}

// localNames is every exported function and Client method that is no operation of
// its own, so it has no variant: it sends nothing.
var localNames = []string{
	"Client.Caps", "Client.BudgetState", "Client.PoolOf", "Client.Close",
	"PersonAction", "WithAttemptHook", "WithProbe", "ListAll", "Codes", "ReservedHeaders", "ReadLimit",
	"DefaultBudget", "WithMutations", "WithListPages", "WithStatusPages", "WithStatusReadsPerInterval", "WithStatusTimePerInterval", "WithRotationCursor", "WithMergeState", "WithReviews", "WithReviewRequested", "WithAssigned", "WithLastWords", "WithBranch", "WithWorkflow", "WithWaitReasons",
	"WithRetries", "WithReadConcurrency", "WithMutationConcurrency", "WithOperationTimeout",
	"WithMutationInterval", "WithMutationReserve",
	"WithReadCache", "WithWireTransport", "WithLogger", "WithCounters", "WithProxy",
	"WithPrivateAddresses", "WithPlaintextHTTP", "ValidateOwner", "WithPageBound", "WithAfter",
	"WithOwner", "WithVisibility", "WithRunState", "WithSince", "WithUpdatedSince", "WithState", "WithLabels", "WithTagPrefix", "WithPath", "WithMaxBytes", "ValidateCursor", "DecodeRepoRef", "RepoAt", "ValidateSelector", "ValidateRef", "ParseRemote",
	"DestinationOf", "NewStaticSource", "ByRef", "ByForgeID", "ConnectionCapabilities", "GrantCapabilities", "RepoCapabilities", "Fields",
}

// TestEveryExportedFunctionIsAnOperationOrLocal holds the pool mapping from
// the exported API: each exported function of the root and each exported
// Client method is an operation the spec maps a variant for, or a name of
// localNames, and each name of either the API exports.
func TestEveryExportedFunctionIsAnOperationOrLocal(t *testing.T) {
	exported := exportedFunctions(t)
	operations := map[string]bool{}
	for _, e := range spec.Table {
		if e.Package == "" && len(e.Variants) > 0 {
			operations[e.Method] = true
		}
	}
	for _, name := range exported {
		if !operations[name] && !slices.Contains(localNames, name) {
			t.Errorf("%s is exported, and is neither an operation with a variant nor named in localNames", name)
		}
	}
	for name := range operations {
		if !slices.Contains(exported, name) {
			t.Errorf("the spec maps operation %s, which the root does not export", name)
		}
	}
	for _, name := range localNames {
		if !slices.Contains(exported, name) {
			t.Errorf("localNames names %s, which the root does not export", name)
		}
	}
}

// exportedFunctions is each exported package-level function of the root's
// library files and each exported method on Client, as "Client.<Method>".
func exportedFunctions(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Setup: listing the root: %v", err)
	}
	var out []string
	fset := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("Setup: parsing %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() {
				continue
			}
			if fn.Recv == nil {
				out = append(out, fn.Name.Name)
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if id, ok := recv.(*ast.Ident); ok && id.Name == "Client" {
				out = append(out, "Client."+fn.Name.Name)
			}
		}
	}
	return out
}

// githubFake answers GitHub's REST list and its owner document, each with
// the pool figures set for its route, counting each route's requests.
type githubFake struct {
	remaining map[string]int
	sent      map[string]int
	mu        sync.Mutex
}

func (f *githubFake) count(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[route]
}

func (f *githubFake) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, pool, body := r.URL.Path, "core", `[]`
		if strings.HasSuffix(route, "/graphql") {
			pool = "graphql"
			body = `{"data":{"repositoryOwner":{"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}`
		}
		f.mu.Lock()
		f.sent[route]++
		remaining, ok := f.remaining[pool]
		f.mu.Unlock()
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("X-Github-Request-Id", "EXAMPLE:REQUEST:ID")
		if ok {
			h.Set("X-RateLimit-Resource", pool)
			h.Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			h.Set("X-RateLimit-Limit", "5000")
			h.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestEachListAlternativeIsAdmittedWhileTheOthersPoolIsHeld holds GitHub's two
// ListRepos variants to their own pools: with graphql at the reserve, the
// credential's REST list is sent, and with core at the reserve the owner's
// document is, by a hook that refuses any attempt naming no pool; each attempt
// names the variant its inputs selected.
func TestEachListAlternativeIsAdmittedWhileTheOthersPoolIsHeld(t *testing.T) {
	for _, c := range []struct {
		name, held, sends, route, variant string
		opts                              []forgeapi.ListOption
	}{
		{"rest_while_graphql_held", "graphql", "core", "/api/user/repos", "ListRepos:credential", nil},
		{"document_while_core_held", "core", "graphql", "/api/graphql", "ListRepos:owner", []forgeapi.ListOption{forgeapi.WithOwner("acme")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := &githubFake{remaining: map[string]int{c.held: 5, c.sends: 4000}, sent: map[string]int{}}
			srv := fake.serve(t)
			var mu sync.Mutex
			var seen []forgeapi.Attempt
			hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				seen = append(seen, a)
				if a.Pool == "" {
					return errors.New("an attempt naming no pool while a pool is held")
				}
				return nil
			}})
			client := openOn(t, srv, forgeapi.FamilyGitHub, "/api", hook, forgeapi.WithMutationReserve(10))
			heldOpts := []forgeapi.ListOption{forgeapi.WithOwner("acme")}
			if c.held == "core" {
				heldOpts = nil
			}
			if _, err := client.ListRepos(t.Context(), heldOpts...); err != nil {
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReserveHeld {
					t.Fatalf("Setup: the list putting %s at 5 = %v, want a page or %q", c.held, err, forgeapi.CodeReserveHeld)
				}
			}
			before := fake.count(c.route)
			if _, err := client.ListRepos(t.Context(), c.opts...); err != nil {
				t.Errorf("ListRepos on %s with %s at the reserve = %v, want it sent", c.sends, c.held, err)
			}
			if got := fake.count(c.route) - before; got != 1 {
				t.Errorf("the instance saw %d request(s) on %s, want 1", got, c.route)
			}
			mu.Lock()
			defer mu.Unlock()
			last := seen[len(seen)-1]
			if last.Variant != c.variant || last.Pool != c.sends {
				t.Errorf("the last attempt = variant %q, pool %q, want %q on %q", last.Variant, last.Pool, c.variant, c.sends)
			}
		})
	}
}

// TestAnOwnerOfDigitsAloneIsItsOwnVariant holds the owner's form to the
// variant its call carries.
func TestAnOwnerOfDigitsAloneIsItsOwnVariant(t *testing.T) {
	fake := &githubFake{remaining: map[string]int{}, sent: map[string]int{}}
	srv := fake.serve(t)
	var mu sync.Mutex
	var variants []string
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		mu.Lock()
		defer mu.Unlock()
		variants = append(variants, a.Variant)
		return nil
	}})
	client := openOn(t, srv, forgeapi.FamilyGitHub, "/api", hook)
	for _, opts := range [][]forgeapi.ListOption{nil, {forgeapi.WithOwner("acme")}, {forgeapi.WithOwner("123")}} {
		if _, err := client.ListRepos(t.Context(), opts...); err != nil {
			t.Fatalf("ListRepos = %v, want nil", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	// The credential's list is the connection's first REST call, so its
	// versions read is an attempt of the same variant.
	want := []string{"ListRepos:credential", "ListRepos:credential", "ListRepos:owner", "ListRepos:digitowner"}
	if !slices.Equal(variants, want) {
		t.Errorf("the attempts' variants = %v, want %v", variants, want)
	}
}
