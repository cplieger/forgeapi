package gitlabtest

import (
	"cmp"
	"context"
	"encoding/json"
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/go/core/masked"
)

// The paths below a fake's mount: GitLab's REST root and its GraphQL
// endpoint beside it (https://docs.gitlab.com/api/rest/,
// https://docs.gitlab.com/api/graphql/).
const (
	restRoot     = "/api/v4"
	documentPath = "/api/graphql"
	documentKey  = "POST /graphql"
)

// The page sizes GitLab's lists take: 20 by default, 100 at most
// (gitlab-src config/initializers/kaminari_config.rb:4-5).
const (
	defaultPerPage = 20
	maxPerPage     = 100
)

// The members GitLab's records share.
const (
	keyID             = "id"
	keyComplexity     = "queryComplexity"
	keyHasNextPage    = "hasNextPage"
	keyNodes          = "nodes"
	keyPageInfo       = "pageInfo"
	keyIID            = "iid"
	keyName           = "name"
	keyPath           = "path"
	keyFullPath       = "full_path"
	keyDocPath        = "fullPath"
	keyCount          = "count"
	keyData           = "data"
	keyKind           = "kind"
	keyUsername       = "username"
	keyState          = "state"
	keyWebURL         = "web_url"
	keyCreatedAt      = "created_at"
	keyUpdatedAt      = "updated_at"
	keyDescription    = "description"
	keyTitle          = "title"
	keyMessage        = "message"
	keyStatus         = "status"
	keyColor          = "color"
	keyLabels         = "labels"
	keyAuthor         = "author"
	keyProjectID      = "project_id"
	keyRef            = "ref"
	keySHA            = "sha"
	keyType           = "type"
	keyCommit         = "commit"
	keyTagName        = "tag_name"
	keyVisibility     = "visibility"
	keyLinks          = "_links"
	keySelf           = "self"
	keyURL            = "url"
	kindGroup         = "group"
	kindUser          = "user"
	stateOpened       = "opened"
	stateMerged       = "merged"
	keyTargetBranch   = "target_branch"
	keyMergedAt       = "merged_at"
	keyDetailedStatus = "detailed_merge_status"
	keyReferences     = "references"
	keyMWPS           = "merge_when_pipeline_succeeds"
	stateClosed       = "closed"
	levelPublic       = "public"
	levelPrivate      = "private"
	levelInternal     = "internal"
	keyError          = "error"
	keyNamespace      = "namespace"
	keyDocWebURL      = "webUrl"
	valueTrue         = "true"
	statusPending     = "pending"
	statusCanceled    = "canceled"
	statusRunning     = "running"
	keyClosedAt       = "closed_at"
	keySource         = "source_branch"
	keyNotes          = "user_notes_count"
	keyFull           = "full"
	keyProject        = "project"
	keyDraft          = "draft"
	eventClose        = "close"
	eventReopen       = "reopen"
	keyRelative       = "relative"
	keyShort          = "short"
	keyErrors         = "errors"
	docSetDraft       = "SetDraft"
	keyBot            = "bot"
)

// Request is one request a [Fake] answered.
type Request struct {
	// Route is the method and the path below the REST root, escaped as sent,
	// "GET /projects/example%2Fexample"; a GraphQL document is "POST /graphql".
	Route string
	// Query is the request's raw query.
	Query string
	// Body is the request's body, empty for none.
	Body string
	// Authorized reports that the request carried a token.
	Authorized bool
}

// User is the account every token authenticates as on a [Fake].
type User struct {
	// CreatedAt is the account's creation.
	CreatedAt time.Time
	Username  string
	Name      string
	Email     string
	// Scopes is the scopes the token record answers
	// (gitlab-src lib/api/entities/personal_access_token.rb:11).
	Scopes []string
	ID     int64
	// NamespaceID is the user's personal namespace's id, which GitLab keeps
	// apart from the user's own.
	NamespaceID int64
	Bot         bool
}

// Namespace is one group or user namespace a [Fake] serves
// (gitlab-src lib/api/entities/namespace_basic.rb:6-25).
type Namespace struct {
	// Path is the full path, a group's "parent/child" or a username.
	Path string
	Name string
	ID   int64
	// UserID is a user namespace's user, zero for a group.
	UserID int64
	Kind   forgeapi.OwnerKind
	// Outsider makes the fake's user no member of this group, which GET
	// /namespaces/{id} then answers 404 while the OwnerLookup document,
	// every group a fake holds being public, still finds it.
	Outsider bool
}

// Project is one project a [Fake] serves. Its namespace is the one whose
// path its Path's directory names.
type Project struct {
	CreatedAt      time.Time
	LastActivityAt time.Time
	// Path is the full path, "namespace/name".
	Path          string
	Name          string
	Description   string
	DefaultBranch string
	// Visibility is "public", "internal" or "private".
	Visibility  string
	MergeMethod string
	// SquashOption is "never", "always", "default_on" or "default_off".
	SquashOption string
	Topics       []string
	ID           int64
	// AccessLevel is the user's project access level, 10 to 50, 0 for none
	// (https://docs.gitlab.com/api/access_requests/#valid-access-levels).
	AccessLevel   int
	Archived      bool
	IssuesEnabled bool
	MergeTrains   bool
	EmptyRepo     bool
	Mirror        bool
}

// Fake is a self-managed GitLab instance on an [httptest.Server], mounted at
// a path no other fake of the process has. It answers the metadata, the user
// and its token, namespaces, groups and projects, the routes [Issues],
// [Pipelines] and [Releases] serve, and the CurrentNamespace and OwnerLookup
// documents, from the state a test sets in GitLab's wire shapes, with its
// witness and RateLimit-* headers on every answer, and records each request.
// Its setters may be called while a client uses it.
type Fake struct {
	// Issues is the projects' issues, notes and labels the fake serves.
	Issues *Issues
	// Pipelines is the projects' pipelines, commits and statuses.
	Pipelines *Pipelines
	// Releases is the projects' releases, their links, and tags.
	Releases *Releases
	// MergeRequests is the projects' merge requests.
	MergeRequests *MergeRequests
	// Merge is the projects' merge trains.
	Merge *Merge
	// Security is the instance's vulnerabilities.
	Security *Security

	srv        *httptest.Server
	mux        *seam.Mux
	overrides  map[string]reply
	user       *User
	mount      string
	requests   []Request
	namespaces []Namespace
	projects   []Project
	metadata   metadata
	mu         sync.Mutex
	lastID     int64
	// admissions counts the requests the repository gate admitted.
	//
	//deadset:ignore DS1301 -- gate_test.go checks through it that the gate admits each walked route
	admissions int64
}

// metadata is what GET /metadata answers.
type metadata struct {
	version    string
	revision   string
	status     int
	enterprise bool
	refused    bool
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
func New(t testing.TB) *Fake {
	t.Helper()
	f, err := NewServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

// NewServer is a fake self-managed GitLab answering as Enterprise Edition
// 19.6.3, the release its answers are read from, over plaintext HTTP, until
// [Fake.Close].
func NewServer() (*Fake, error) {
	f := &Fake{
		overrides: map[string]reply{},
		mount:     "/fake" + strconv.FormatInt(mounts.Add(1), 10),
		metadata:  metadata{version: "19.6.3-ee", revision: "2fa7bc5d", enterprise: true},
	}
	f.Issues, f.Pipelines, f.Releases, f.MergeRequests = &Issues{f: f}, &Pipelines{f: f}, &Releases{f: f}, &MergeRequests{f: f}
	f.Merge = &Merge{s: f.MergeRequests}
	f.Security = &Security{f: f}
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
		return nil, fmt.Errorf("gitlabtest: listening on loopback: %w", err)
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
			t.Fatalf("gitlabtest: NewStaticSource: %v", err)
		}
		conn.Credential = src
	}
	c, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("gitlabtest: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// Connection is the connection reaching f, pinned to [forgeapi.FamilyGitLab]
// so Open sends nothing, its web base the fake's mount, and the options it
// needs; the caller sets its Credential or Anonymous.
func (f *Fake) Connection() (forgeapi.Connection, []forgeapi.Option) {
	return forgeapi.Connection{WebBaseURL: f.WebURL(), Family: forgeapi.FamilyGitLab}, []forgeapi.Option{
		forgeapi.WithWireTransport(f.srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
	}
}

// WebURL is the instance's web root, the server's address and the mount.
func (f *Fake) WebURL() string { return f.srv.URL + f.mount }

// APIURL is the instance's REST root, for a request sent outside a client.
func (f *Fake) APIURL() string { return f.WebURL() + restRoot }

// SetUser makes a copy of u the account every token authenticates as, and
// adds its personal namespace.
func (f *Fake) SetUser(u *User) {
	held := *u
	held.Scopes = slices.Clone(u.Scopes)
	f.Add(Namespace{ID: held.NamespaceID, Path: held.Username, Name: held.Name, UserID: held.ID, Kind: forgeapi.OwnerUser})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.user = &held
}

// Add adds namespace ns.
func (f *Fake) Add(ns Namespace) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.namespaces = append(f.namespaces, ns)
}

// AddProject adds a copy of p.
func (f *Fake) AddProject(p *Project) {
	f.mu.Lock()
	defer f.mu.Unlock()
	held := *p
	held.Topics = slices.Clone(p.Topics)
	f.projects = append(f.projects, held)
	f.lastID = max(f.lastID, p.ID)
}

// Project is the project at full path as the fake holds it now, false
// where it holds none.
func (f *Fake) Project(path string) (Project, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.projects, func(p Project) bool { return p.Path == path })
	if i < 0 {
		return Project{}, false
	}
	out := f.projects[i]
	out.Topics = slices.Clone(out.Topics)
	return out, true
}

// SetMetadata makes GET /metadata answer version and revision, an
// Enterprise Edition instance where enterprise, which a client's version
// read takes up from its next read.
func (f *Fake) SetMetadata(version, revision string, enterprise bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metadata.version, f.metadata.revision, f.metadata.enterprise = version, revision, enterprise
}

// SetMetadataStatus makes GET /metadata answer status with GitLab's error
// body, a 401 refusing the token or a 5xx failing the read; 0 answers the
// record.
func (f *Fake) SetMetadataStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metadata.status = status
}

// RefuseMetadata makes GET /metadata answer, where refused, the 403 GitLab
// gives a fine-grained token lacking the instance's Metadata: Read
// permission.
func (f *Fake) RefuseMetadata(refused bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metadata.refused = refused
}

// Answer makes route ("GET /projects/3", below the REST root and escaped
// as sent) answer status, header and body, whatever the state holds, for a
// case no state produces; the answer carries GitLab's witness beside
// header, and no throttle figures header does not set.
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

// relative is r's route below the REST root, the document endpoint's
// documentKey, and false for a path outside both.
func (f *Fake) relative(r *http.Request) (string, bool) {
	p, ok := strings.CutPrefix(r.URL.EscapedPath(), f.mount)
	switch {
	case !ok:
		return "", false
	case p == documentPath:
		return documentKey, true
	}
	rest, ok := strings.CutPrefix(p, restRoot)
	if !ok || !strings.HasPrefix(rest, "/") {
		return "", false
	}
	return r.Method + " " + rest, true
}

// authorized reports a request carrying a token as GitLab reads one: the
// PRIVATE-TOKEN header or a bearer
// (gitlab-src lib/gitlab/auth/auth_finders.rb).
func authorized(r *http.Request) bool {
	return r.Header.Get("PRIVATE-TOKEN") != "" || r.Header.Get("Authorization") != ""
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	route, ok := f.relative(r)
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	f.mu.Lock()
	f.requests = append(f.requests, Request{Route: route, Query: r.URL.RawQuery, Body: string(body), Authorized: authorized(r)})
	over, overridden := f.overrides[route]
	f.mu.Unlock()
	witness(w.Header())
	if overridden {
		maps.Copy(w.Header(), over.header)
		raw(w, over.status, over.body)
		return
	}
	figures(w.Header())
	if !ok {
		notFound(w, "")
		return
	}
	escaped := route[len(r.Method)+1:]
	if route == documentKey {
		escaped = "/graphql"
	}
	in, ok := seam.Routed(r, escaped)
	if !ok {
		notFound(w, "")
		return
	}
	f.mux.ServeHTTP(w, in)
}

// witness sets what every GitLab answer carries, an [Fake.Answer]'s too:
// the X-Gitlab-Meta witness and the request id.
func witness(h http.Header) {
	h.Set("Content-Type", "application/json")
	h.Set("X-Gitlab-Meta", `{"correlation_id":"fake-correlation-id","version":"1"}`)
	h.Set("X-Request-Id", "fake-correlation-id")
}

// figures sets the throttle figures of gitlab.com's authenticated API
// throttle, which a state's answer carries
// (gitlab-src lib/gitlab/rack_attack/request_throttle_data.rb:143-151).
func figures(h http.Header) {
	h.Set("RateLimit-Name", "throttle_authenticated_api")
	h.Set("RateLimit-Limit", "2000")
	h.Set("RateLimit-Observed", "1")
	h.Set("RateLimit-Remaining", "1999")
	h.Set("RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10))
}

func (f *Fake) routes() {
	m := new(seam.Mux)
	m.HandleFunc("GET /metadata", authed(f.readMetadata))
	m.HandleFunc("GET /user", authed(f.whoami))
	m.HandleFunc("GET /personal_access_tokens/self", authed(f.tokenSelf))
	m.HandleFunc("GET /namespaces/{id}", authed(f.namespace))
	m.HandleFunc("GET /groups", authed(f.groups))
	m.HandleFunc("GET /groups/{id}/projects", f.groupProjects)
	m.HandleFunc("GET /users/{id}/projects", f.userProjects)
	m.HandleFunc("GET /projects", f.listProjects)
	m.HandleFunc("GET /projects/{id}", f.withProject(f.readProject))
	m.HandleFunc("PUT /projects/{id}", f.writing(f.editProject))
	m.HandleFunc("POST /projects/{id}/archive", authed(f.withProject(f.archive(true))))
	m.HandleFunc("POST /projects/{id}/unarchive", authed(f.withProject(f.archive(false))))
	m.HandleFunc("GET /projects/{id}/merge_requests/{iid}", f.withProject(f.MergeRequests.read))
	f.MergeRequests.mergeRoutes(m)
	f.Merge.routes(m)
	f.MergeRequests.lists(m)
	f.MergeRequests.writes(m)
	f.MergeRequests.reviewWrites(m)
	m.HandleFunc("POST /graphql", f.document)
	m.HandleFunc("GET /vulnerabilities/{id}", authed(f.Security.readVulnerability))
	f.Issues.routes(m)
	f.Pipelines.routes(m)
	f.Releases.routes(m)
	m.Miss(func(w http.ResponseWriter, _ *http.Request) { notFound(w, "") })
	f.mux = m
}

// authed answers a request carrying no token 401, as GitLab answers a
// route that authenticates (gitlab-src lib/api/helpers.rb:649-653).
func authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			apiError(w, http.StatusUnauthorized, "401 Unauthorized")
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

// apiError is GitLab's error body, {"message": ...}
// (gitlab-src lib/api/helpers.rb:758-764).
func apiError(w http.ResponseWriter, status int, message string) {
	sendAt(w, status, map[string]any{keyMessage: message})
}

// notFound is GitLab's 404, naming the resource where one is given
// (gitlab-src lib/api/helpers.rb:636-641).
func notFound(w http.ResponseWriter, resource string) {
	message := "404 Not Found"
	if resource != "" {
		message = "404 " + resource + " Not Found"
	}
	apiError(w, http.StatusNotFound, message)
}

// forbidden is GitLab's 403 (gitlab-src lib/api/helpers.rb:624-626).
func forbidden(w http.ResponseWriter) { apiError(w, http.StatusForbidden, "403 Forbidden") }

// paged is rows' page under r's page and per_page, with GitLab's offset
// pagination headers
// (gitlab-src lib/gitlab/pagination/offset_header_builder.rb:21-31).
func paged[T any](w http.ResponseWriter, r *http.Request, rows []T) []T {
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = defaultPerPage
	}
	size = min(size, maxPerPage)
	start, end := seam.Page{Number: page, Size: size}.In(len(rows))
	h := w.Header()
	h.Set("X-Page", strconv.Itoa(page))
	h.Set("X-Per-Page", strconv.Itoa(size))
	h.Set("X-Total", strconv.Itoa(len(rows)))
	h.Set("X-Total-Pages", strconv.Itoa(1+(max(len(rows), 1)-1)/size))
	h.Set("X-Next-Page", "")
	h.Set("X-Prev-Page", "")
	if page > 1 {
		h.Set("X-Prev-Page", strconv.Itoa(page-1))
	}
	if end < len(rows) {
		h.Set("X-Next-Page", strconv.Itoa(page+1))
		q.Set("page", strconv.Itoa(page+1))
		h.Set("Link", seam.NextLink(r, q))
	}
	return append([]T{}, rows[start:end]...)
}

// stamp is t as GitLab's JSON times, null for the zero time.
func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// now is the instant a write stamps.
func (*Fake) now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

// nextID is a fresh record id; f.mu is not held.
func (f *Fake) nextID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastID++
	return f.lastID
}

// author is the fake's user as UserBasic answers it
// (gitlab-src lib/api/entities/user_basic.rb:5-35).
func (f *Fake) author() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user == nil {
		return nil
	}
	return f.userBasic(f.user.ID, f.user.Username, f.user.Name)
}

// userID is the fake's user's id, zero before [Fake.SetUser].
func (f *Fake) userID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user == nil {
		return 0
	}
	return f.user.ID
}

// login is the fake's user's username, empty before [Fake.SetUser].
func (f *Fake) login() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user == nil {
		return ""
	}
	return f.user.Username
}

// person is username as UserBasic answers it: the fake's user in full, any
// other under its username alone.
func (f *Fake) person(username string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user != nil && f.user.Username == username {
		return f.userBasic(f.user.ID, username, f.user.Name)
	}
	return f.userBasic(0, username, username)
}

// people is each of usernames as person answers it.
func (f *Fake) people(usernames []string) []map[string]any {
	out := make([]map[string]any, 0, len(usernames))
	for _, u := range usernames {
		out = append(out, f.person(u))
	}
	return out
}

func (f *Fake) userBasic(id int64, username, name string) map[string]any {
	return map[string]any{keyID: id, keyUsername: username, keyName: name, keyState: "active", keyWebURL: f.WebURL() + "/" + username}
}

func (f *Fake) readMetadata(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	md := f.metadata
	f.mu.Unlock()
	switch {
	case md.refused:
		// gitlab-src lib/api/api_guard.rb:267-270 renders a GranularPermissionsError;
		// the description is the one gitlab.com answered a fine-grained token.
		sendAt(w, http.StatusForbidden, map[string]any{
			keyError:            "insufficient_granular_scope",
			"error_description": "Access denied: This operation requires a fine-grained personal access token with the following instance permissions: [Metadata: Read].",
		})
		return
	case md.status != 0 && md.status != http.StatusOK:
		apiError(w, md.status, strconv.Itoa(md.status)+" "+http.StatusText(md.status))
		return
	}
	// gitlab-src lib/api/metadata.rb:51-53, its entity lib/api/entities/metadata.rb:5-16.
	send(w, map[string]any{
		keyVersion: md.version, "revision": md.revision, "enterprise": md.enterprise, "plan": nil,
		"kas": map[string]any{"enabled": false, "externalUrl": nil, "externalK8sProxyUrl": nil, keyVersion: nil},
	})
}

// whoami answers the user as UserPublic does
// (gitlab-src lib/api/users.rb:1423, lib/api/entities/user_public.rb:5-43).
func (f *Fake) whoami(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	u := f.user
	f.mu.Unlock()
	if u == nil {
		apiError(w, http.StatusUnauthorized, "401 Unauthorized")
		return
	}
	rec := f.userBasic(u.ID, u.Username, u.Name)
	rec[keyCreatedAt], rec["email"], rec["bot"] = stamp(u.CreatedAt), u.Email, u.Bot
	send(w, rec)
}

// tokenSelf answers the token's record
// (gitlab-src lib/api/personal_access_tokens/self_information.rb:50,
// lib/api/entities/personal_access_token.rb:5-30).
func (f *Fake) tokenSelf(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	u := f.user
	f.mu.Unlock()
	if u == nil {
		apiError(w, http.StatusUnauthorized, "401 Unauthorized")
		return
	}
	send(w, map[string]any{
		keyID: 1, keyName: "fake", "revoked": false, keyCreatedAt: stamp(u.CreatedAt), keyDescription: nil,
		"scopes": append([]string{}, u.Scopes...), "user_id": u.ID, "last_used_at": nil, "active": true,
		"granular": false, "expires_at": nil,
	})
}

// namespaceAt is the namespace named by id, a full path or a numeric id;
// f.mu is held.
func (f *Fake) namespaceAt(id string) (Namespace, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	i := slices.IndexFunc(f.namespaces, func(ns Namespace) bool { return err == nil && ns.ID == n || ns.Path == id })
	if i < 0 {
		return Namespace{}, false
	}
	return f.namespaces[i], true
}

func (f *Fake) namespaceRecord(ns *Namespace) map[string]any {
	kind, page := kindGroup, f.WebURL()+"/groups/"+ns.Path
	if ns.Kind == forgeapi.OwnerUser {
		kind, page = kindUser, f.WebURL()+"/"+ns.Path
	}
	base := ns.Path
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	return map[string]any{
		keyID: ns.ID, keyName: ns.Name, keyPath: base, keyKind: kind, keyFullPath: ns.Path,
		"parent_id": nil, "avatar_url": nil, keyWebURL: page,
	}
}

// namespace answers one namespace by path or id, 404 unless the token's
// user owns it or is a member of the group
// (gitlab-src lib/api/namespaces.rb:82, lib/api/helpers.rb:290-294,
// app/policies/namespaces/user_namespace_policy.rb:11-18,
// app/policies/group_policy.rb:178).
func (f *Fake) namespace(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	ns, ok := f.namespaceAt(r.PathValue("id"))
	if ns.Kind == forgeapi.OwnerUser {
		ok = ok && f.user != nil && ns.UserID == f.user.ID
	} else {
		ok = ok && !ns.Outsider
	}
	f.mu.Unlock()
	if !ok {
		notFound(w, "Namespace")
		return
	}
	send(w, f.namespaceRecord(&ns))
}

// groups answers every group the fake holds
// (gitlab-src lib/api/groups.rb:320, lib/api/entities/group.rb:5-40).
func (f *Fake) groups(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	var rows []map[string]any
	for i := range f.namespaces {
		if f.namespaces[i].Kind == forgeapi.OwnerOrg {
			rows = append(rows, f.namespaceRecord(&f.namespaces[i]))
		}
	}
	f.mu.Unlock()
	send(w, paged(w, r, rows))
}

// readable reports whether r may read p: a public project, or any under a
// token (the fake's user is a member of every project it holds).
func readable(r *http.Request, p *Project) bool {
	return p.Visibility == levelPublic || authorized(r)
}

// projectAt is the project named by id, a full path or a numeric id; f.mu
// is held.
func (f *Fake) projectAt(id string) int {
	n, err := strconv.ParseInt(id, 10, 64)
	return slices.IndexFunc(f.projects, func(p Project) bool { return err == nil && p.ID == n || p.Path == id })
}

// admit is the project the route's id names where r may read it, and
// counts the admission; f.mu is held.
func (f *Fake) admit(r *http.Request) (*Project, bool) {
	i := f.projectAt(r.PathValue("id"))
	if i < 0 || !readable(r, &f.projects[i]) {
		return nil, false
	}
	f.admissions++
	return &f.projects[i], true
}

// withProject answers the route's project to next with f.mu held, 404
// "Project Not Found" where none is readable (gitlab-src
// lib/api/helpers.rb:636-641).
func (f *Fake) withProject(next func(http.ResponseWriter, *http.Request, *Project)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		p, ok := f.admit(r)
		if !ok {
			notFound(w, "Project")
			return
		}
		next(w, r, p)
	}
}

// writing is [authed] for a write below the route's project, which an
// archived project refuses 403, its push and every content write being
// read-only (gitlab-src
// config/authz/permission_groups/internal/project_archived.yml).
func (f *Fake) writing(next http.HandlerFunc) http.HandlerFunc {
	return authed(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		i := f.projectAt(r.PathValue("id"))
		archived := i >= 0 && f.projects[i].Archived
		f.mu.Unlock()
		if archived {
			forbidden(w)
			return
		}
		next(w, r)
	})
}

// projectRecord is the project as Entities::Project answers it, with the
// user's permissions where withAccess
// (gitlab-src lib/api/entities/project_identity.rb:5-12,
// basic_project_details.rb:9-42, project.rb:48-171,
// project_with_access.rb:6, ee/lib/ee/api/entities/project.rb:20,62); f.mu
// is held.
func (f *Fake) projectRecord(p *Project, withAccess bool) map[string]any {
	dir, base := "", p.Path
	if i := strings.LastIndexByte(p.Path, '/'); i >= 0 {
		dir, base = p.Path[:i], p.Path[i+1:]
	}
	ns, _ := f.namespaceAt(dir)
	page := f.WebURL() + "/" + p.Path
	rec := map[string]any{
		keyID: p.ID, keyDescription: p.Description, keyName: p.Name, "name_with_namespace": ns.Name + " / " + p.Name,
		keyPath: base, "path_with_namespace": p.Path, keyCreatedAt: stamp(p.CreatedAt), "default_branch": p.DefaultBranch,
		"tag_list": append([]string{}, p.Topics...), "topics": append([]string{}, p.Topics...),
		"http_url_to_repo": page + ".git", keyWebURL: page, "last_activity_at": stamp(p.LastActivityAt),
		keyVisibility: p.Visibility, keyNamespace: f.namespaceRecord(&ns), "empty_repo": p.EmptyRepo, "archived": p.Archived,
		"issues_enabled": p.IssuesEnabled, "issues_access_level": accessLevel(p.IssuesEnabled), "merge_method": p.MergeMethod,
		"squash_option": p.SquashOption, "mirror": p.Mirror,
		keyLinks: map[string]any{keySelf: f.APIURL() + "/projects/" + strconv.FormatInt(p.ID, 10)},
	}
	if f.metadata.enterprise {
		rec["merge_trains_enabled"] = p.MergeTrains
	}
	if withAccess {
		var project any
		if p.AccessLevel > 0 {
			project = map[string]any{"access_level": p.AccessLevel, "notification_level": 3}
		}
		rec["permissions"] = map[string]any{"project_access": project, "group_access": nil}
	}
	return rec
}

func accessLevel(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// readProject answers one project with the user's permissions
// (gitlab-src lib/api/projects.rb:639).
func (f *Fake) readProject(w http.ResponseWriter, r *http.Request, p *Project) {
	send(w, f.projectRecord(p, authorized(r)))
}

// listProjects answers the projects a request may read, the user's own
// under membership=true, of the visibility the query names
// (gitlab-src lib/api/projects.rb:480).
func (f *Fake) listProjects(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.sendProjects(w, r, func(p *Project) bool {
		return (q.Get("membership") != valueTrue || authorized(r) && p.AccessLevel > 0) && visible(q, p)
	})
}

// visible reports whether p holds the query's visibility filter and its id
// filters (gitlab-src lib/api/projects.rb: id_after, id_before).
func visible(q url.Values, p *Project) bool {
	v := q.Get(keyVisibility)
	after, errAfter := strconv.ParseInt(q.Get("id_after"), 10, 64)
	before, errBefore := strconv.ParseInt(q.Get("id_before"), 10, 64)
	return (v == "" || v == p.Visibility) && (errAfter != nil || p.ID > after) && (errBefore != nil || p.ID < before)
}

// sendProjects answers the readable projects holds keeps, a page of them,
// with the user's permissions, by id where the query orders by it; a
// simple=true page answers the identity fields alone (gitlab-src
// lib/api/entities/basic_project_details.rb).
func (f *Fake) sendProjects(w http.ResponseWriter, r *http.Request, holds func(*Project) bool) {
	q := r.URL.Query()
	simple := q.Get("simple") == valueTrue
	f.mu.Lock()
	held := slices.Clone(f.projects)
	if q.Get("order_by") == keyID {
		slices.SortStableFunc(held, func(a, b Project) int {
			if q.Get("sort") == sortAsc {
				return cmp.Compare(a.ID, b.ID)
			}
			return cmp.Compare(b.ID, a.ID)
		})
	}
	var rows []map[string]any
	for i := range held {
		p := &held[i]
		if !readable(r, p) || !holds(p) {
			continue
		}
		rec := f.projectRecord(p, authorized(r) && !simple)
		if simple {
			rec = map[string]any{
				keyID: rec[keyID], keyName: rec[keyName], keyPath: rec[keyPath], "path_with_namespace": rec["path_with_namespace"],
				keyDescription: rec[keyDescription], keyCreatedAt: rec[keyCreatedAt], keyWebURL: rec[keyWebURL],
				"default_branch": rec["default_branch"], keyNamespace: rec[keyNamespace], "last_activity_at": rec["last_activity_at"],
			}
		}
		rows = append(rows, rec)
	}
	f.mu.Unlock()
	send(w, paged(w, r, rows))
}

// inNamespace reports whether p sits in ns, or below it where subgroups.
func inNamespace(p *Project, ns string, subgroups bool) bool {
	dir := ""
	if i := strings.LastIndexByte(p.Path, '/'); i >= 0 {
		dir = p.Path[:i]
	}
	return dir == ns || subgroups && strings.HasPrefix(dir, ns+"/")
}

// groupProjects answers a group's projects, its subgroups' too where
// include_subgroups is true (gitlab-src lib/api/groups.rb:614).
func (f *Fake) groupProjects(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	ns, ok := f.namespaceAt(r.PathValue("id"))
	f.mu.Unlock()
	if !ok || ns.Kind != forgeapi.OwnerOrg {
		notFound(w, "Group")
		return
	}
	q := r.URL.Query()
	f.sendProjects(w, r, func(p *Project) bool {
		return inNamespace(p, ns.Path, q.Get("include_subgroups") == valueTrue) && visible(q, p)
	})
}

// userProjects answers a user's personal projects, the user named by
// username or by user id (gitlab-src lib/api/projects.rb:372).
func (f *Fake) userProjects(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	f.mu.Lock()
	n, err := strconv.ParseInt(id, 10, 64)
	i := slices.IndexFunc(f.namespaces, func(ns Namespace) bool {
		return ns.Kind == forgeapi.OwnerUser && (err == nil && ns.UserID == n || ns.Path == id)
	})
	var ns Namespace
	if i >= 0 {
		ns = f.namespaces[i]
	}
	f.mu.Unlock()
	if i < 0 {
		notFound(w, "User")
		return
	}
	q := r.URL.Query()
	f.sendProjects(w, r, func(p *Project) bool { return inNamespace(p, ns.Path, false) && visible(q, p) })
}

// editProject writes the fields the body names, the Maintainer role or
// above required (gitlab-src lib/api/projects.rb:780, doc/api/projects.md:33).
func (f *Fake) editProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Description   *string   `json:"description"`
		Visibility    *string   `json:"visibility"`
		DefaultBranch *string   `json:"default_branch"`
		Topics        *[]string `json:"topics"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil ||
		body.Visibility != nil && !slices.Contains([]string{levelPublic, levelInternal, levelPrivate}, *body.Visibility) {
		apiError(w, http.StatusBadRequest, "400 Bad request")
		return
	}
	f.withProject(func(w http.ResponseWriter, _ *http.Request, p *Project) {
		if p.AccessLevel < 40 {
			forbidden(w)
			return
		}
		if body.Description != nil {
			p.Description = *body.Description
		}
		if body.Visibility != nil {
			p.Visibility = *body.Visibility
		}
		if body.DefaultBranch != nil {
			p.DefaultBranch = *body.DefaultBranch
		}
		if body.Topics != nil {
			p.Topics = slices.Clone(*body.Topics)
		}
		p.LastActivityAt = f.now()
		send(w, f.projectRecord(p, false))
	})(w, r)
}

// archive archives or unarchives the project, the Owner role required,
// answering 201 with the project; archiving an archived project answers
// 400 "Project is already archived."
// (gitlab-src lib/api/projects.rb:831-863,
// app/services/projects/archive_service.rb:10-12).
func (f *Fake) archive(archived bool) func(http.ResponseWriter, *http.Request, *Project) {
	return func(w http.ResponseWriter, _ *http.Request, p *Project) {
		switch {
		case p.AccessLevel < 50:
			forbidden(w)
			return
		case archived && p.Archived:
			apiError(w, http.StatusBadRequest, "Project is already archived.")
			return
		}
		p.Archived = archived
		sendAt(w, http.StatusCreated, f.projectRecord(p, false))
	}
}

// served answers the documents the fake's areas serve, false for one the
// base answers itself.
func (f *Fake) served(w http.ResponseWriter, r *http.Request, req *docRequest, complexity map[string]any) bool {
	switch {
	case req.OperationName == "PRList", req.OperationName == "PRRead":
		f.pullDocument(w, r, &req.Variables, complexity)
	case req.OperationName == "RerunHead":
		f.rerunHead(w, r, &req.Variables, complexity)
	case req.OperationName == docSetDraft, req.OperationName == "AddReviewers":
		f.mutation(w, r, req.OperationName, &req.Variables)
	case strings.HasPrefix(req.OperationName, "Findings"):
		f.Security.document(w, req)
	case writes[req.OperationName].field != "":
		f.Security.write(w, req)
	default:
		return false
	}
	return true
}

// docRequest is the part of a GraphQL request the fake reads.
type docRequest struct {
	OperationName string       `json:"operationName"`
	Query         string       `json:"query"`
	Variables     docVariables `json:"variables"`
}

// docVariables is every variable the documents the fake answers take.
type docVariables struct {
	State        *string    `json:"state"`
	UpdatedAfter *time.Time `json:"updatedAfter"`
	// Comment is a vulnerability state write's comment.
	Comment  *string `json:"comment"`
	After    *string `json:"after"`
	FullPath string  `json:"fullPath"`
	Username string  `json:"username"`
	IID      string  `json:"iid"`
	// ProjectPath, Reviewers and Draft are the mutations' arguments.
	ProjectPath string   `json:"projectPath"`
	Reviewers   []string `json:"reviewers"`
	First       int      `json:"first"`
	MergeState  bool     `json:"mergeState"`
	Reviews     bool     `json:"reviews"`
	Draft       bool     `json:"draft"`
}

// document answers the base's documents: CurrentNamespace, OwnerLookup,
// PRList, PRRead, RerunHead and the SetDraft and AddReviewers mutations, each with its query complexity
// (https://docs.gitlab.com/api/graphql/reference/#query-type).
func (f *Fake) document(w http.ResponseWriter, r *http.Request) {
	var req docRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		send(w, map[string]any{"errors": []any{map[string]any{keyMessage: "the request is no GraphQL document"}}})
		return
	}
	complexity := map[string]any{"score": 3, "limit": 250}
	if f.served(w, r, &req, complexity) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch req.OperationName {
	case "CurrentNamespace":
		var current any
		if f.user != nil && authorized(r) {
			current = map[string]any{
				keyDocWebURL: f.WebURL() + "/" + f.user.Username,
				keyNamespace: map[string]any{keyID: "gid://gitlab/Namespaces::UserNamespace/" + strconv.FormatInt(f.user.NamespaceID, 10), keyDocPath: f.user.Username},
			}
		}
		send(w, map[string]any{keyData: map[string]any{"currentUser": current, keyComplexity: complexity}})
	case "OwnerLookup":
		var group, user any
		if ns, ok := f.namespaceAt(req.Variables.FullPath); ok && ns.Kind == forgeapi.OwnerOrg && ns.Path == req.Variables.FullPath {
			group = map[string]any{keyID: "gid://gitlab/Group/" + strconv.FormatInt(ns.ID, 10), keyDocPath: ns.Path, keyDocWebURL: f.WebURL() + "/groups/" + ns.Path}
		}
		if ns, ok := f.namespaceAt(req.Variables.Username); ok && ns.Kind == forgeapi.OwnerUser && ns.Path == req.Variables.Username {
			user = map[string]any{
				keyID: "gid://gitlab/User/" + strconv.FormatInt(ns.UserID, 10), keyUsername: ns.Path, keyDocWebURL: f.WebURL() + "/" + ns.Path,
				keyNamespace: map[string]any{keyID: "gid://gitlab/Namespaces::UserNamespace/" + strconv.FormatInt(ns.ID, 10)},
			}
		}
		send(w, map[string]any{keyData: map[string]any{"group": group, "user": user, keyComplexity: complexity}})
	default:
		send(w, map[string]any{"errors": []any{map[string]any{keyMessage: "the fake serves CurrentNamespace, OwnerLookup, PRList, PRRead, RerunHead, SetDraft and AddReviewers alone"}}})
	}
}
