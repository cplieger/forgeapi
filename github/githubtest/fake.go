package githubtest

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/go/core/masked"
)

// The pin a client sends where the instance serves it, and the header GitHub
// echoes it in (https://docs.github.com/en/rest/about-the-rest-api/api-versions).
const (
	pinnedVersion  = "2026-03-10"
	versionHeader  = "X-GitHub-Api-Version"
	selectedHeader = "X-GitHub-Api-Version-Selected"
)

const (
	dotComWeb      = "https://github.com"
	dotComUploads  = "uploads.github.com"
	ghesREST       = "/api/v3"
	ghesUploads    = "/api/uploads"
	ghesDocument   = "/api/graphql"
	uploadPrefix   = "/uploads"
	documentRoute  = "POST /graphql"
	defaultPerPage = 30
	maxPerPage     = 100
	fakeRemaining  = 4999
)

// Request is one request a [Fake] answered.
type Request struct {
	// Route is the method and the path below the API root, "GET /user/42";
	// a GraphQL document is "POST /graphql" on either product.
	Route string
	// APIVersion is the request's X-GitHub-Api-Version, empty for none.
	APIVersion string
	// Query is the request's raw query.
	Query string
	// Body is the request's body, empty for none.
	Body string
	// Proto is the protocol the request arrived over, "HTTP/1.1".
	Proto string
	// Authorized reports that the request carried an Authorization header.
	Authorized bool
	// Upload reports a request to the upload origin, uploads.github.com or
	// GHES's /api/uploads, whose Route is the path below that origin.
	Upload bool
}

// User is the account a token authenticates as on a [Fake].
type User struct {
	// CreatedAt is the account's creation; zero answers null.
	CreatedAt time.Time
	Login     string
	Name      string
	Email     string
	// Scopes is the X-OAuth-Scopes header GET /user answers; nil sends none,
	// as GitHub does for a fine-grained token.
	Scopes []string
	ID     int64
}

// Repo is one repository a [Fake] serves. The user reaches every repository
// through GET /user/repos; Push is its push permission and Admin its
// administrator role, which includes push.
type Repo struct {
	Name          string
	Description   string
	DefaultBranch string
	Topics        []string
	UpdatedAt     time.Time
	Owner         forgeapi.Owner
	ID            int64
	Private       bool
	// Internal makes a Private repository one its enterprise's members
	// see, answered with visibility internal.
	Internal    bool
	Archived    bool
	Fork        bool
	Push        bool
	Admin       bool
	HasIssues   bool
	MergeCommit bool
	SquashMerge bool
	RebaseMerge bool
}

// Fake is a GitHub instance on an [httptest.Server]: github.com or GHES, by
// [forgeapi.Product]. It answers the base's owner and repository routes and
// those [Issues], [Releases], [Commits], [Actions], [Apps], [Security] and [Attestations] serve from the
// state a test sets, in GitHub's wire shapes and limit headers, refuses a
// write to an archived repository as GitHub does, and records each request.
// Its setters may be called while a client uses it.
type Fake struct {
	// Owners is the accounts the fake answers by login and by account id,
	// and the organizations' plans.
	Owners *Owners
	// Actions is the GitHub Actions state the fake serves.
	Actions *Actions
	// Apps is the GitHub App state the fake serves.
	Apps *Apps
	// Issues is the repositories' issue records the fake serves.
	Issues *Issues
	// Releases is the repositories' releases and tags the fake serves.
	Releases *Releases
	// Commits is the repositories' commits, statuses and check runs the
	// fake serves.
	Commits *Commits
	// Pulls is the repositories' pull requests the fake serves.
	Pulls *Pulls
	// Merge is the merge queues and stack reads the fake serves.
	Merge *Merge
	// Security is the repositories' security alerts the fake serves.
	Security *Security
	// Attestations is the signed statements about files the fake serves.
	Attestations *Attestations

	srv *httptest.Server
	// handler serves mux, the route table, behind the repository gate,
	// [Fake.inRepository].
	handler    http.Handler
	overrides  map[string]reply
	accounts   []forgeapi.Owner
	plans      map[string]string
	reset      time.Time
	user       *User
	own        forgeapi.Option
	web        string
	installed  string
	requests   []Request
	repos      []Repo
	served     []string
	mux        seam.Mux
	mu         sync.Mutex
	product    forgeapi.Product
	versions   int
	retired    int
	metaStatus int
	tls        bool
}

// The members GitHub's records share.
const (
	keyLogin           = "login"
	keyName            = "name"
	keyDate            = "date"
	keyID              = "id"
	keyType            = "type"
	keyWebURL          = "html_url"
	keyRateLimit       = "rateLimit"
	keyRepositoryOwner = "repositoryOwner"
	keyCreatedAt       = "created_at"
	keyVisibility      = "visibility"
	keyUpdatedAt       = "updated_at"
	keyFullName        = "full_name"
	keyDescription     = "description"
	keyPermissions     = "permissions"
	keyRepositories    = "repositories"
	keySHA             = "sha"
	keyState           = "state"
	keyURL             = "url"
	keyColor           = "color"
	keyRepository      = "repository"
	keyNumber          = "number"
	keyCommit          = "commit"
	keyTree            = "tree"
	keyDefault         = "default"
	keyDatabaseID      = "databaseId"
	keyTotalCount      = "totalCount"
	keyEndCursor       = "endCursor"
	keyNodes           = "nodes"
	keyCreatedDoc      = "createdAt"
	keyErrors          = "errors"
	keyNameWithOwner   = "nameWithOwner"
	keyBody            = "body"
	keyTitle           = "title"
	keyUser            = "user"
	keyAuthor          = "author"
	keyNodeID          = "node_id"
	keyTag             = "tag"
	keyObject          = "object"
	keyMessage         = "message"
	keyHasNextPage     = "hasNextPage"
	keyUpdatedDoc      = "updatedAt"
	keyPageInfo        = "pageInfo"
	keyPosition        = "position"
	keyBaseRefName     = "baseRefName"
	keyQueueEnabled    = "isMergeQueueEnabled"
	keyCost            = "cost"
	typeUser           = "User"
	valueOpen          = "open"
	valueClosed        = "closed"
	valuePublic        = "public"
	valueInternal      = "internal"
)

// defaultLabelColor is the colour the fake gives a label a write names
// without one.
const defaultLabelColor = "ededed"

// The refusals GitHub answers a write with: a repeated name, and any write
// to an archived repository, as recorded on github.com.
const (
	alreadyExists = `{"message":"Validation Failed","errors":[{"resource":"Label","code":"already_exists","field":"name"}],` +
		`"documentation_url":"https://docs.github.com/rest","status":"422"}`
	archivedBody = `{"message":"Repository was archived so is read-only.","documentation_url":"https://docs.github.com/rest","status":"403"}`
	// noObjectBody is the refusal of a git data write naming an id the
	// repository holds no object of.
	noObjectBody = `{"message":"Object does not exist","documentation_url":"https://docs.github.com/rest/git/refs#create-a-reference","status":"422"}`
	// integrationBody is the refusal of a write by an installation the
	// repository is not granted to.
	integrationBody = `{"message":"Resource not accessible by integration","documentation_url":"https://docs.github.com/rest","status":"403"}`
)

type reply struct {
	header http.Header
	body   string
	status int
}

// Owners is a [Fake]'s accounts and plans.
type Owners struct{ f *Fake }

// New is [NewServer] for a test, closed at t's end.
func New(t testing.TB, p forgeapi.Product) *Fake {
	t.Helper()
	return closedAtEnd(t)(NewServer(p))
}

// NewTLS is [NewTLSServer] for a test, closed at t's end.
func NewTLS(t testing.TB, p forgeapi.Product) *Fake {
	t.Helper()
	return closedAtEnd(t)(NewTLSServer(p))
}

// NewServer is a fake answering as product p, ProductGitHubCom or
// ProductGHES, over plaintext HTTP, until [Fake.Close]; another product is
// an error. It serves GET /versions with 2022-11-28 and 2026-03-10, and as
// GHES installed_version 3.20.0 on GET /meta.
func NewServer(p forgeapi.Product) (*Fake, error) { return newFake(p, false) }

// NewTLSServer is [NewServer] over HTTPS, HTTP/2 offered, under the server's
// own certificate, which [Fake.Connection] hands over, for a GitHub App
// source: one refuses a plaintext connection.
func NewTLSServer(p forgeapi.Product) (*Fake, error) { return newFake(p, true) }

// Close stops f's server and waits for the requests it is answering.
func (f *Fake) Close() { f.srv.Close() }

// closedAtEnd answers a constructor's fake, closed at t's end, or ends the
// test with the constructor's error.
func closedAtEnd(t testing.TB) func(*Fake, error) *Fake {
	return func(f *Fake, err error) *Fake {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(f.Close)
		return f
	}
}

func newFake(p forgeapi.Product, tls bool) (*Fake, error) {
	if p != forgeapi.ProductGitHubCom && p != forgeapi.ProductGHES {
		return nil, fmt.Errorf("githubtest: product %v, want ProductGitHubCom or ProductGHES", p)
	}
	f := &Fake{
		product:   p,
		overrides: map[string]reply{},
		plans:     map[string]string{},
		versions:  http.StatusOK,
		served:    []string{"2022-11-28", pinnedVersion},
		installed: "3.20.0",
		reset:     time.Unix(time.Now().Add(time.Hour).Unix(), 0).UTC(),
		web:       dotComWeb,
		own:       seam.FakeInstance(),
		tls:       tls,
	}
	f.Owners, f.Actions, f.Apps, f.Issues, f.Releases = &Owners{f: f}, &Actions{f: f}, &Apps{f: f}, &Issues{f: f}, &Releases{f: f}
	f.Commits, f.Pulls, f.Merge, f.Security = &Commits{f: f}, &Pulls{f: f}, &Merge{f: f}, &Security{f: f}
	f.Attestations = &Attestations{}
	f.routes()
	srv, err := serveOn(http.HandlerFunc(f.serve), tls)
	if err != nil {
		return nil, err
	}
	f.srv = srv
	if p == forgeapi.ProductGHES {
		f.web = f.srv.URL
	}
	return f, nil
}

// serveOn serves h on a loopback port of its own, over TLS with HTTP/2
// offered where tls is set. httptest's own constructors panic where no port
// can be had, which a binary's [NewServer] answers as an error instead.
func serveOn(h http.Handler, tls bool) (*httptest.Server, error) {
	l, err := new(net.ListenConfig).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("githubtest: listening on loopback: %w", err)
	}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: h, ReadHeaderTimeout: time.Minute}}
	if tls {
		s.EnableHTTP2 = true
		s.StartTLS()
	} else {
		s.Start()
	}
	return s, nil
}

// Client is a client on f, authenticating with tok through a
// [forgeapi.StaticSource], or anonymous where tok is empty, with no retry, on [Fake.Connection] and its options, opts
// applied last. It closes at t's end.
func (f *Fake) Client(t testing.TB, tok string, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	conn, reach := f.Connection()
	base := append([]forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, reach...)
	opts = append(base, opts...)
	if tok == "" {
		conn.Anonymous = true
	} else {
		src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(tok), opts...)
		if err != nil {
			t.Fatalf("githubtest: NewStaticSource: %v", err)
		}
		conn.Credential = src
	}
	c, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("githubtest: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// Connection is the connection reaching f, pinned to [forgeapi.FamilyGitHub]
// so Open sends nothing, and the options it needs, for a credential source
// or a client built outside [Fake.Client]; the caller sets its Credential or
// Anonymous. A GHES connection names the server's address, with its
// certificate as CABytes on a [NewTLS] fake; a github.com one names
// https://github.com, its wire sending every request to f. The options make
// f an instance of its own: no client or source of another fake in the
// process shares an account or a hold with one of f's.
func (f *Fake) Connection() (forgeapi.Connection, []forgeapi.Option) {
	scheme := "http"
	if f.tls {
		scheme = "https"
	}
	if f.product == forgeapi.ProductGitHubCom {
		return forgeapi.Connection{WebBaseURL: dotComWeb, Family: forgeapi.FamilyGitHub},
			[]forgeapi.Option{f.own, forgeapi.WithWireTransport(rerouted{scheme: scheme, host: f.srv.Listener.Addr().String(), rt: f.srv.Client().Transport})}
	}
	conn := forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitHub}
	if f.tls {
		conn.CABytes = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
		return conn, []forgeapi.Option{f.own, forgeapi.WithPrivateAddresses(true)}
	}
	return conn, []forgeapi.Option{
		f.own, forgeapi.WithWireTransport(f.srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
	}
}

// rerouted sends every request to the fake's server over scheme and answers
// as the address the client asked, so a client reads no redirect into the
// reroute.
type rerouted struct {
	rt     http.RoundTripper
	scheme string
	host   string
}

func (r rerouted) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	// Over plaintext the absolute target alone still names the https address
	// the client asked; HTTP/2 sends the path alone.
	out.URL.Opaque = req.URL.Scheme + "://" + req.URL.Host + cmp.Or(req.URL.EscapedPath(), "/")
	out.URL.Scheme, out.URL.Host, out.Host = r.scheme, r.host, req.URL.Host
	resp, err := r.rt.RoundTrip(out)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

// SetUser makes a copy of u the account every token authenticates as, and an
// owner GET /users/{owner} and GET /user/{account_id} answer.
func (f *Fake) SetUser(u *User) {
	held := *u
	held.Scopes = slices.Clone(u.Scopes)
	f.Owners.Add(forgeapi.Owner{ForgeID: held.ID, Login: held.Login, Kind: forgeapi.OwnerUser})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.user = &held
}

// AddRepo adds a copy of r, which GET /user/repos lists, GET /repos/{owner}/{repo} and
// GET /repositories/{id} answer, and the RepoOwned document lists under its
// owner. A private repository answers an anonymous request 404.
func (f *Fake) AddRepo(r *Repo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	held := *r
	held.Topics = slices.Clone(r.Topics)
	f.repos = append(f.repos, held)
}

// Repo is the repository named owner/name as the fake holds it now, false
// where it holds none.
func (f *Fake) Repo(owner, name string) (Repo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.repos, func(x Repo) bool { return x.Owner.Login == owner && x.Name == name })
	if i < 0 {
		return Repo{}, false
	}
	out := f.repos[i]
	out.Topics = slices.Clone(out.Topics)
	return out, true
}

// Add adds account owner. An organization is also one GET /user/orgs lists.
func (o *Owners) Add(owner forgeapi.Owner) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	o.f.accounts = append(o.f.accounts, owner)
}

// SetPlan sets organization org's plan name, which GET /orgs/{org} answers;
// "" answers no plan member, as GitHub answers anyone but the organization's
// owner.
func (o *Owners) SetPlan(org, plan string) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	o.f.plans[org] = plan
}

// SetVersions makes GET /versions answer status, with served as its body on
// a 200 and GitHub's error body otherwise. A pinned request for a version
// served lacks is answered 400 with no echo.
func (f *Fake) SetVersions(status int, served ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions, f.served = status, served
}

// SetRetiredPin makes every REST request carrying X-GitHub-Api-Version
// answer status, 400 (a version not yet served) or 410 (one past its support
// window), with no X-GitHub-Api-Version-Selected echo; 0 restores the echo.
func (f *Fake) SetRetiredPin(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retired = status
}

// SetInstalledVersion is the installed_version GHES answers on GET /meta.
func (f *Fake) SetInstalledVersion(v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = v
}

// SetMetaStatus makes GET /meta answer status with GitHub's error body, a
// 401 refusing the credential or a 5xx failing the read; 0 or 200 answers
// the record.
func (f *Fake) SetMetaStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metaStatus = status
}

// Answer makes route ("GET /user/42", below the API root) answer status,
// header and body, whatever the state holds, for a case no state produces. A
// header named in header, such as Retry-After or an x-ratelimit-* figure,
// replaces the fake's own; the fake's other headers stay.
func (f *Fake) Answer(route string, status int, header http.Header, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overrides[route] = reply{status: status, header: canonical(header), body: body}
}

// canonical is header with each name in its canonical form, so a name
// spelled in any case replaces the fake's own of that name.
func canonical(header http.Header) http.Header {
	out := make(http.Header, len(header))
	for name, values := range header {
		out[http.CanonicalHeaderKey(name)] = slices.Clone(values)
	}
	return out
}

// AnswerDocument makes every GraphQL document of operation name answer
// status and body, whatever the state holds, for a case no state produces.
func (f *Fake) AnswerDocument(name string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overrides[documentPrefix+name] = reply{status: status, body: body}
}

// documentPrefix keys an [Fake.AnswerDocument] reply beside the routes'.
const documentPrefix = "document "

// APIURL is the fake's REST API root, the server's address on github.com and
// its /api/v3 on GHES, for a request sent outside a client.
func (f *Fake) APIURL() string {
	if f.product == forgeapi.ProductGHES {
		return f.srv.URL + ghesREST
	}
	return f.srv.URL
}

// Requests is every request answered, in order.
func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// Sent is how many requests route was sent.
func (f *Fake) Sent(route string) int {
	n := 0
	for _, r := range f.Requests() {
		if r.Route == route {
			n++
		}
	}
	return n
}

// relative is r's route below the API root, or below the upload origin
// where upload reports it, false for a path outside both.
func (f *Fake) relative(r *http.Request) (route string, upload, ok bool) {
	p := r.URL.EscapedPath()
	if f.product == forgeapi.ProductGitHubCom {
		return r.Method + " " + p, r.Host == dotComUploads, true
	}
	if p == ghesDocument {
		return r.Method + " /graphql", false, true
	}
	for _, root := range []string{ghesREST, ghesUploads} {
		if len(p) > len(root) && p[:len(root)] == root && p[len(root)] == '/' {
			return r.Method + " " + p[len(root):], root == ghesUploads, true
		}
	}
	return "", false, false
}

// uploadRoot is the origin a release's upload_url names: uploads.github.com
// on github.com, the appliance's /api/uploads on GHES
// (https://docs.github.com/en/rest/releases/assets#upload-a-release-asset).
func (f *Fake) uploadRoot() string {
	if f.product == forgeapi.ProductGitHubCom {
		return "https://" + dotComUploads
	}
	return f.srv.URL + ghesUploads
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	route, upload, ok := f.relative(r)
	pinned := r.Header.Get(versionHeader)
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(&replayed{body: body})
	f.mu.Lock()
	f.requests = append(f.requests, Request{
		Route: route, APIVersion: pinned, Query: r.URL.RawQuery, Body: string(body),
		Proto: r.Proto, Authorized: r.Header.Get("Authorization") != "", Upload: upload,
	})
	over, overridden := f.overrides[route]
	retired, served := f.retired, slices.Clone(f.served)
	f.mu.Unlock()
	pool := "core"
	if route == documentRoute {
		pool = "graphql"
	}
	h := w.Header()
	maps.Copy(h, header(pool, fakeRemaining, f.reset, 0))
	h.Set("X-Github-Request-Id", "FAKE:REQUEST:ID")
	h.Set("Content-Type", "application/json; charset=utf-8")
	if pinned != "" && route != documentRoute {
		switch {
		case retired != 0:
			raw(w, retired, `{"message":"The requested API version is not supported.","documentation_url":"https://docs.github.com/rest/about-the-rest-api/api-versions"}`)
			return
		case !slices.Contains(served, pinned):
			raw(w, http.StatusBadRequest, `{"message":"Unsupported 'X-GitHub-Api-Version' header.","documentation_url":"https://docs.github.com/rest/about-the-rest-api/api-versions"}`)
			return
		}
		h.Set(selectedHeader, pinned)
	}
	if overridden {
		maps.Copy(h, over.header)
		raw(w, over.status, over.body)
		return
	}
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	escaped := route[len(r.Method)+1:]
	if upload {
		escaped = uploadPrefix + escaped
	}
	in, ok := seam.Routed(r, escaped)
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	f.handler.ServeHTTP(w, in)
}

// replayed is a request body read once for the record and again by its
// route, written out because this package imports no bytes, which
// internal/limits' TestOneSecondaryMatch holds.
type replayed struct{ body []byte }

func (r *replayed) Read(p []byte) (int, error) {
	if len(r.body) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.body)
	r.body = r.body[n:]
	return n, nil
}

func (f *Fake) routes() {
	m := &f.mux
	m.HandleFunc("GET /meta", f.meta)
	m.HandleFunc("GET /versions", f.versionSet)
	m.HandleFunc("GET /user", authed(f.whoami))
	m.HandleFunc("GET /user/{account_id}", f.accountByID)
	m.HandleFunc("GET /users/{owner}", f.ownerByLogin)
	m.HandleFunc("GET /orgs/{org}", f.org)
	m.HandleFunc("GET /repos/{owner}/{repo}", withRepo(f.repoByPath))
	m.HandleFunc("GET /repositories/{id}", f.repoByID)
	m.HandleFunc("GET /user/repos", authed(f.userRepos))
	m.HandleFunc("GET /user/orgs", authed(f.userOrgs))
	m.HandleFunc(documentRoute, authed(f.document))
	f.Actions.routes(m)
	f.Apps.routes(m)
	f.Issues.routes(m)
	f.Releases.routes(m)
	f.Commits.routes(m)
	f.Pulls.restRoutes(m)
	f.Security.routes(m)
	f.Attestations.routes(m)
	m.HandleFunc("PATCH /repos/{owner}/{repo}", authed(f.editRepo))
	m.HandleFunc("PUT /repos/{owner}/{repo}/topics", writing(f.replaceTopics))
	m.Miss(func(w http.ResponseWriter, _ *http.Request) { raw(w, http.StatusNotFound, notFoundBody) })
	gate := f.inRepository(m)
	served := http.NewServeMux()
	for _, root := range []string{repoRoot, uploadPrefix + repoRoot} {
		served.Handle(root, gate)
		served.Handle(root+"/", gate)
	}
	served.Handle("/", m)
	f.handler = served
}

// repoRoot is the path every repository route starts with.
const repoRoot = "/repos/{owner}/{repo}"

// repoKey is the request context key under which [Fake.inRepository]
// hands a route its repository.
type repoKey struct{}

// inRepository serves next every request on a repository, the repository
// itself and every route below it: 404 where the fake holds none of that
// name or the caller may not read it, as GitHub answers a missing
// repository and one the caller cannot see alike; 403 for a write by an
// installation whose grant does not hold it, which GitHub answers "Resource
// not accessible by integration"; else next, with the repository in the
// request's context for [withRepo] and the path naming it as the fake
// holds it, since GitHub reads owner and repository names in any case.
func (f *Fake) inRepository(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		repo, ok := f.repoNamed(r)
		if !ok {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		if c := f.callerOf(r); c.installation && r.Method != http.MethodGet && r.Method != http.MethodHead && !f.Apps.holds(c.grant, repo.ID) {
			raw(w, http.StatusForbidden, integrationBody)
			return
		}
		in := r.WithContext(context.WithValue(r.Context(), repoKey{}, repo))
		if r.PathValue("owner") != repo.Owner.Login || r.PathValue("repo") != repo.Name {
			at := 2
			if len(r.Pattern) > len(uploadPrefix) && r.Pattern[:len(uploadPrefix)] == uploadPrefix {
				at = 3
			}
			u := *r.URL
			in.URL = &u
			in.URL.Path = renamed(r.URL.Path, at, &repo)
			if r.URL.RawPath != "" {
				in.URL.RawPath = renamed(r.URL.RawPath, at, &repo)
			}
		}
		next.ServeHTTP(w, in)
	})
}

// renamed is path with its segments at and at+1, counted from the empty one
// before its leading slash, replaced by repo's owner and name.
func renamed(path string, at int, repo *Repo) string {
	var cuts []int
	for i := range len(path) {
		if path[i] == '/' {
			cuts = append(cuts, i)
		}
	}
	end := len(path)
	if at+1 < len(cuts) {
		end = cuts[at+1]
	}
	return path[:cuts[at-1]+1] + repo.Owner.Login + "/" + repo.Name + path[end:]
}

// withRepo hands next the repository [Fake.inRepository] admitted.
func withRepo(next func(http.ResponseWriter, *http.Request, *Repo)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		repo := admitted(r)
		next(w, r, &repo)
	}
}

// admitted is the repository [Fake.inRepository] admitted r on.
func admitted(r *http.Request) Repo {
	repo, _ := r.Context().Value(repoKey{}).(Repo)
	return repo
}

// writing is [authed] for a write to the route's repository, which an
// archived repository refuses 403 with GitHub's archived body.
func writing(next http.HandlerFunc) http.HandlerFunc {
	return authed(withRepo(func(w http.ResponseWriter, r *http.Request, repo *Repo) {
		if repo.Archived {
			raw(w, http.StatusForbidden, archivedBody)
			return
		}
		next(w, r)
	}))
}

// caller is who a request acts as: nobody without a token, the fake's user
// under a token the fake did not mint, or an installation under a token it
// minted, with that token's grant.
type caller struct {
	grant        grant
	token        bool
	installation bool
}

func (f *Fake) callerOf(r *http.Request) caller {
	auth := r.Header.Get("Authorization")
	if tok, _ := tokenOf(auth); tok == "" {
		return caller{}
	}
	g, ok := f.Apps.grantOf(auth)
	return caller{grant: g, token: true, installation: ok}
}

// reads reports whether c may read repo: a public one anyone, a private one
// the fake's user, or an installation whose grant holds it.
func (f *Fake) reads(c caller, repo *Repo) bool {
	return !repo.Private || c.token && (!c.installation || f.Apps.holds(c.grant, repo.ID))
}

// pushes reports whether c has push access to repo: the fake's user where
// the fake holds the repository's Push or Admin, or an installation whose
// grant holds it with contents write.
func (f *Fake) pushes(c caller, repo *Repo) bool {
	if c.installation {
		return f.Apps.holds(c.grant, repo.ID) && c.grant.permissions["contents"] == levelWrite
	}
	return c.token && (repo.Push || repo.Admin)
}

// now is the instant a write stamps, whole seconds as GitHub answers them.
func (*Fake) now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// login and userID are the account a write is made as: the fake's user, or
// none before [Fake.SetUser].
func (f *Fake) login() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user == nil {
		return ""
	}
	return f.user.Login
}

func (f *Fake) userID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user == nil {
		return 0
	}
	return f.user.ID
}

// authed answers a request carrying no credential ([tokenOf]) 401, as GitHub
// answers a route only a signed-in account reads.
func authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tok, _ := tokenOf(r.Header.Get("Authorization")); tok == "" {
			raw(w, http.StatusUnauthorized, `{"message":"Requires authentication","documentation_url":"https://docs.github.com/rest","status":"401"}`)
			return
		}
		next(w, r)
	}
}

func raw(w http.ResponseWriter, status int, body string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func send(w http.ResponseWriter, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		raw(w, http.StatusInternalServerError, `{"message":"`+err.Error()+`"}`)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// errorBody is GitHub's REST error body for status.
func errorBody(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return unauthorizedBody
	case http.StatusNotFound:
		return notFoundBody
	}
	return `{"message":"` + http.StatusText(status) + `","documentation_url":"https://docs.github.com/rest","status":"` + strconv.Itoa(status) + `"}`
}

func (f *Fake) meta(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	status, installed := f.metaStatus, f.installed
	f.mu.Unlock()
	if status != 0 && status != http.StatusOK {
		raw(w, status, errorBody(status))
		return
	}
	rec := map[string]any{"verifiable_password_authentication": false}
	if f.product == forgeapi.ProductGHES {
		rec["installed_version"] = installed
	}
	if inbound := f.Actions.inboundRecord(); inbound != nil {
		rec["domains"] = map[string]any{"actions_inbound": inbound}
	}
	send(w, rec)
}

func (f *Fake) versionSet(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	status, served := f.versions, slices.Clone(f.served)
	f.mu.Unlock()
	if status != http.StatusOK {
		raw(w, status, errorBody(status))
		return
	}
	if served == nil {
		served = []string{}
	}
	send(w, served)
}

func (f *Fake) whoami(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	u := f.user
	f.mu.Unlock()
	if u == nil {
		raw(w, http.StatusUnauthorized, unauthorizedBody)
		return
	}
	if u.Scopes != nil {
		var scopes []byte
		for i, s := range u.Scopes {
			if i > 0 {
				scopes = append(scopes, ", "...)
			}
			scopes = append(scopes, s...)
		}
		w.Header().Set("X-OAuth-Scopes", string(scopes))
	}
	send(w, map[string]any{
		keyLogin: u.Login, keyID: u.ID, keyName: u.Name, "email": u.Email,
		keyType: typeUser, keyWebURL: f.web + "/" + u.Login, keyCreatedAt: stamp(u.CreatedAt),
	})
}

// account is the owner f holds matching match.
func (f *Fake) account(match func(*forgeapi.Owner) bool) (forgeapi.Owner, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.accounts {
		if match(&f.accounts[i]) {
			return f.accounts[i], true
		}
	}
	return forgeapi.Owner{}, false
}

func (f *Fake) ownerURL(o *forgeapi.Owner) string {
	if o.WebURL != "" {
		return o.WebURL
	}
	return f.web + "/" + o.Login
}

func typeOf(k forgeapi.OwnerKind) string {
	if k == forgeapi.OwnerOrg {
		return "Organization"
	}
	return "User"
}

func (f *Fake) ownerRecord(o *forgeapi.Owner) map[string]any {
	return map[string]any{keyLogin: o.Login, keyID: o.ForgeID, keyType: typeOf(o.Kind), keyWebURL: f.ownerURL(o)}
}

func (f *Fake) accountByID(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("account_id"), 10, 64)
	o, ok := f.account(func(o *forgeapi.Owner) bool { return err == nil && o.ForgeID == id })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, f.ownerRecord(&o))
}

func (f *Fake) ownerByLogin(w http.ResponseWriter, r *http.Request) {
	login := r.PathValue("owner")
	o, ok := f.account(func(o *forgeapi.Owner) bool { return hasLogin(o, login) })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, f.ownerRecord(&o))
}

func (f *Fake) org(w http.ResponseWriter, r *http.Request) {
	login := r.PathValue("org")
	o, ok := f.account(func(o *forgeapi.Owner) bool { return hasLogin(o, login) && o.Kind == forgeapi.OwnerOrg })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	rec := map[string]any{keyLogin: o.Login, keyID: o.ForgeID, keyWebURL: f.ownerURL(&o)}
	f.mu.Lock()
	plan := f.plans[o.Login]
	f.mu.Unlock()
	if plan != "" {
		rec["plan"] = map[string]any{keyName: plan}
	}
	send(w, rec)
}

// repo is the repository f holds matching match, and whether r's caller
// may read it ([Fake.reads]).
func (f *Fake) repo(r *http.Request, match func(*Repo) bool) (Repo, bool) {
	f.mu.Lock()
	i := slices.IndexFunc(f.repos, func(x Repo) bool { return match(&x) })
	var found Repo
	if i >= 0 {
		found = f.repos[i]
	}
	f.mu.Unlock()
	if i < 0 {
		return Repo{}, false
	}
	readable := f.reads(f.callerOf(r), &found)
	return found, readable
}

// repoRecord is GitHub's repository record; a listing row omits the merge
// flags, as GitHub's minimal repository representation does.
func (f *Fake) repoRecord(r *Repo, full bool) map[string]any {
	page := f.web + "/" + r.Owner.Login + "/" + r.Name
	rec := map[string]any{
		keyID: r.ID, keyName: r.Name, keyFullName: r.Owner.Login + "/" + r.Name,
		"owner":        f.ownerRecord(&r.Owner),
		keyDescription: r.Description, keyWebURL: page, "clone_url": page + ".git",
		keyUpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339), keyCreatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
		"pushed_at": r.UpdatedAt.UTC().Format(time.RFC3339), keyVisibility: visibilityOf(r),
		"topics": append([]string{}, r.Topics...), "is_template": false, "mirror_url": nil,
		valuePrivate: r.Private, "archived": r.Archived, "fork": r.Fork,
		"default_branch": r.DefaultBranch, "has_issues": r.HasIssues,
		keyPermissions: map[string]any{"admin": r.Admin, "push": r.Push || r.Admin, "pull": true},
	}
	if full {
		rec["allow_merge_commit"], rec["allow_squash_merge"], rec["allow_rebase_merge"] = r.MergeCommit, r.SquashMerge, r.RebaseMerge
	}
	return rec
}

// repoNamed is the repository the route's owner and repo name in any case
// that r may read, by [Fake.repo]'s rule.
func (f *Fake) repoNamed(r *http.Request) (Repo, bool) {
	full := r.PathValue("owner") + "/" + r.PathValue("repo")
	return f.repo(r, func(x *Repo) bool { return named(x, full) })
}

// named reports whether full names x, "owner/name" in any case, as GitHub
// reads account and repository names.
func named(x *Repo, full string) bool {
	return seam.FoldASCII(x.Owner.Login+"/"+x.Name) == seam.FoldASCII(full)
}

// hasLogin reports whether name is o's login in any case.
func hasLogin(o *forgeapi.Owner, name string) bool {
	return seam.FoldASCII(o.Login) == seam.FoldASCII(name)
}

func (f *Fake) repoByPath(w http.ResponseWriter, _ *http.Request, repo *Repo) {
	send(w, f.repoRecord(repo, true))
}

func (f *Fake) repoByID(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	repo, ok := f.repo(r, func(x *Repo) bool { return err == nil && x.ID == id })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, f.repoRecord(&repo, true))
}

// paged is rows' page under r's page and per_page, with a Link header naming
// the next page where one follows.
func paged[T any](w http.ResponseWriter, r *http.Request, rows []T) []T {
	return pagedUpTo(w, r, rows, maxPerPage)
}

// pagedUpTo is [paged] on a route serving at most most rows a page.
func pagedUpTo[T any](w http.ResponseWriter, r *http.Request, rows []T, most int) []T {
	q := r.URL.Query()
	page, size := pageOf(q)
	size = min(size, most)
	start, end := seam.Page{Number: page, Size: size}.In(len(rows))
	if end < len(rows) {
		q.Set("page", strconv.Itoa(page+1))
		w.Header().Set("Link", seam.NextLink(r, q))
	}
	return rows[start:end]
}

// pageOf is the page and page size q asks for, GitHub's defaults where it names
// none.
func pageOf(q url.Values) (page, size int) {
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	size, err = strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = defaultPerPage
	}
	return page, size
}

// pageStart is how many rows stand before the page r asks for.
func pageStart(r *http.Request) int {
	page, size := pageOf(r.URL.Query())
	return (page - 1) * min(size, maxPerPage)
}

// userRepos answers the repositories the caller may read ([Fake.reads]),
// 403 to an installation token, which GitHub refuses this user route
// "Resource not accessible by integration".
func (f *Fake) userRepos(w http.ResponseWriter, r *http.Request) {
	c := f.callerOf(r)
	if c.installation {
		raw(w, http.StatusForbidden, integrationBody)
		return
	}
	visibility := r.URL.Query().Get(keyVisibility)
	f.mu.Lock()
	held := slices.Clone(f.repos)
	f.mu.Unlock()
	var rows []map[string]any
	for i := range held {
		if visibility == valuePrivate && !held[i].Private || visibility == valuePublic && held[i].Private || !f.reads(c, &held[i]) {
			continue
		}
		rows = append(rows, f.repoRecord(&held[i], false))
	}
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

func (f *Fake) userOrgs(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	var rows []map[string]any
	for i := range f.accounts {
		if f.accounts[i].Kind == forgeapi.OwnerOrg {
			rows = append(rows, map[string]any{keyLogin: f.accounts[i].Login, keyID: f.accounts[i].ForgeID})
		}
	}
	f.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// docRequest is the part of a GraphQL request the fake reads.
type docRequest struct {
	Variables     map[string]json.RawMessage `json:"variables"`
	OperationName string                     `json:"operationName"`
}

// docVariables is every variable the documents the fake answers take.
type docVariables struct {
	After   *string  `json:"after"`
	Branch  *string  `json:"branch"`
	Privacy *string  `json:"privacy"`
	Owner   string   `json:"owner"`
	Name    string   `json:"name"`
	Ref     string   `json:"ref"`
	Query   string   `json:"q"`
	ID      string   `json:"id"`
	Head    string   `json:"head"`
	Method  string   `json:"method"`
	States  []string `json:"states"`
	// aliases are a repeated document's n0, n1 and on, in order.
	aliases []int
	// caller is who the document's request acts as.
	caller     caller
	First      int  `json:"first"`
	Number     int  `json:"number"`
	MergeState bool `json:"mergeState"`
	Jump       bool `json:"jump"`
	// IncludeStack is a mutation's stack switch, the variable "stack".
	IncludeStack bool `json:"stack"`
	Reviews      bool `json:"reviews"`
	LastWords    bool `json:"lastWords"`
	// stack is whether the document selects the stack entry, which only
	// github.com's schema defines.
	stack bool
}

// variables is a document's variables as the fake reads them.
func variables(raw map[string]json.RawMessage) (docVariables, error) {
	var v docVariables
	whole, err := json.Marshal(raw)
	if err == nil {
		err = json.Unmarshal(whole, &v)
	}
	for i := 0; err == nil; i++ {
		n, ok := raw["n"+strconv.Itoa(i)]
		if !ok {
			break
		}
		var number int
		err = json.Unmarshal(n, &number)
		v.aliases = append(v.aliases, number)
	}
	return v, err
}

// enterpriseDocuments are the documents GHES is sent, without the stack
// entry its schema lacks.
var enterpriseDocuments = map[string]bool{
	"PRListEnterprise": true, "PRReadEnterprise": true, "PRMineEnterprise": true, "MergeTargetEnterprise": true,
	"QueueTargetsEnterprise": true, "QueueTargetEnterprise": true, "QueueActionEnterprise": true, "QueueStateEnterprise": true,
}

// typename is the GraphQL member naming an object's type.
const typename = "__typename"

// document answers the documents the base sends: RepoOwned, RepoLabels,
// CommitRollup, IssueMine, MergeState, PRList, PRRead, PRMine and MergeTarget in either
// edition, each cursor an offset into the rows, and the pull request mutations;
// and github/merge's queue and stack documents.
func (f *Fake) document(w http.ResponseWriter, r *http.Request) {
	req, err := readDocument(r)
	req.Variables.caller = f.callerOf(r)
	if err != nil {
		send(w, map[string]any{keyErrors: []any{map[string]any{keyMessage: "the request is no GraphQL document"}}})
		return
	}
	f.mu.Lock()
	over, overridden := f.overrides[documentPrefix+req.OperationName]
	f.mu.Unlock()
	if overridden {
		raw(w, over.status, over.body)
		return
	}
	if f.Merge.document(w, req.OperationName, &req.Variables) || f.Pulls.document(w, req.OperationName, &req.Variables) {
		return
	}
	switch req.OperationName {
	case "RepoOwned":
		f.repoOwned(w, &req.Variables)
	case "RepoLabels":
		f.repoLabels(w, &req.Variables)
	case "CommitRollup":
		f.rollup(w, &req.Variables)
	case "IssueMine":
		f.issueSearch(w, &req.Variables)
	default:
		send(w, map[string]any{keyErrors: []any{map[string]any{keyMessage: "the fake serves RepoOwned, RepoLabels, CommitRollup, IssueMine, the pull request reads, MergeTarget, the pull request mutations and the merge queue documents alone"}}})
	}
}

// docCall is a document request's operation name and variables.
type docCall struct {
	OperationName string
	Variables     docVariables
}

// readDocument is r's document call.
func readDocument(r *http.Request) (docCall, error) {
	var doc docRequest
	var req docCall
	err := json.NewDecoder(r.Body).Decode(&doc)
	if err == nil {
		req.OperationName = doc.OperationName
		req.Variables, err = variables(doc.Variables)
	}
	req.Variables.stack = !enterpriseDocuments[req.OperationName]
	return req, err
}

// rateLimit is the rate-limit block the documents select, first nodes
// asked for.
func (f *Fake) rateLimit(first int) map[string]any {
	return map[string]any{keyCost: 1, "limit": poolLimit, "nodeCount": first, "remaining": fakeRemaining, "resetAt": f.reset.Format(time.RFC3339), "used": 1}
}

// sendDocument answers data under the rate-limit block the documents select.
func (f *Fake) sendDocument(w http.ResponseWriter, first int, data map[string]any) {
	data[keyRateLimit] = f.rateLimit(first)
	send(w, map[string]any{keyDocData: data})
}

// sendDocumentErrors answers data under the rate-limit block, beside errs
// where there are any.
func (f *Fake) sendDocumentErrors(w http.ResponseWriter, first int, data map[string]any, errs []any) {
	if len(errs) == 0 {
		f.sendDocument(w, first, data)
		return
	}
	data[keyRateLimit] = f.rateLimit(first)
	send(w, map[string]any{keyDocData: data, keyErrors: errs})
}

// searchWindow is how many results a search serves, however many it counts.
const searchWindow = 1000

// window is the offsets v's first and after select from n rows.
func window(v *docVariables, n int) (start, end int) {
	after := 0
	if v.After != nil {
		after, _ = strconv.Atoi(*v.After)
	}
	return seam.Span{Skip: after, Take: v.First}.In(n)
}

// heldRepo is the repository named owner/name in any case the fake holds.
func (f *Fake) heldRepo(fullName string) (Repo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.repos, func(x Repo) bool { return named(&x, fullName) })
	if i < 0 {
		return Repo{}, false
	}
	return f.repos[i], true
}

// docRepo is the one resolver of a document's repository: every document
// reads its state and answers its name by the held key it returns.
func (f *Fake) docRepo(v *docVariables, full string) (Repo, string, bool) {
	found, ok := f.heldRepo(full)
	if !ok || !f.reads(v.caller, &found) {
		return Repo{}, "", false
	}
	return found, found.Owner.Login + "/" + found.Name, true
}

// unresolved answers GitHub's NOT_FOUND for the repository v names as
// sent, which resolves to none, first nodes asked.
func (f *Fake) unresolved(w http.ResponseWriter, first int, v *docVariables) {
	f.sendDocumentError(w, first, keyRepository, "Could not resolve to a Repository with the name '"+v.Owner+"/"+v.Name+"'.")
}

// readable is every repository c may read, by its owner/name: a search
// answers rows from these alone.
func (f *Fake) readable(c caller) map[string]Repo {
	f.mu.Lock()
	held := slices.Clone(f.repos)
	f.mu.Unlock()
	out := map[string]Repo{}
	for i := range held {
		if f.reads(c, &held[i]) {
			out[held[i].Owner.Login+"/"+held[i].Name] = held[i]
		}
	}
	return out
}

// repoOwned answers the RepoOwned document: the owner's repositories that
// v's caller may read ([Fake.reads]), as GitHub lists no other.
func (f *Fake) repoOwned(w http.ResponseWriter, v *docVariables) {
	o, ok := f.account(func(o *forgeapi.Owner) bool { return hasLogin(o, v.Owner) })
	if !ok {
		f.sendDocumentError(w, v.First, keyRepositoryOwner, "Could not resolve to a RepositoryOwner with the login of '"+v.Owner+"'.")
		return
	}
	f.mu.Lock()
	held := slices.Clone(f.repos)
	f.mu.Unlock()
	var nodes []map[string]any
	for i := range held {
		x := &held[i]
		if x.Owner.Login != o.Login || v.Privacy != nil && (*v.Privacy == "PRIVATE") != x.Private || !f.reads(v.caller, x) {
			continue
		}
		nodes = append(nodes, f.node(x))
	}
	start, end := window(v, len(nodes))
	f.sendDocument(w, v.First, map[string]any{
		keyRepositoryOwner: map[string]any{
			typename: typeOf(o.Kind), keyLogin: o.Login, keyURL: f.ownerURL(&o), keyDatabaseID: o.ForgeID,
			keyRepositories: map[string]any{
				keyPageInfo: map[string]any{keyHasNextPage: end < len(nodes), keyEndCursor: strconv.Itoa(end)},
				keyNodes:    append([]map[string]any{}, nodes[start:end]...),
			},
		},
	})
}

// sendDocumentError answers NOT_FOUND on field beside the rate-limit block,
// as the owner document's miss is recorded.
func (f *Fake) sendDocumentError(w http.ResponseWriter, first int, field, message string) {
	send(w, map[string]any{
		keyDocData: map[string]any{
			keyRateLimit: f.rateLimit(first),
			field:        nil,
		},
		keyErrors: []any{map[string]any{keyType: typeNotFound, keyPath: []string{field}, keyMessage: message}},
	})
}

// repoLabels answers the RepoLabels document: a page of the repository's
// labels with their times.
func (f *Fake) repoLabels(w http.ResponseWriter, v *docVariables) {
	r, repo, ok := f.docRepo(v, v.Owner+"/"+v.Name)
	if !ok {
		f.unresolved(w, v.First, v)
		return
	}
	held := f.Issues.Labels(repo)
	start, end := window(v, len(held))
	nodes := make([]map[string]any, 0, end-start)
	for _, l := range held[start:end] {
		nodes = append(nodes, map[string]any{
			keyName: l.Name, keyColor: l.Color, keyDescription: l.Description, "isDefault": l.Default,
			keyCreatedDoc: stamp(l.CreatedAt), keyUpdatedDoc: stamp(l.UpdatedAt),
		})
	}
	f.sendDocument(w, v.First, map[string]any{keyRepository: map[string]any{
		keyDatabaseID: r.ID, keyNameWithOwner: repo,
		keyLabels: map[string]any{
			keyTotalCount: len(held), keyNodes: nodes,
			keyPageInfo: map[string]any{keyHasNextPage: end < len(held), keyEndCursor: strconv.Itoa(end)},
		},
	}})
}

func (f *Fake) node(x *Repo) map[string]any {
	permission := "READ"
	switch {
	case x.Admin:
		permission = "ADMIN"
	case x.Push:
		permission = "WRITE"
	}
	var branch any
	if x.DefaultBranch != "" {
		branch = map[string]any{keyName: x.DefaultBranch}
	}
	held := seam.First(x.Topics, topicsWindow)
	topics := make([]map[string]any, 0, len(held))
	for _, t := range held {
		topics = append(topics, map[string]any{"topic": map[string]any{keyName: t}})
	}
	return map[string]any{
		keyDatabaseID: x.ID, keyNameWithOwner: x.Owner.Login + "/" + x.Name, "description": x.Description,
		"url": f.web + "/" + x.Owner.Login + "/" + x.Name, keyVisibility: upper(visibilityOf(x)), "isArchived": x.Archived,
		"isFork": x.Fork, "isTemplate": false, "isMirror": false, "isEmpty": false, "parent": nil,
		keyCreatedDoc: x.UpdatedAt.UTC().Format(time.RFC3339), keyUpdatedDoc: x.UpdatedAt.UTC().Format(time.RFC3339),
		"pushedAt": x.UpdatedAt.UTC().Format(time.RFC3339), "archivedAt": nil,
		"repositoryTopics": map[string]any{keyNodes: topics}, "defaultBranchRef": branch,
		"hasIssuesEnabled": x.HasIssues, "viewerPermission": permission,
		keyMergeAllowed: x.MergeCommit, keySquashAllowed: x.SquashMerge, keyRebaseAllowed: x.RebaseMerge,
	}
}

// visibilityOf is the REST visibility of r.
func visibilityOf(r *Repo) string {
	switch {
	case r.Internal:
		return valueInternal
	case r.Private:
		return valuePrivate
	}
	return valuePublic
}

// editRepo writes the fields the body names, an archived repository
// refusing every edit but its unarchive, internal taken on GHES alone
// (https://docs.github.com/en/rest/repos/repos#update-a-repository).
func (f *Fake) editRepo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Description   *string `json:"description"`
		Visibility    *string `json:"visibility"`
		DefaultBranch *string `json:"default_branch"`
		Archived      *bool   `json:"archived"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	visibilities := []string{valuePublic, valuePrivate}
	if f.product == forgeapi.ProductGHES {
		visibilities = append(visibilities, valueInternal)
	}
	if body.Visibility != nil && !slices.Contains(visibilities, *body.Visibility) {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.repos, func(x Repo) bool { return x.Owner.Login == r.PathValue("owner") && x.Name == r.PathValue("repo") })
	if i < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	x := &f.repos[i]
	if x.Archived && (body.Archived == nil || *body.Archived) {
		raw(w, http.StatusForbidden, archivedBody)
		return
	}
	if body.Description != nil {
		x.Description = *body.Description
	}
	if body.Visibility != nil {
		x.Private, x.Internal = *body.Visibility != valuePublic, *body.Visibility == valueInternal
	}
	if body.DefaultBranch != nil {
		x.DefaultBranch = *body.DefaultBranch
	}
	if body.Archived != nil {
		x.Archived = *body.Archived
	}
	x.UpdatedAt = f.now()
	send(w, f.repoRecord(x, true))
}

// replaceTopics makes the body's names the repository's topics, lower
// case as GitHub saves them, and answers them
// (https://docs.github.com/en/rest/repos/repos#replace-all-repository-topics).
func (f *Fake) replaceTopics(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Names []string `json:"names"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Names == nil {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	names := make([]string, 0, len(body.Names))
	for _, n := range body.Names {
		names = append(names, lower(n))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.repos, func(x Repo) bool { return x.Owner.Login == r.PathValue("owner") && x.Name == r.PathValue("repo") })
	if i < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	f.repos[i].Topics = names
	send(w, map[string]any{"names": names})
}

// lower is s with its ASCII letters lower case.
func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c - 'A' + 'a'
		}
	}
	return string(b)
}
