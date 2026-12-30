package giteatest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/go/core/masked"
)

// The paths below a fake's mount: the REST root and the API document both
// products serve (gitea-src routers/api/v1/api.go, the swagger route), and
// the version route Forgejo mounts beside the REST root and Gitea does not
// (forgejo-src routers/init.go:181).
const (
	restRoot           = "/api/v1"
	swaggerPath        = "/swagger.v1.json"
	swaggerKey         = "GET /swagger.v1.json"
	forgejoVersionPath = "/api/forgejo/v1/version"
	forgejoVersionKey  = "GET /api/forgejo/v1/version"
)

// The page sizes both products' lists take: 30 by default, 50 at most,
// max_response_items (gitea-src modules/setting/api.go:25-26,
// forgejo-src modules/setting/api.go:24-25); and a git tree's pages, 1000
// by default and at most, default_git_trees_per_page.
const (
	defaultLimit     = 30
	maxResponseItems = 50
	gitTreesPerPage  = 1000
)

// The members the products' records share.
const (
	keyID          = "id"
	keyDueDate     = "due_date"
	keyName        = "name"
	keyLogin       = "login"
	keyFullName    = "full_name"
	keyEmail       = "email"
	keyState       = "state"
	keyStatus      = "status"
	keyTitle       = "title"
	keyBody        = "body"
	keyMessage     = "message"
	keyURL         = "url"
	keyWebURL      = "html_url"
	keyCreatedAt   = "created_at"
	keyUpdatedAt   = "updated_at"
	keyDescription = "description"
	keyColor       = "color"
	keyLabels      = "labels"
	keyUser        = "user"
	keyNumber      = "number"
	keyCommit      = "commit"
	keySHA         = "sha"
	keyTagName     = "tag_name"
	keyVisibility  = "visibility"
	keyConclusion  = "conclusion"
	keyPrivate     = "private"
	keyArchived    = "archived"
	keyTopics      = "topics"
	keyLimit       = "limit"
	keyTotalCount  = "total_count"
	stateOpen      = "open"
	stateClosed    = "closed"
	keyDismissed   = "dismissed"
	keyOfficial    = "official"
	keyStale       = "stale"
	valueTrue      = "true"
	valuePublic    = "public"
	keyCreated     = "created"
	keyOwner       = "owner"
	keyMerged      = "merged"
	keyMergedAt    = "merged_at"
	keyComments    = "comments"
	keyClosedAt    = "closed_at"
	keyDraft       = "draft"
	keyAssets      = "assets"
	keyOperationID = "operationId"
	opGet          = "get"
	opPost         = "post"
	lockPath       = "/repos/{owner}/{repo}/issues/{index}/lock"
	runsPath       = "/repos/{owner}/{repo}/actions/runs"
	statePending   = "pending"
	runFailure     = "failure"
	runSkipped     = "skipped"
	runCancelled   = "cancelled"
	runWaiting     = "waiting"
	runSuccess     = "success"
)

// Request is one request a [Fake] answered.
type Request struct {
	// Route is the method and the path below the REST root, escaped as sent,
	// "GET /repos/example/example"; the API document is
	// "GET /swagger.v1.json" and Forgejo's own version route
	// "GET /api/forgejo/v1/version".
	Route string
	// Query is the request's raw query.
	Query string
	// Body is the request's body, empty for none.
	Body string
	// Authorized reports that the request carried a token.
	Authorized bool
}

// User is the account every token authenticates as on a [Fake]
// (gitea-src modules/structs/user.go:15-59).
type User struct {
	CreatedAt time.Time
	Login     string
	FullName  string
	Email     string
	ID        int64
	// Bot marks a bot account: Forgejo's is_bot, Gitea 28's type "bot"
	// (forgejo-src at fd3f0d9b modules/structs/user.go,
	// gitea-src v28.4.0 modules/structs/user_type.go:14-16).
	Bot bool
}

// Org is one organization a [Fake] serves
// (gitea-src modules/structs/org.go).
type Org struct {
	Login    string
	FullName string
	// Visibility is "public", "limited" or "private".
	Visibility string
	ID         int64
}

// Repo is one repository a [Fake] serves, owned by Owner, a user's login
// or an organization's (gitea-src modules/structs/repo.go:59-136).
type Repo struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// ArchivedAt is when it was archived, the zero time answered as the
	// epoch, as the products answer an unarchived repository's
	// (gitea-src modules/timeutil/timestamp.go).
	ArchivedAt    time.Time
	Owner         string
	Name          string
	Description   string
	DefaultBranch string
	Topics        []string
	ID            int64
	Private       bool
	// Internal makes a repository one its private owner's members see.
	Internal  bool
	Archived  bool
	Fork      bool
	Mirror    bool
	Template  bool
	Empty     bool
	HasIssues bool
	// Push and Admin are the user's permissions on it.
	Push  bool
	Admin bool
}

// Fake is a Gitea or Forgejo instance on an [httptest.Server], by
// [forgeapi.Product], mounted at a path no other fake of the process has. It
// answers the version, the API document and settings, the user,
// organizations and repositories, and the routes [Issues], [Checks] and
// [Releases] serve, from the state a test sets in the product's wire shapes,
// and records each request. Its setters may be called while a client uses
// it.
type Fake struct {
	// Issues is the repositories' issues, comments and labels.
	Issues *Issues
	// Checks is the repositories' commit statuses and action runs.
	Checks *Checks
	// Releases is the repositories' releases, their assets, and tags.
	Releases *Releases
	// Pulls is the repositories' pull requests and their reviews.
	Pulls *Pulls

	srv *httptest.Server
	// handler serves mux, the route table, behind the repository gate,
	// [Fake.inRepository].
	handler   http.Handler
	overrides map[string]reply
	user      *User
	mount     string
	version   string
	requests  []Request
	orgs      []Org
	repos     []Repo
	mux       seam.Mux
	mu        sync.Mutex
	lastID    int64
	product   forgeapi.Product
}

type reply struct {
	header http.Header
	body   string
	status int
}

// mounts numbers the fakes of the process, so each fake is an instance of
// its own: a hold a test installs on one never binds a fake on its port.
var mounts atomic.Int64

// New is [NewServer] for a test, closed at t's end.
func New(t testing.TB, p forgeapi.Product) *Fake {
	t.Helper()
	f, err := NewServer(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

// NewServer is a fake answering as product p, ProductGitea as Gitea 1.27.3
// or ProductForgejo as Forgejo 17.0.3, the releases its answers are read
// from, over plaintext HTTP, until [Fake.Close]; another product is an
// error.
func NewServer(p forgeapi.Product) (*Fake, error) {
	f := &Fake{product: p, overrides: map[string]reply{}, mount: "/fake" + strconv.FormatInt(mounts.Add(1), 10)}
	switch p {
	case forgeapi.ProductGitea:
		f.version = "1.27.3"
	case forgeapi.ProductForgejo:
		f.version = "17.0.3+gitea-1.22.0"
	default:
		return nil, fmt.Errorf("giteatest: product %v, want ProductGitea or ProductForgejo", p)
	}
	f.Issues, f.Checks, f.Releases, f.Pulls = &Issues{f: f}, &Checks{f: f}, &Releases{f: f}, &Pulls{f: f}
	f.routes()
	srv, err := serveOn(http.HandlerFunc(f.serve))
	if err != nil {
		return nil, err
	}
	f.srv = srv
	return f, nil
}

// serveOn serves h on a loopback port of its own. httptest's own
// constructors panic where no port can be had, which a binary's
// [NewServer] answers as an error instead.
func serveOn(h http.Handler) (*httptest.Server, error) {
	l, err := new(net.ListenConfig).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("giteatest: listening on loopback: %w", err)
	}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: h, ReadHeaderTimeout: time.Minute}}
	s.Start()
	return s, nil
}

// Close stops f's server and waits for the requests it is answering.
func (f *Fake) Close() { f.srv.Close() }

// Client is a client on f, authenticating with tok through a
// [forgeapi.StaticSource], or anonymous where tok is empty, with no retry, on
// [Fake.Connection] and its options, opts applied last. It closes at t's end.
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
			t.Fatalf("giteatest: NewStaticSource: %v", err)
		}
		conn.Credential = src
	}
	c, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("giteatest: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// Connection is the connection reaching f, pinned to [forgeapi.FamilyGitea],
// its web base the fake's mount, and the options it needs; the caller sets
// its Credential or Anonymous. Open reads the version, and where it names no
// product Forgejo's own version route, to tell the product.
func (f *Fake) Connection() (forgeapi.Connection, []forgeapi.Option) {
	return forgeapi.Connection{WebBaseURL: f.WebURL(), Family: forgeapi.FamilyGitea}, []forgeapi.Option{
		forgeapi.WithWireTransport(f.srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
	}
}

// WebURL is the instance's web root, the server's address and the mount.
func (f *Fake) WebURL() string { return f.srv.URL + f.mount }

// APIURL is the instance's REST root, for a request sent outside a client.
func (f *Fake) APIURL() string { return f.WebURL() + restRoot }

// SetVersion makes the version route answer v, "28.4.0" for Gitea 28 or a
// Forgejo body carrying "+gitea-"; a Forgejo fake answers v on Forgejo's own
// version route too, which a Gitea fake answers 404. The API document and the
// routes follow v's release: Gitea's issue lock from 1.24, its run listing
// from 1.25, its run re-runs from 1.26, Forgejo's lock and re-run from 17;
// Gitea's run cancels and approval are routes only, served from 28, as is a
// commit naming its root tree's own id. A dev build of a release's .0 reads
// as the release before.
func (f *Fake) SetVersion(v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version = v
}

// SetUser makes a copy of u the account every token authenticates as.
func (f *Fake) SetUser(u *User) {
	held := *u
	f.mu.Lock()
	defer f.mu.Unlock()
	f.user = &held
}

// AddOrg adds organization o.
func (f *Fake) AddOrg(o Org) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgs = append(f.orgs, o)
}

// AddRepo adds a copy of r.
func (f *Fake) AddRepo(r *Repo) {
	held := *r
	held.Topics = slices.Clone(r.Topics)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repos = append(f.repos, held)
	f.lastID = max(f.lastID, r.ID)
}

// Repo is the repository owner/name as the fake holds it now, false where
// it holds none.
func (f *Fake) Repo(owner, name string) (Repo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.repoAt(owner, name)
	if i < 0 {
		return Repo{}, false
	}
	out := f.repos[i]
	out.Topics = slices.Clone(out.Topics)
	return out, true
}

// Answer makes route ("GET /repos/example/example", below the REST root
// and escaped as sent) answer status, header and body, whatever the state
// holds, for a case no state produces.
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

func (f *Fake) relative(r *http.Request) (string, bool) {
	p, ok := strings.CutPrefix(r.URL.EscapedPath(), f.mount)
	switch {
	case !ok:
		return "", false
	case p == swaggerPath, p == forgejoVersionPath:
		return r.Method + " " + p, true
	}
	rest, ok := strings.CutPrefix(p, restRoot)
	if !ok || !strings.HasPrefix(rest, "/") {
		return "", false
	}
	return r.Method + " " + rest, true
}

// authorized reports a request carrying a token as both products read one:
// the Authorization header, a token or a bearer
// (gitea-src services/auth/oauth2.go).
func authorized(r *http.Request) bool { return r.Header.Get("Authorization") != "" }

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	route, ok := f.relative(r)
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	f.mu.Lock()
	f.requests = append(f.requests, Request{Route: route, Query: r.URL.RawQuery, Body: string(body), Authorized: authorized(r)})
	over, overridden := f.overrides[route]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	if overridden {
		maps.Copy(w.Header(), over.header)
		raw(w, over.status, over.body)
		return
	}
	if !ok {
		notFound(w)
		return
	}
	in, ok := seam.Routed(r, route[len(r.Method)+1:])
	if !ok {
		notFound(w)
		return
	}
	f.handler.ServeHTTP(w, in)
}

func (f *Fake) routes() {
	m := &f.mux
	m.HandleFunc(swaggerKey, f.swagger)
	m.HandleFunc("GET /version", f.versionRead)
	m.HandleFunc(forgejoVersionKey, f.forgejoVersion)
	m.HandleFunc("GET /settings/api", f.settings)
	m.HandleFunc("GET /user", authed(f.whoami))
	m.HandleFunc("GET /user/orgs", authed(f.myOrgs))
	m.HandleFunc("GET /user/repos", authed(f.myRepos))
	m.HandleFunc("GET /users/{username}", f.userByLogin)
	m.HandleFunc("GET /users/{username}/repos", f.reposOf)
	m.HandleFunc("GET /orgs/{org}", f.org)
	m.HandleFunc("GET /orgs/{org}/repos", f.reposOf)
	m.HandleFunc("GET /repositories/{id}", authed(f.repoByID))
	m.HandleFunc("GET /repos/{owner}/{repo}", f.withRepo(f.readRepo))
	m.HandleFunc("PATCH /repos/{owner}/{repo}", authed(f.withRepo(f.editRepo)))
	m.HandleFunc("PUT /repos/{owner}/{repo}/topics", authed(f.withRepo(replaceTopics)))
	f.Issues.routes(m)
	f.Checks.routes(m)
	f.Releases.routes(m)
	f.Pulls.routes(m)
	f.Pulls.writeRoutes(m)
	f.Pulls.reviewRoutes(m)
	m.Miss(func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	gate := f.inRepository(m)
	served := http.NewServeMux()
	served.Handle(repoRoot, gate)
	served.Handle(repoRoot+"/", gate)
	served.Handle("GET /repos/issues/search", m)
	served.Handle("/", m)
	f.handler = served
}

// repoRoot is the path every repository route starts with.
const repoRoot = "/repos/{owner}/{repo}"

// repoKey is the request context key under which [Fake.inRepository]
// hands a route its repository's owner/name.
type repoKey struct{}

// inRepository serves next every request on a repository, the repository
// itself and every route below it, and answers 404 where the fake holds
// none of that name or the caller may not read it, before any token check,
// as both products assign the repository before a route's own checks
// (gitea-src routers/api/v1/api.go, the repository group's
// repoAssignment); next reads the repository's name through
// [inRepo].
func (f *Fake) inRepository(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		i := f.repoAt(r.PathValue("owner"), r.PathValue("repo"))
		var full string
		if i >= 0 && readable(r, &f.repos[i]) {
			full = f.repos[i].Owner + "/" + f.repos[i].Name
		}
		f.mu.Unlock()
		if full == "" {
			notFound(w)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), repoKey{}, full)))
	})
}

// authed answers a request carrying no token 401, as the products answer a
// route behind reqToken (gitea-src routers/api/v1/api.go).
func authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			apiError(w, http.StatusUnauthorized, "token is required")
			return
		}
		next(w, r)
	}
}

func raw(w http.ResponseWriter, status int, body string) {
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func sendAt(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	raw(w, status, string(body))
}

func send(w http.ResponseWriter, v any) { sendAt(w, http.StatusOK, v) }

// errorBody is both products' error body, a message and the API document's
// address (gitea-src services/context/api.go:69-74, :149-166).
func errorBody(message string) map[string]any {
	return map[string]any{keyMessage: message, keyURL: "/api/swagger"}
}

func apiError(w http.ResponseWriter, status int, message string) {
	sendAt(w, status, errorBody(message))
}

// notFound is the products' 404 (gitea-src services/context/api.go:141-147).
func notFound(w http.ResponseWriter) { apiError(w, http.StatusNotFound, "not found") }

func noContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// paged is rows' page under r's page and limit, the limit capped at
// max_response_items, with X-Total-Count and the Link header's next page
// (gitea-src services/context/api.go:196-246).
func paged[T any](w http.ResponseWriter, r *http.Request, rows []T) []T {
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	size, err := strconv.Atoi(q.Get(keyLimit))
	if err != nil || size < 1 {
		size = defaultLimit
	}
	size = min(size, maxResponseItems)
	start, end := seam.Page{Number: page, Size: size}.In(len(rows))
	w.Header().Set("X-Total-Count", strconv.Itoa(len(rows)))
	if end < len(rows) {
		q.Set("page", strconv.Itoa(page+1))
		w.Header().Set("Link", seam.NextLink(r, q))
	}
	return append([]T{}, rows[start:end]...)
}

// stamp is t as the products' JSON times.
func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// epoch is t, the epoch where t is zero, as the products answer an unset
// timestamp (gitea-src modules/timeutil/timestamp.go).
func epoch(t time.Time) string {
	if t.IsZero() {
		return time.Unix(0, 0).UTC().Format(time.RFC3339)
	}
	return t.UTC().Format(time.RFC3339)
}

// now is the instant a write stamps.
func (*Fake) now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// nextID is a fresh record id; f.mu is not held.
func (f *Fake) nextID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastID++
	return f.lastID
}

// forgejo reports whether f answers as Forgejo.
func (f *Fake) forgejo() bool { return f.product == forgeapi.ProductForgejo }

// gitea28 reports whether f answers as Gitea 28 or later.
func (f *Fake) gitea28() bool { return f.serves(gitea28, never) }

// release is a product release by its major and minor numbers.
type release struct{ major, minor int }

// always and never are the bounds of a route a product serves at every
// version and at none.
var (
	always = release{0, 0}
	never  = release{math.MaxInt, 0}
)

// The first releases serving the issue lock, the run listing and the run
// re-runs, read in the API document each tag ships: Gitea's lock absent at
// v1.23.8 and present at v1.24.0, its run listing absent at v1.24.0 and
// present at v1.25.0, both re-runs absent at v1.25.0 and present at v1.26.0;
// Forgejo's lock and whole-run re-run absent at v16.0.5 and present at
// v17.0.0. Gitea's run cancels and approval are served from v28.0.0
// (gitea-src v28.4.0 routers/api/v1/api.go:1426-1429).
var (
	giteaLock    = release{1, 24}
	giteaRuns    = release{1, 25}
	giteaRerun   = release{1, 26}
	gitea28      = release{28, 0}
	forgejoLock  = release{17, 0}
	forgejoRerun = release{17, 0}
)

// releaseOf is v's release, the minor 0 where v names a bare major, and
// whether v is a dev build of that release's .0, which can predate a route
// the release serves.
func releaseOf(v string) (r release, devOfFirst bool) {
	var parts [3]int
	rest := v
	for k := range parts {
		end := strings.IndexFunc(rest, func(c rune) bool { return c < '0' || c > '9' })
		if end < 0 {
			end = len(rest)
		}
		parts[k], _ = strconv.Atoi(rest[:end])
		rest = rest[end:]
		if !strings.HasPrefix(rest, ".") {
			break
		}
		rest = rest[1:]
	}
	return release{parts[0], parts[1]}, parts[2] == 0 && strings.Contains(rest, "dev")
}

// atLeast reports whether r is o or a later release.
func (r release) atLeast(o release) bool {
	return r.major > o.major || r.major == o.major && r.minor >= o.minor
}

// servedAt reports whether f's product at version v serves a route Gitea
// serves from gitea and Forgejo from forgejo.
func (f *Fake) servedAt(v string, gitea, forgejo release) bool {
	floor := gitea
	if f.forgejo() {
		floor = forgejo
	}
	r, devOfFirst := releaseOf(v)
	return r.atLeast(floor) && (r != floor || !devOfFirst)
}

// serves is [Fake.servedAt] at f's version; f.mu is not held.
func (f *Fake) serves(gitea, forgejo release) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.servedAt(f.version, gitea, forgejo)
}

// from is next where f's version serves the route, else the 404 the
// products' router answers for a route it does not register, before any
// authentication or record lookup.
func (f *Fake) from(gitea, forgejo release, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !f.serves(gitea, forgejo) {
			notFound(w)
			return
		}
		next(w, r)
	}
}

// versionRead answers the version body
// (gitea-src routers/api/v1/misc/version.go).
func (f *Fake) versionRead(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	v := f.version
	f.mu.Unlock()
	send(w, map[string]any{"version": v})
}

// forgejoVersion is Forgejo's own version route, answering the version as
// the version route does (forgejo-src routers/api/forgejo/v1/forgejo.go:20-24),
// and the 404 Gitea answers for a route it does not mount.
func (f *Fake) forgejoVersion(w http.ResponseWriter, r *http.Request) {
	if !f.forgejo() {
		notFound(w)
		return
	}
	f.versionRead(w, r)
}

// settings answers the API settings, max_response_items among them
// (gitea-src routers/api/v1/settings/settings.go, modules/setting/api.go:25-26).
func (*Fake) settings(w http.ResponseWriter, _ *http.Request) {
	send(w, map[string]any{"max_response_items": maxResponseItems, "default_paging_num": defaultLimit, "default_git_trees_per_page": gitTreesPerPage, "default_max_blob_size": 10485760})
}

// swagger answers the API document's title, version, the run routes the
// products declare, the run listing, the issue lock and the re-runs from
// their releases:
// Gitea's failed-job and whole-run re-runs (gitea-src
// routers/api/v1/api.go:1352-1353), Forgejo's whole-run re-run
// (forgejo-src routers/api/v1/api.go:943-944).
func (f *Fake) swagger(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	v := f.version
	f.mu.Unlock()
	lockOp, unlockOp := "issueLockIssue", "issueUnlockIssue"
	title, paths := "Gitea API", map[string]any{}
	if f.servedAt(v, giteaRuns, always) {
		paths[runsPath] = map[string]any{opGet: map[string]any{
			keyOperationID: "getWorkflowRuns", "parameters": []any{map[string]any{keyName: "head_sha", "in": "query"}},
		}}
	}
	reruns := map[string]any{
		"/repos/{owner}/{repo}/actions/runs/{run}/rerun":             map[string]any{opPost: map[string]any{keyOperationID: "rerunWorkflowRun"}},
		"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs": map[string]any{opPost: map[string]any{keyOperationID: "rerunFailedWorkflowRun"}},
	}
	if f.forgejo() {
		lockOp, unlockOp = "lockIssue", "unlockIssue"
		title, paths = "Forgejo API", map[string]any{
			runsPath: map[string]any{opGet: map[string]any{keyOperationID: "ListActionRuns", "parameters": []any{}}},
			"/repos/{owner}/{repo}/actions/runs/{run_id}/logs":   map[string]any{opGet: map[string]any{keyOperationID: "repoGetActionRunLogs"}},
			"/repos/{owner}/{repo}/actions/runs/{run_id}/cancel": map[string]any{opPost: map[string]any{keyOperationID: "CancelActionRun"}},
		}
		reruns = map[string]any{"/repos/{owner}/{repo}/actions/runs/{run_id}/rerun": map[string]any{opPost: map[string]any{keyOperationID: "RerunActionRun"}}}
	}
	if f.servedAt(v, giteaLock, forgejoLock) {
		paths[lockPath] = map[string]any{"put": map[string]any{keyOperationID: lockOp}, "delete": map[string]any{keyOperationID: unlockOp}}
	}
	if f.servedAt(v, giteaRerun, forgejoRerun) {
		maps.Copy(paths, reruns)
	}
	send(w, map[string]any{"swagger": "2.0", "basePath": restRoot, "info": map[string]any{keyTitle: title, "version": v}, "paths": paths})
}

func (f *Fake) userRecord(u *User) map[string]any {
	rec := map[string]any{
		keyID: u.ID, keyLogin: u.Login, "login_name": "", keyFullName: u.FullName, keyEmail: u.Email,
		keyWebURL: f.WebURL() + "/" + u.Login, keyCreated: epoch(u.CreatedAt), keyVisibility: valuePublic, "active": true,
	}
	switch {
	case f.forgejo():
		rec["is_bot"] = u.Bot
	case f.gitea28():
		rec["type"] = map[bool]string{true: "bot", false: "individual"}[u.Bot]
	}
	return rec
}

const (
	keyAssignees  = "assignees"
	keyRepository = "repository"
	keyCommitID   = "commit_id"
	// stateRequested is a review request's state in the reviews list.
	stateRequested = "REQUEST_REVIEW"
)

// people is each of logins as person answers it.
func (f *Fake) people(logins []string) []map[string]any {
	out := make([]map[string]any, 0, len(logins))
	for _, l := range logins {
		out = append(out, f.person(l))
	}
	return out
}

// repoMeta is repo as an issue record names it (services/convert/issue.go:79).
func (f *Fake) repoMeta(repo string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	owner, name, _ := strings.Cut(repo, "/")
	var id int64
	if i := f.repoAt(owner, name); i >= 0 {
		id = f.repos[i].ID
	}
	return map[string]any{keyID: id, keyName: name, keyOwner: owner, keyFullName: repo}
}

// person is login as the products' user record answers it: the fake's user
// in full, any other under its login alone; f.mu is not held.
func (f *Fake) person(login string) map[string]any {
	f.mu.Lock()
	u := f.user
	f.mu.Unlock()
	if u != nil && u.Login == login {
		return f.userRecord(u)
	}
	return map[string]any{keyID: 0, keyLogin: login, keyFullName: login, keyWebURL: f.WebURL() + "/" + login}
}

// login is the fake's user's login, empty before [Fake.SetUser].
func (f *Fake) login() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user == nil {
		return ""
	}
	return f.user.Login
}

// whoami answers the user (gitea-src routers/api/v1/api.go:1099).
func (f *Fake) whoami(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	u := f.user
	f.mu.Unlock()
	if u == nil {
		apiError(w, http.StatusUnauthorized, "user does not exist")
		return
	}
	send(w, f.userRecord(u))
}

func orgRecord(o *Org) map[string]any {
	visibility := o.Visibility
	if visibility == "" {
		visibility = valuePublic
	}
	return map[string]any{
		keyID: o.ID, keyName: o.Login, "username": o.Login, keyFullName: o.FullName, keyVisibility: visibility,
		"avatar_url": "", keyDescription: "", "website": "", "location": "",
	}
}

// myOrgs answers every organization the fake holds
// (gitea-src routers/api/v1/api.go:1698).
func (f *Fake) myOrgs(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	rows := make([]map[string]any, 0, len(f.orgs))
	for i := range f.orgs {
		rows = append(rows, orgRecord(&f.orgs[i]))
	}
	f.mu.Unlock()
	send(w, paged(w, r, rows))
}

// org answers one organization (gitea-src routers/api/v1/api.go:1705-1706).
func (f *Fake) org(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	i := slices.IndexFunc(f.orgs, func(o Org) bool { return strings.EqualFold(o.Login, r.PathValue("org")) })
	var o Org
	if i >= 0 {
		o = f.orgs[i]
	}
	f.mu.Unlock()
	if i < 0 {
		notFound(w)
		return
	}
	send(w, orgRecord(&o))
}

// userByLogin answers the user of that login, or an organization of it as
// its user record, as the users route answers both
// (gitea-src routers/api/v1/api.go:1062).
func (f *Fake) userByLogin(w http.ResponseWriter, r *http.Request) {
	login := r.PathValue("username")
	f.mu.Lock()
	u := f.user
	i := slices.IndexFunc(f.orgs, func(o Org) bool { return strings.EqualFold(o.Login, login) })
	var o Org
	if i >= 0 {
		o = f.orgs[i]
	}
	f.mu.Unlock()
	switch {
	case u != nil && strings.EqualFold(u.Login, login):
		send(w, f.userRecord(u))
	case i >= 0:
		send(w, map[string]any{keyID: o.ID, keyLogin: o.Login, keyFullName: o.FullName, keyWebURL: f.WebURL() + "/" + o.Login, keyCreated: epoch(time.Time{})})
	default:
		notFound(w)
	}
}

// repoAt is the index of the repository owner/name; f.mu is held.
func (f *Fake) repoAt(owner, name string) int {
	return slices.IndexFunc(f.repos, func(x Repo) bool { return strings.EqualFold(x.Owner, owner) && strings.EqualFold(x.Name, name) })
}

// readable reports whether r may read x: a public one, or any under a
// token.
func readable(r *http.Request, x *Repo) bool { return !x.Private || authorized(r) }

// withRepo answers the route's readable repository to next with f.mu held,
// 404 where none.
func (f *Fake) withRepo(next func(http.ResponseWriter, *http.Request, *Repo)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		i := f.repoAt(r.PathValue("owner"), r.PathValue("repo"))
		if i < 0 || !readable(r, &f.repos[i]) {
			notFound(w)
			return
		}
		next(w, r, &f.repos[i])
	}
}

// writing is [authed] for a write to the route's repository, which an
// archived repository refuses 423, as mustNotBeArchived does
// (gitea-src routers/api/v1/api.go:803-808).
func (f *Fake) writing(next http.HandlerFunc) http.HandlerFunc {
	return authed(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		i := f.repoAt(r.PathValue("owner"), r.PathValue("repo"))
		archived := i >= 0 && f.repos[i].Archived
		f.mu.Unlock()
		if archived {
			apiError(w, http.StatusLocked, "repo is archived")
			return
		}
		next(w, r)
	})
}

// repoRecord is x as the repository record answers it, the user's
// permissions where perms; f.mu is held
// (gitea-src modules/structs/repo.go:59-136, services/convert/repository.go).
func (f *Fake) repoRecord(x *Repo, perms bool) map[string]any {
	page := f.WebURL() + "/" + x.Owner + "/" + x.Name
	ownerID := int64(0)
	if i := slices.IndexFunc(f.orgs, func(o Org) bool { return o.Login == x.Owner }); i >= 0 {
		ownerID = f.orgs[i].ID
	} else if f.user != nil && f.user.Login == x.Owner {
		ownerID = f.user.ID
	}
	rec := map[string]any{
		keyID: x.ID, keyOwner: map[string]any{keyID: ownerID, keyLogin: x.Owner, keyWebURL: f.WebURL() + "/" + x.Owner},
		keyName: x.Name, keyFullName: x.Owner + "/" + x.Name, keyDescription: x.Description, "empty": x.Empty,
		keyPrivate: x.Private, "internal": x.Internal, "fork": x.Fork, "template": x.Template, "parent": nil, "mirror": x.Mirror,
		keyWebURL: page, "clone_url": page + ".git", "default_branch": x.DefaultBranch, keyArchived: x.Archived,
		keyCreatedAt: epoch(x.CreatedAt), keyUpdatedAt: epoch(x.UpdatedAt), "archived_at": epoch(x.ArchivedAt),
		"has_issues": x.HasIssues, "has_pull_requests": true, "allow_merge_commits": true, "allow_rebase": false,
		"allow_rebase_explicit": false, "allow_squash_merge": true, "allow_fast_forward_only_merge": false,
		"default_merge_style": "merge", keyTopics: append([]string{}, x.Topics...),
	}
	if !f.forgejo() {
		rec["allow_merge_update"], rec["allow_manual_merge"] = true, false
	}
	if perms {
		rec["permissions"] = map[string]any{"admin": x.Admin, "push": x.Push, "pull": true}
	}
	return rec
}

func (f *Fake) readRepo(w http.ResponseWriter, r *http.Request, x *Repo) {
	send(w, f.repoRecord(x, authorized(r)))
}

// repoByID answers the repository of that id
// (gitea-src routers/api/v1/api.go:1228).
func (f *Fake) repoByID(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.repos, func(x Repo) bool { return err == nil && x.ID == id })
	if i < 0 {
		notFound(w)
		return
	}
	send(w, f.repoRecord(&f.repos[i], true))
}

// myRepos answers every repository the fake holds, the user being a member
// of each (gitea-src routers/api/v1/user/repo.go).
func (f *Fake) myRepos(w http.ResponseWriter, r *http.Request) {
	f.sendRepos(w, r, func(*Repo) bool { return true })
}

// reposOf answers the repositories a user or organization owns
// (gitea-src routers/api/v1/api.go, users/{username}/repos and
// orgs/{org}/repos).
func (f *Fake) reposOf(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("username") + r.PathValue("org")
	f.sendRepos(w, r, func(x *Repo) bool { return strings.EqualFold(x.Owner, owner) })
}

func (f *Fake) sendRepos(w http.ResponseWriter, r *http.Request, holds func(*Repo) bool) {
	f.mu.Lock()
	var rows []map[string]any
	for i := range f.repos {
		if x := &f.repos[i]; readable(r, x) && holds(x) {
			rows = append(rows, f.repoRecord(x, authorized(r)))
		}
	}
	f.mu.Unlock()
	send(w, paged(w, r, rows))
}

// editRepo writes the fields the body names, the archive among them, which
// stamps or clears archived_at; it takes an archived repository's edit, as
// the route names no mustNotBeArchived; 403 without admin
// (gitea-src routers/api/v1/api.go:1242, routers/api/v1/repo/repo.go:575-740,
// :985-1019).
func (f *Fake) editRepo(w http.ResponseWriter, r *http.Request, x *Repo) {
	var body struct {
		Description   *string `json:"description"`
		Private       *bool   `json:"private"`
		DefaultBranch *string `json:"default_branch"`
		Archived      *bool   `json:"archived"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		apiError(w, http.StatusUnprocessableEntity, "the body is no JSON object")
		return
	}
	if !x.Admin {
		apiError(w, http.StatusForbidden, "user should be an owner or a collaborator with admin write of a repository")
		return
	}
	if body.Description != nil {
		x.Description = *body.Description
	}
	if body.Private != nil {
		x.Private, x.Internal = *body.Private, false
	}
	if body.DefaultBranch != nil {
		x.DefaultBranch = *body.DefaultBranch
	}
	if body.Archived != nil && *body.Archived != x.Archived {
		x.Archived = *body.Archived
		x.ArchivedAt = time.Time{}
		if x.Archived {
			x.ArchivedAt = f.now()
		}
	}
	x.UpdatedAt = f.now()
	send(w, f.repoRecord(x, true))
}

// replaceTopics makes the body's topics the repository's, lower case, and
// answers 204 (gitea-src routers/api/v1/repo/topic.go:75-132).
func replaceTopics(w http.ResponseWriter, r *http.Request, x *Repo) {
	var body struct {
		Topics []string `json:"topics"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		apiError(w, http.StatusUnprocessableEntity, "the body is no JSON object")
		return
	}
	topics := make([]string, 0, len(body.Topics))
	for _, t := range body.Topics {
		topics = append(topics, strings.ToLower(strings.TrimSpace(t)))
	}
	x.Topics = topics
	noContent(w)
}
