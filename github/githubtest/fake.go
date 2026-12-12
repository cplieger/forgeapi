package githubtest

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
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
	ghesREST       = "/api/v3"
	ghesDocument   = "/api/graphql"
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
// through GET /user/repos; Push is its push permission.
type Repo struct {
	Name          string
	Description   string
	DefaultBranch string
	UpdatedAt     time.Time
	Owner         forgeapi.Owner
	ID            int64
	Private       bool
	Archived      bool
	Fork          bool
	Push          bool
	HasIssues     bool
	MergeCommit   bool
	SquashMerge   bool
	RebaseMerge   bool
}

// Fake is a GitHub instance on an [httptest.Server]: github.com or GHES, by
// [forgeapi.Product], answering the base's reads (Whoami, ResolveOwner,
// ReadRepo, ListRepos, ListOwners), the issue routes [Issues] serves, the
// release and tag routes [Releases] serves, the Actions routes [Actions]
// serves and the App routes [Apps] serves from the state a test sets, in
// GitHub's wire shapes and limit headers, and recording each request. Its
// setters may be called while a client uses it.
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

	srv        *httptest.Server
	mux        *http.ServeMux
	overrides  map[string]reply
	accounts   []forgeapi.Owner
	plans      map[string]string
	reset      time.Time
	user       *User
	web        string
	installed  string
	requests   []Request
	repos      []Repo
	served     []string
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
	typeUser           = "User"
)

type reply struct {
	body   string
	status int
}

// Owners is a [Fake]'s accounts and plans.
type Owners struct{ f *Fake }

// New is a fake answering as product p, ProductGitHubCom or ProductGHES, over
// plaintext HTTP. It serves GET /versions with 2022-11-28 and 2026-03-10,
// and as GHES installed_version 3.20.0 on GET /meta.
func New(t testing.TB, p forgeapi.Product) *Fake {
	t.Helper()
	return newFake(t, p, false)
}

// NewTLS is [New] served over HTTPS, HTTP/2 offered, under the server's own
// certificate, which [Fake.Connection] hands over, for a GitHub App source:
// one refuses a plaintext connection.
func NewTLS(t testing.TB, p forgeapi.Product) *Fake {
	t.Helper()
	return newFake(t, p, true)
}

func newFake(t testing.TB, p forgeapi.Product, tls bool) *Fake {
	t.Helper()
	if p != forgeapi.ProductGitHubCom && p != forgeapi.ProductGHES {
		t.Fatalf("githubtest.New(%v): want ProductGitHubCom or ProductGHES", p)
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
		tls:       tls,
	}
	f.Owners, f.Actions, f.Apps, f.Issues, f.Releases = &Owners{f: f}, &Actions{f: f}, &Apps{f: f}, &Issues{f: f}, &Releases{f: f}
	f.routes()
	if tls {
		f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
		f.srv.EnableHTTP2 = true
		f.srv.StartTLS()
	} else {
		f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	}
	t.Cleanup(f.srv.Close)
	if p == forgeapi.ProductGHES {
		f.web = f.srv.URL
	}
	return f
}

// Client is a client on f, authenticating with tok, or anonymous where tok
// is empty, with no retry, on [Fake.Connection] and its options, opts
// applied last. It closes at t's end.
func (f *Fake) Client(t testing.TB, tok string, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	conn, reach := f.Connection()
	base := append([]forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, reach...)
	if tok == "" {
		conn.Anonymous = true
	} else {
		conn.Credential = token(tok)
	}
	c, err := forgeapi.Open(t.Context(), conn, append(base, opts...)...)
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
// https://github.com, its wire sending every request to f.
func (f *Fake) Connection() (forgeapi.Connection, []forgeapi.Option) {
	scheme := "http"
	if f.tls {
		scheme = "https"
	}
	if f.product == forgeapi.ProductGitHubCom {
		return forgeapi.Connection{WebBaseURL: dotComWeb, Family: forgeapi.FamilyGitHub},
			[]forgeapi.Option{forgeapi.WithWireTransport(rerouted{scheme: scheme, host: f.srv.Listener.Addr().String(), rt: f.srv.Client().Transport})}
	}
	conn := forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitHub}
	if f.tls {
		conn.CABytes = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
		return conn, []forgeapi.Option{forgeapi.WithPrivateAddresses(true)}
	}
	return conn, []forgeapi.Option{
		forgeapi.WithWireTransport(f.srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
	}
}

// token is a static token, its kind read from its prefix as a real one's is.
type token string

func (t token) Token(context.Context) (string, error) { return string(t), nil }
func (token) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStatic }
func (token) State() forgeapi.CredState               { return forgeapi.CredValid }

// rerouted sends every request to the fake's server.
type rerouted struct {
	rt     http.RoundTripper
	scheme string
	host   string
}

func (r rerouted) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = r.scheme, r.host, ""
	return r.rt.RoundTrip(out)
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
	f.repos = append(f.repos, *r)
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

// Answer makes route ("GET /user/42", below the API root) answer status and
// body, whatever the state holds, for a case no state produces.
func (f *Fake) Answer(route string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overrides[route] = reply{status: status, body: body}
}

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

// relative is r's route below the API root, false for a path outside it.
func (f *Fake) relative(r *http.Request) (string, bool) {
	p := r.URL.EscapedPath()
	if f.product == forgeapi.ProductGitHubCom {
		return r.Method + " " + p, true
	}
	if p == ghesDocument {
		return r.Method + " /graphql", true
	}
	if len(p) > len(ghesREST) && p[:len(ghesREST)] == ghesREST && p[len(ghesREST)] == '/' {
		return r.Method + " " + p[len(ghesREST):], true
	}
	return "", false
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	route, ok := f.relative(r)
	pinned := r.Header.Get(versionHeader)
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(&replayed{body: body})
	f.mu.Lock()
	f.requests = append(f.requests, Request{
		Route: route, APIVersion: pinned, Query: r.URL.RawQuery, Body: string(body),
		Proto: r.Proto, Authorized: r.Header.Get("Authorization") != "",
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
		raw(w, over.status, over.body)
		return
	}
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	in := r.Clone(r.Context())
	escaped := route[len(r.Method)+1:]
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	in.URL.Path, in.URL.RawPath = decoded, escaped
	f.mux.ServeHTTP(w, in)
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
	m := http.NewServeMux()
	m.HandleFunc("GET /meta", f.meta)
	m.HandleFunc("GET /versions", f.versionSet)
	m.HandleFunc("GET /user", authed(f.whoami))
	m.HandleFunc("GET /user/{account_id}", f.accountByID)
	m.HandleFunc("GET /users/{owner}", f.ownerByLogin)
	m.HandleFunc("GET /orgs/{org}", f.org)
	m.HandleFunc("GET /repos/{owner}/{repo}", f.repoByPath)
	m.HandleFunc("GET /repositories/{id}", f.repoByID)
	m.HandleFunc("GET /user/repos", authed(f.userRepos))
	m.HandleFunc("GET /user/orgs", authed(f.userOrgs))
	m.HandleFunc(documentRoute, authed(f.document))
	f.Actions.routes(m)
	f.Apps.routes(m)
	f.Issues.routes(m)
	f.Releases.routes(m)
	m.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { raw(w, http.StatusNotFound, notFoundBody) })
	f.mux = m
}

// authed answers a request carrying no Authorization 401, as GitHub answers
// a route only a signed-in account reads.
func authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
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
	o, ok := f.account(func(o *forgeapi.Owner) bool { return o.Login == login })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, f.ownerRecord(&o))
}

func (f *Fake) org(w http.ResponseWriter, r *http.Request) {
	login := r.PathValue("org")
	o, ok := f.account(func(o *forgeapi.Owner) bool { return o.Login == login && o.Kind == forgeapi.OwnerOrg })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	rec := map[string]any{keyLogin: o.Login, keyID: o.ForgeID, keyWebURL: f.ownerURL(&o)}
	f.mu.Lock()
	plan := f.plans[login]
	f.mu.Unlock()
	if plan != "" {
		rec["plan"] = map[string]any{keyName: plan}
	}
	send(w, rec)
}

// repo is the repository f holds matching match that r may read: a public
// one, or a private one under a token that is not an installation's or
// whose installation and repositories reach it.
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
	auth := r.Header.Get("Authorization")
	return found, !found.Private || auth != "" && f.Apps.reaches(auth, found.ID)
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
		"pushed_at": r.UpdatedAt.UTC().Format(time.RFC3339), keyVisibility: visibilityOf(r.Private),
		"topics": []string{}, "is_template": false, "mirror_url": nil,
		valuePrivate: r.Private, "archived": r.Archived, "fork": r.Fork,
		"default_branch": r.DefaultBranch, "has_issues": r.HasIssues,
		keyPermissions: map[string]any{"admin": false, "push": r.Push, "pull": true},
	}
	if full {
		rec["allow_merge_commit"], rec["allow_squash_merge"], rec["allow_rebase_merge"] = r.MergeCommit, r.SquashMerge, r.RebaseMerge
	}
	return rec
}

func (f *Fake) repoByPath(w http.ResponseWriter, r *http.Request) {
	owner, name := r.PathValue("owner"), r.PathValue("repo")
	repo, ok := f.repo(r, func(x *Repo) bool { return x.Owner.Login == owner && x.Name == name })
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, f.repoRecord(&repo, true))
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
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = defaultPerPage
	}
	size = min(size, most)
	start := min((page-1)*size, len(rows))
	end := min(start+size, len(rows))
	if end < len(rows) {
		q.Set("page", strconv.Itoa(page+1))
		w.Header().Set("Link", `<`+r.URL.Path+"?"+q.Encode()+`>; rel="next"`)
	}
	return rows[start:end]
}

func (f *Fake) userRepos(w http.ResponseWriter, r *http.Request) {
	visibility := r.URL.Query().Get(keyVisibility)
	f.mu.Lock()
	var rows []map[string]any
	for i := range f.repos {
		if visibility == valuePrivate && !f.repos[i].Private || visibility == "public" && f.repos[i].Private {
			continue
		}
		rows = append(rows, f.repoRecord(&f.repos[i], false))
	}
	f.mu.Unlock()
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
	OperationName string `json:"operationName"`
	Variables     struct {
		After   *string `json:"after"`
		Privacy *string `json:"privacy"`
		Owner   string  `json:"owner"`
		First   int     `json:"first"`
	} `json:"variables"`
}

// document answers the RepoOwned document: the owner's repositories, its
// cursors offsets into them.
func (f *Fake) document(w http.ResponseWriter, r *http.Request) {
	var req docRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.OperationName != "RepoOwned" {
		send(w, map[string]any{"errors": []any{map[string]any{"message": "the fake serves the RepoOwned document alone"}}})
		return
	}
	v := req.Variables
	rateLimit := map[string]any{"cost": 1, "limit": poolLimit, "nodeCount": v.First, "remaining": fakeRemaining, "resetAt": f.reset.Format(time.RFC3339), "used": 1}
	o, ok := f.account(func(o *forgeapi.Owner) bool { return o.Login == v.Owner })
	if !ok {
		send(w, map[string]any{
			"data": map[string]any{keyRateLimit: rateLimit, keyRepositoryOwner: nil},
			"errors": []any{map[string]any{
				keyType: "NOT_FOUND", keyPath: []string{keyRepositoryOwner},
				"message": "Could not resolve to a RepositoryOwner with the login of '" + v.Owner + "'.",
			}},
		})
		return
	}
	f.mu.Lock()
	var nodes []map[string]any
	for i := range f.repos {
		x := &f.repos[i]
		if x.Owner.Login != o.Login || v.Privacy != nil && (*v.Privacy == "PRIVATE") != x.Private {
			continue
		}
		nodes = append(nodes, f.node(x))
	}
	f.mu.Unlock()
	start := 0
	if v.After != nil {
		start, _ = strconv.Atoi(*v.After)
		start = min(max(start, 0), len(nodes))
	}
	end := min(start+max(v.First, 0), len(nodes))
	send(w, map[string]any{"data": map[string]any{
		keyRateLimit: rateLimit,
		keyRepositoryOwner: map[string]any{
			"__typename": typeOf(o.Kind), keyLogin: o.Login, keyURL: f.ownerURL(&o), "databaseId": o.ForgeID,
			keyRepositories: map[string]any{
				"pageInfo": map[string]any{"hasNextPage": end < len(nodes), "endCursor": strconv.Itoa(end)},
				"nodes":    append([]map[string]any{}, nodes[start:end]...),
			},
		},
	}})
}

func (f *Fake) node(x *Repo) map[string]any {
	permission := "READ"
	if x.Push {
		permission = "WRITE"
	}
	var branch any
	if x.DefaultBranch != "" {
		branch = map[string]any{keyName: x.DefaultBranch}
	}
	return map[string]any{
		"databaseId": x.ID, "nameWithOwner": x.Owner.Login + "/" + x.Name, "description": x.Description,
		"url": f.web + "/" + x.Owner.Login + "/" + x.Name, keyVisibility: map[bool]string{true: "PRIVATE", false: "PUBLIC"}[x.Private], "isArchived": x.Archived,
		"isFork": x.Fork, "isTemplate": false, "isMirror": false, "isEmpty": false, "parent": nil,
		"createdAt": x.UpdatedAt.UTC().Format(time.RFC3339), "updatedAt": x.UpdatedAt.UTC().Format(time.RFC3339),
		"pushedAt": x.UpdatedAt.UTC().Format(time.RFC3339), "archivedAt": nil,
		"repositoryTopics": map[string]any{"nodes": []any{}}, "defaultBranchRef": branch,
		"hasIssuesEnabled": x.HasIssues, "viewerPermission": permission,
		"mergeCommitAllowed": x.MergeCommit, "squashMergeAllowed": x.SquashMerge, "rebaseMergeAllowed": x.RebaseMerge,
	}
}

// visibilityOf is the REST visibility of a repository private or not.
func visibilityOf(private bool) string {
	if private {
		return valuePrivate
	}
	return "public"
}
