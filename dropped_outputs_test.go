package forgeapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked/maskedtest"
)

const (
	// droppedValue is the value each dropped member of a row's answer carries.
	droppedValue = "planted-dropped-value"
	// keptText is a member the row's decoder does read, which reaches an output.
	keptText = "kept-description-text"
)

// plantedOutputs is everything one client hands its consumer: each value an
// operation, the attempt hook or BudgetState returned, every counter label and
// every log line.
type plantedOutputs struct {
	logs   bytes.Buffer
	values []any
	mu     sync.Mutex
}

func (o *plantedOutputs) add(v ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.values = append(o.values, v...)
}

func (o *plantedOutputs) options() []Option {
	label := func(f Family, text ...string) { o.add(f.String(), text) }
	return []Option{
		WithLogger(slog.New(slog.NewJSONHandler(&o.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		WithCounters(Counters{
			UnknownEnumValue:       func(f Family, field string) { label(f, field) },
			RateLimited:            func(f Family) { label(f) },
			Retried:                func(f Family, op string) { label(f, op) },
			PartialResult:          func(f Family, reason PartialReason) { label(f, reason.String()) },
			EnvelopeError:          func(f Family, kind string) { label(f, kind) },
			SunsetSeen:             func(f Family) { label(f) },
			AddressRefusal:         func(f Family, kind string) { label(f, kind) },
			RedirectHopCapExceeded: func(f Family) { label(f) },
			RedirectPortRefused:    func(f Family) { label(f) },
			Deferred:               func(f Family, op string) { label(f, op) },
		}),
		WithAttemptHook(AttemptHook{
			Before: func(_ context.Context, a Attempt) error { o.add(a); return nil },
			After:  func(_ context.Context, a Attempt, ans Answer) { o.add(a, ans) },
		}),
	}
}

// text is every text the outputs hold at any depth, unexported fields and
// each error's own text included, then the log lines.
func (o *plantedOutputs) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var b strings.Builder
	// A pointer to a struct and one to its first field share an address, so
	// the type keeps the one walked first from hiding the other.
	type seenKey struct {
		p uintptr
		t reflect.Type
	}
	seen := map[seenKey]bool{}
	errorText := func(v reflect.Value) {
		if !v.CanInterface() {
			return
		}
		if e, ok := reflect.TypeAssert[error](v); ok {
			b.WriteString(e.Error() + "\n")
		}
	}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			b.WriteString(v.String() + "\n")
		case reflect.Pointer:
			k := seenKey{v.Pointer(), v.Type()}
			if v.IsNil() || seen[k] {
				return
			}
			seen[k] = true
			errorText(v)
			walk(v.Elem())
		case reflect.Interface:
			walk(v.Elem())
		case reflect.Struct:
			errorText(v)
			for _, field := range v.Fields() {
				walk(field)
			}
		case reflect.Slice:
			if v.Type().Elem().Kind() == reflect.Uint8 {
				b.Write(v.Bytes())
				b.WriteString("\n")
				return
			}
			fallthrough
		case reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Map:
			for it := v.MapRange(); it.Next(); {
				walk(it.Key())
				walk(it.Value())
			}
		default:
		}
	}
	for _, v := range o.values {
		walk(reflect.ValueOf(&v).Elem())
	}
	return b.String() + o.logs.String()
}

// plantedInstance answers each "METHOD escaped-path" from replies, each 2xx
// body under an entity tag it answers 304 for, and records what arrived, a
// request naming an entity tag as "METHOD escaped-path If-None-Match". A route
// it has no reply for fails the test.
func plantedInstance(t *testing.T, replies map[string]movedReply) (*httptest.Server, func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		sent []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		mu.Lock()
		if r.Header.Get("If-None-Match") != "" {
			sent = append(sent, key+" If-None-Match")
		} else {
			sent = append(sent, key)
		}
		mu.Unlock()
		reply, ok := replies[key]
		w.Header().Set("Content-Type", "application/json")
		gitlabLastPage(w.Header(), r, reply.body)
		switch {
		case !ok:
			t.Errorf("Setup: the instance has no reply for %s", key)
			w.WriteHeader(http.StatusNotFound)
			reply.body = `{"message":"Not Found"}`
		case reply.location != "":
			w.Header().Set("Location", reply.location)
			w.WriteHeader(http.StatusMovedPermanently)
			return
		case reply.status != 0:
			w.WriteHeader(reply.status)
		default:
			sum := sha256.Sum256([]byte(reply.body))
			tag := `"` + hex.EncodeToString(sum[:8]) + `"`
			w.Header().Set("ETag", tag)
			if r.Header.Get("If-None-Match") == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if _, err := w.Write([]byte(reply.body)); err != nil {
			t.Errorf("Setup: writing the answer for %s: %v", key, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

// plantedCase is one dropped row, the operation that reads it and the answer
// that row receives, each dropped member of it carrying [droppedValue].
type plantedCase struct {
	call    func(context.Context, *Client) (any, error)
	held    *plantedHeld
	cred    CredentialSource
	replies map[string]movedReply
	product spec.Product
	op, row string
	// route is the row's request as the instance records it.
	route string
	body  string
	// moveFrom redirects to route, for a row the operation reads only after
	// a move.
	moveFrom string
	// kept is whether the operation's value carries the record's description.
	kept bool
	app  *plantedApp
}

// plantedApp is a credential on which an operation revalidates a row it
// otherwise reads unconditionally, and the type the read cache then holds.
type plantedApp struct {
	cred CredentialSource
	held *plantedHeld
}

// plantedHeld is the type an operation decodes a row's answer into, which the
// read cache holds, and the row's path under the API root.
type plantedHeld struct {
	into func() any
	at   []transport.Part
}

// githubPlantedRepo is a GitHub repository record carrying temp_clone_token at
// its top and in each repository it nests.
func githubPlantedRepo(id int64, fullName string) map[string]any {
	owner, _, _ := strings.Cut(fullName, "/")
	nested := func(name string) map[string]any {
		return map[string]any{"id": 98, "full_name": name, "owner": map[string]any{"id": 97, "login": "upstream", "type": "User"}, "temp_clone_token": droppedValue}
	}
	return map[string]any{
		"id": id, "full_name": fullName, "description": keptText, "private": true, "default_branch": "main",
		"owner":            map[string]any{"id": 7, "login": owner, "type": "Organization"},
		"permissions":      map[string]any{"push": true},
		"temp_clone_token": droppedValue,
		"parent":           nested("upstream/parent"), "source": nested("upstream/source"), "template_repository": nested("upstream/template"),
	}
}

// gitlabPlantedProject is a GitLab project record carrying runners_token at
// its top and in the project it was forked from.
func gitlabPlantedProject() map[string]any {
	return map[string]any{
		"id": 3, "path_with_namespace": gitlabTestSelector, "description": keptText, "visibility": "private", "default_branch": "main",
		"namespace":           map[string]any{"id": 7, "kind": "group", "full_path": "example/group", "web_url": "https://forge.example/groups/example/group"},
		"permissions":         map[string]any{"project_access": map[string]any{"access_level": 40}},
		"runners_token":       droppedValue,
		"forked_from_project": map[string]any{"id": 98, "path_with_namespace": "upstream/parent", "runners_token": droppedValue},
	}
}

func plantedJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Setup: encoding a planted answer: %v", err)
	}
	return string(b)
}

// plantedCases is every dropped row this test plants an answer for.
func plantedCases(t *testing.T) []plantedCase {
	t.Helper()
	const (
		repos    = "GET /api/v3/repos/example/example"
		projects = "GET /api/v4/projects/" + gitlabTestEncoded
	)
	repo, project := githubPlantedRepo(3, githubTestSelector), gitlabPlantedProject()
	ghRead := map[string]movedReply{githubVersionsRoute: {body: githubServedVersions}}
	glRead := map[string]movedReply{gitlabTokenRoute: {body: `{"scopes":["api"],"granular":false}`}}
	probe := map[string]movedReply{
		githubVersionsRoute: {body: githubServedVersions}, githubUserRoute: {body: githubProbeUser},
		githubOwnerRoute: {body: githubProbeOrg}, githubOrgReposRoute: {body: githubProbeRepos},
	}
	grant := func(owner, need string) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.GrantCaps(ctx, WithProbe(owner, need)) }
	}
	listed := func(opts ...ListOption) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.ListRepos(ctx, opts...) }
	}
	affordances := func(ref RepoRef) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.RepoAffordances(ctx, ref) }
	}
	read := func(sel RepoSelector) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.ReadRepo(ctx, sel) }
	}
	privateRepo := githubPlantedRepo(5, "example/kept-private")
	fineGrained := tokens("github_pat_placeholder")
	held := func(into func() any, at ...string) *plantedHeld {
		h := &plantedHeld{into: into}
		for _, part := range at {
			h.at = append(h.at, transport.Literal(part))
		}
		return h
	}
	oneRepo := func() any { return new(githubwire.RestRepo) }
	repoList := func() any { return new([]githubwire.RestRepo) }
	projectList := func() any { return new([]gitlabwire.RestProject) }
	edit := func(ref RepoRef, req RepoEdit) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.EditRepo(ctx, ref, req) }
	}
	archive := func(ref RepoRef) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.ArchiveRepo(ctx, ref) }
	}
	unarchive := func(ref RepoRef) func(context.Context, *Client) (any, error) {
		return func(ctx context.Context, c *Client) (any, error) { return c.UnarchiveRepo(ctx, ref) }
	}
	description := RepoEdit{Description: new(keptText)}
	ghTopics := map[string]movedReply{githubVersionsRoute: {body: githubServedVersions}, "PUT /api/v3/repos/example/example/topics": {body: `{"names":[]}`}}
	oneProject := &plantedHeld{into: func() any { return new(gitlabwire.RestProject) }, at: []transport.Part{transport.Literal("/projects/"), transport.ProjectPath(gitlabTestSelector)}}
	return []plantedCase{
		{product: spec.GitHub, op: "ReadRepo", row: "GET /repos/{owner}/{repo}", route: repos, body: plantedJSON(t, repo), replies: ghRead, call: read(ByRef(githubTestRef())), kept: true, held: held(oneRepo, "/repos/example/example")},
		{product: spec.GitHub, op: "ReadRepo", row: "GET /repositories/{id}", route: "GET /api/v3/repositories/3", body: plantedJSON(t, repo), replies: ghRead, call: read(ByForgeID(3)), kept: true, held: held(oneRepo, "/repositories/3")},
		{product: spec.GitHub, op: "ListRepos", row: "GET /user/repos", route: githubUserReposRoute, body: plantedJSON(t, []any{repo}), replies: ghRead, call: listed(), kept: true, app: &plantedApp{cred: tokens("ghu_placeholder"), held: held(repoList, "/user/repos")}},
		{product: spec.GitHub, op: "RepoAffordances", row: "GET /repos/{owner}/{repo}", route: repos, body: plantedJSON(t, repo), replies: ghRead, call: affordances(githubTestRef()), held: held(oneRepo, "/repos/example/example")},
		{product: spec.GitHub, op: "RepoAffordances", row: "GET /repositories/{id}", route: "GET /api/v3/repositories/3", moveFrom: repos, body: plantedJSON(t, repo), replies: ghRead, call: affordances(githubTestRef()), kept: true, held: held(oneRepo, "/repositories/3")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /orgs/{owner}/repos", route: githubOrgReposRoute, body: plantedJSON(t, []any{privateRepo}), replies: map[string]movedReply{
			githubVersionsRoute: {body: githubServedVersions}, githubUserRoute: {body: githubProbeUser}, githubOwnerRoute: {body: githubProbeOrg},
			"GET /api/v3/repos/example/kept-private/branches": {body: `[]`},
		}, cred: fineGrained, call: grant("example", "contents:read"), held: held(repoList, "/orgs/example/repos")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /user/repos", route: githubUserReposRoute, body: plantedJSON(t, []any{privateRepo}), replies: map[string]movedReply{
			githubVersionsRoute: {body: githubServedVersions}, githubUserRoute: {body: githubProbeUser},
			"GET /api/v3/users/example-user":                  {body: `{"id":42,"login":"example-user","type":"User"}`},
			"GET /api/v3/repos/example/kept-private/branches": {body: `[]`},
		}, cred: fineGrained, call: grant("example-user", "contents:read"), held: held(repoList, "/user/repos")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /repos/{owner}/{repo}", route: repos, body: plantedJSON(t, repo), replies: probe, cred: fineGrained, call: grant("example", "metadata:read")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /repos/{owner}/{repo}/hooks", route: repos + "/hooks", body: plantedJSON(t, []any{map[string]any{
			"id": 1, "name": "web", "active": true, "config": map[string]any{"url": "https://hooks.example/", "content_type": "json", "secret": droppedValue},
		}}), replies: probe, cred: fineGrained, call: grant("example", "repository_hooks:read")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /repos/{owner}/{repo}/issues", route: githubProbeIssues, body: plantedJSON(t, []any{map[string]any{
			"id": 1, "number": 1, "title": "an issue", "repository": repo,
		}}), replies: probe, cred: fineGrained, call: grant("example", "issues:read")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /repos/{owner}/{repo}/pulls", route: githubProbePulls, body: plantedJSON(t, []any{map[string]any{
			"id": 1, "number": 1, "head": map[string]any{"ref": "topic", "repo": repo}, "base": map[string]any{"ref": "main", "repo": repo},
		}}), replies: probe, cred: fineGrained, call: grant("example", "pull_requests:read")},
		{product: spec.GitHub, op: "GrantCaps", row: "GET /repos/{owner}/{repo}/secret-scanning/alerts", route: repos + "/secret-scanning/alerts", body: plantedJSON(t, []any{map[string]any{
			"number": 1, "state": "open", "secret_type": "example_token", "secret": droppedValue,
		}}), replies: probe, cred: fineGrained, call: grant("example", "secret_scanning_alerts:read")},
		{product: spec.GitHub, op: "EditRepo", row: "PATCH /repos/{owner}/{repo}", route: "PATCH /api/v3/repos/example/example", body: plantedJSON(t, repo), replies: ghRead, call: edit(githubTestRef(), description), kept: true},
		{product: spec.GitHub, op: "EditRepo", row: "GET /repos/{owner}/{repo}", route: repos, body: plantedJSON(t, repo), replies: ghTopics, call: edit(githubTestRef(), RepoEdit{Topics: &[]string{}}), kept: true},
		{product: spec.GitHub, op: "ArchiveRepo", row: "PATCH /repos/{owner}/{repo}", route: "PATCH /api/v3/repos/example/example", body: plantedJSON(t, repo), replies: ghRead, call: archive(githubTestRef()), kept: true},
		{product: spec.GitHub, op: "UnarchiveRepo", row: "PATCH /repos/{owner}/{repo}", route: "PATCH /api/v3/repos/example/example", body: plantedJSON(t, repo), replies: ghRead, call: unarchive(githubTestRef()), kept: true},
		{product: spec.GitLab, op: "EditRepo", row: "PUT /projects/{id}", route: "PUT /api/v4/projects/" + gitlabTestEncoded, body: plantedJSON(t, project), replies: glRead, call: edit(gitlabRepoRef(gitlabTestSelector), description), kept: true},
		{product: spec.GitLab, op: "ArchiveRepo", row: "POST /projects/{id}/archive", route: "POST /api/v4/projects/" + gitlabTestEncoded + "/archive", body: plantedJSON(t, project), replies: glRead, call: archive(gitlabRepoRef(gitlabTestSelector)), kept: true},
		{product: spec.GitLab, op: "UnarchiveRepo", row: "POST /projects/{id}/unarchive", route: "POST /api/v4/projects/" + gitlabTestEncoded + "/unarchive", body: plantedJSON(t, project), replies: glRead, call: unarchive(gitlabRepoRef(gitlabTestSelector)), kept: true},
		{product: spec.GitLab, op: "ReadRepo", row: "GET /projects/{id}", route: projects, body: plantedJSON(t, project), replies: glRead, call: read(ByRef(gitlabRepoRef(gitlabTestSelector))), kept: true, held: oneProject},
		{product: spec.GitLab, op: "RepoAffordances", row: "GET /projects/{id}", route: projects, body: plantedJSON(t, project), replies: glRead, call: affordances(gitlabRepoRef(gitlabTestSelector)), held: oneProject},
		{product: spec.GitLab, op: "ListRepos", row: "GET /projects", route: gitlabProjectsListRoute, body: plantedJSON(t, []any{project}), replies: glRead, call: listed(), kept: true, held: held(projectList, "/projects")},
		{product: spec.GitLab, op: "ListRepos", row: "GET /groups/{owner}/projects", route: "GET /api/v4/groups/example/projects", body: plantedJSON(t, []any{project}), replies: glRead, call: listed(WithOwner("example")), kept: true, held: held(projectList, "/groups/example/projects")},
		{product: spec.GitLab, op: "ListRepos", row: "GET /users/{owner}/projects", route: "GET /api/v4/users/example-user/projects", body: plantedJSON(t, []any{project}), replies: map[string]movedReply{
			gitlabTokenRoute: {body: `{"scopes":["api"],"granular":false}`},
			"GET /api/v4/groups/example-user/projects": {status: http.StatusNotFound, body: `{"message":"404 Group Not Found"}`},
		}, call: listed(WithOwner("example-user")), kept: true, held: held(projectList, "/users/example-user/projects")},
	}
}

// plantedClient is a client of product over srv whose every output lands in out.
func plantedClient(t *testing.T, product spec.Product, srv *httptest.Server, cred CredentialSource, out *plantedOutputs) (*Client, *transport.Conn) {
	t.Helper()
	opts := append([]Option{WithWireTransport(srv.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true)}, out.options()...)
	if product == spec.GitLab {
		c, err := gitlabOpen(plantedConn(t, srv, cred, gitlabTestToken, opts), time.Now, opts...)
		if err != nil {
			t.Fatalf("Setup: gitlabOpen = %v", err)
		}
		return &Client{d: c}, c.core
	}
	c, err := githubOpen(plantedConn(t, srv, cred, githubTestToken, opts), time.Now, opts...)
	if err != nil {
		t.Fatalf("Setup: githubOpen = %v", err)
	}
	return &Client{d: c}, c.core
}

// plantedConn is the connection to srv carrying cred, or a static source of
// token where cred is nil.
func plantedConn(t *testing.T, srv *httptest.Server, cred CredentialSource, token string, opts []Option) *Connection {
	t.Helper()
	if cred != nil {
		return &Connection{WebBaseURL: srv.URL, Credential: cred}
	}
	return staticConn(t, Connection{WebBaseURL: srv.URL}, token, opts...)
}

// plantedHeldEntry reads tc's row twice into held's type, the second served
// from the read cache, and holds the cached entry to the decoded description
// without the dropped member's value; asDeclared leaves the read as its row
// declares it, else it is revalidated as an App token's read is.
func plantedHeldEntry(t *testing.T, tc *plantedCase, cred CredentialSource, held *plantedHeld, asDeclared bool) {
	t.Helper()
	srv, sent := plantedInstance(t, map[string]movedReply{tc.route: {body: tc.body}})
	_, conn := plantedClient(t, tc.product, srv, cred, &plantedOutputs{})
	path, err := transport.BuildPath(held.at...)
	if err != nil {
		t.Fatalf("Setup: BuildPath = %v", err)
	}
	var resp *transport.Response
	for range 2 {
		into := held.into()
		req := declare(conn, tc.row, &transport.Request{Op: tc.op, Method: http.MethodGet, Built: path, Into: into})
		req.Unconditional = req.Unconditional && asDeclared
		resp, err = conn.Do(t.Context(), req)
		if err != nil {
			t.Fatalf("reading %s into %T = %v", tc.route, into, err)
		}
	}
	if got := sent(); !slices.Equal(got, []string{tc.route, tc.route + " If-None-Match"}) {
		t.Fatalf("Setup: the reads sent %v, want %s, then revalidated", got, tc.route)
	}
	if !resp.Revalidated {
		t.Fatalf("the second read of %s was not served from the read cache", tc.route)
	}
	if maskedtest.Leak(string(resp.Body), droppedValue) || !strings.Contains(string(resp.Body), keptText) {
		t.Errorf("the held entry = %s, want the decoded description and no dropped member's value", resp.Body)
	}
}

// TestADroppedMemberOfAnAnswerReachesNoOutput plants a known value in each
// dropped member of every base row's answer, nested copies included, and
// holds every output to never carrying it: the operation's value or error,
// the read cache's held entry, each attempt the hook saw, BudgetState, every
// counter label and every log line, on an answer taken, refused and cut
// short. An extension package plants its own rows' members.
func TestADroppedMemberOfAnAnswerReachesNoOutput(t *testing.T) {
	cases := map[string]plantedCase{}
	for _, tc := range plantedCases(t) {
		cases[string(tc.product)+" "+tc.op+" "+tc.row] = tc
	}
	for i := range spec.Table {
		e := &spec.Table[i]
		for j := range e.Rows {
			row := &e.Rows[j]
			if len(row.Dropped) == 0 || e.Package != "" {
				continue
			}
			key := string(e.Product) + " " + e.Op() + " " + row.Name
			tc, ok := cases[key]
			delete(cases, key)
			t.Run(rowCase(e, row), func(t *testing.T) {
				if !ok {
					t.Fatalf("Setup: no droppedValue answer for %s", key)
				}
				for _, name := range row.Dropped {
					if !strings.Contains(tc.body, `"`+name+`":"`+droppedValue+`"`) {
						t.Fatalf("Setup: the droppedValue answer carries no %s: %s", name, tc.body)
					}
				}
				for _, v := range []struct {
					name  string
					reply movedReply
				}{
					{name: "answered", reply: movedReply{body: tc.body}},
					{name: "refused", reply: movedReply{status: http.StatusForbidden, body: tc.body}},
					{name: "refused_with_the_answer_as_its_message", reply: movedReply{status: http.StatusForbidden, body: `{"error":"insufficient_scope","message":` + tc.body + `}`}},
					{name: "cut_short", reply: movedReply{body: tc.body[:len(tc.body)-1]}},
				} {
					t.Run(v.name, func(t *testing.T) {
						replies := maps.Clone(tc.replies)
						replies[tc.route] = v.reply
						if tc.moveFrom != "" {
							replies[tc.moveFrom] = movedReply{location: strings.TrimPrefix(tc.route, "GET ")}
						}
						srv, sent := plantedInstance(t, replies)
						out := &plantedOutputs{}
						client, _ := plantedClient(t, tc.product, srv, tc.cred, out)
						for range 2 {
							got, err := tc.call(t.Context(), client)
							out.add(got, err)
						}
						out.add(client.BudgetState(), client.Caps())
						if !slices.Contains(sent(), tc.route) {
							t.Fatalf("Setup: %s sent %v, never the row's %s", tc.op, sent(), tc.route)
						}
						text := out.text()
						if maskedtest.Leak(text, droppedValue) {
							t.Errorf("an output carries the dropped member's value:\n%s", text)
						}
						if tc.kept && v.name == "answered" && !strings.Contains(text, keptText) {
							t.Errorf("no output carries the decoded description %q:\n%s", keptText, text)
						}
					})
				}
				if tc.app != nil {
					t.Run("held_on_an_app_token", func(t *testing.T) {
						replies := maps.Clone(tc.replies)
						replies[tc.route] = movedReply{body: tc.body}
						srv, sent := plantedInstance(t, replies)
						out := &plantedOutputs{}
						client, _ := plantedClient(t, tc.product, srv, tc.app.cred, out)
						for range 2 {
							got, err := tc.call(t.Context(), client)
							out.add(got, err)
						}
						if got := sent(); !slices.Contains(got, tc.route+" If-None-Match") {
							t.Fatalf("Setup: %s twice sent %v, want the second revalidated", tc.op, got)
						}
						if text := out.text(); maskedtest.Leak(text, droppedValue) || !strings.Contains(text, keptText) {
							t.Errorf("the outputs of the held answer = %s, want the decoded description and no dropped member's value", text)
						}
						plantedHeldEntry(t, &tc, tc.app.cred, tc.app.held, false)
					})
				}
				t.Run("held", func(t *testing.T) {
					if tc.held == nil {
						replies := maps.Clone(tc.replies)
						replies[tc.route] = movedReply{body: tc.body}
						srv, sent := plantedInstance(t, replies)
						client, _ := plantedClient(t, tc.product, srv, tc.cred, &plantedOutputs{})
						for range 2 {
							_, _ = tc.call(t.Context(), client)
						}
						if got := sent(); !slices.Contains(got, tc.route) || slices.Contains(got, tc.route+" If-None-Match") {
							t.Errorf("%s twice sent %v, want %s and never revalidated: the case names no held type", tc.op, got, tc.route)
						}
						return
					}
					plantedHeldEntry(t, &tc, tc.cred, tc.held, true)
				})
			})
		}
	}
	for key := range cases {
		t.Errorf("Setup: a droppedValue answer for %s, which states no dropped member", key)
	}
}
