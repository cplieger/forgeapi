package conformance

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/core/masked"
)

// The canonical subject. Every fixture on every product carries these values,
// whatever that product's own wire spelling for them is, which is what lets one
// expected value serve four products. Owner and repository are the placeholder
// the redaction rule names, and no value here is a real account, a real
// repository or a credential.
const (
	owner        = "example"
	repository   = "example"
	selector     = owner + "/" + repository
	prNumber     = 1
	headSHA      = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	author       = "example-user"
	targetBranch = "main"
	labelName    = "example-label"
	repoDesc     = "Example repository."
	repoTopic    = "example"
	repoWebURL   = "https://forge.example/example/example"
	repoCloneURL = "https://forge.example/example/example.git"
	accountID    = 42
	ownerID      = 7
	repoForgeID  = 3
	accountName  = "Example User"
	accountEmail = "example-user@forge.example"
	accountWeb   = "https://forge.example/example-user"
	remaining    = 4990
)

// The canonical times, the instants the fixtures spell in their own products'
// encodings.
var (
	updatedAt = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
)

// family maps a product onto the family package that serves it, which is three
// packages for four products: the Gitea family serves Gitea and Forgejo.
func family(p spec.Product) forgeapi.Family {
	switch p {
	case spec.GitHub:
		return forgeapi.FamilyGitHub
	case spec.GitLab:
		return forgeapi.FamilyGitLab
	case spec.Gitea, spec.Forgejo:
		return forgeapi.FamilyGitea
	}
	return forgeapi.FamilyUnknown
}

// apiRoot is the path the API base URL adds under the test server, so that the path
// a request arrives at is the one the expectation table publishes: the table spells
// GitHub's routes with no prefix, which is that product's own dotcom addressing,
// and the other two with the v4 and v1 roots.
func apiRoot(p spec.Product) string {
	switch p {
	case spec.GitLab:
		return "/api/v4"
	case spec.Gitea, spec.Forgejo:
		return "/api/v1"
	case spec.GitHub:
	}
	return ""
}

// repoRef is the canonical repository reference, derived rather than allocated: the
// id is the prefix plus the hex of the lowercased canonical selector, which is what
// lets a consumer mint one from a git remote with no round trip.
func repoRef(p spec.Product) forgeapi.RepoRef {
	return forgeapi.RepoRef{
		ID:          forgeapi.RepoIDPrefix + hex.EncodeToString([]byte(strings.ToLower(selector))),
		Family:      family(p),
		Selector:    selector,
		DisplayPath: selector,
	}
}

// subject is what one case addresses: the canonical one offline, and the one the
// live lane's environment names live.
type subject struct {
	// issueInvalid is why the live issue variable names no issue it could
	// read, nil offline.
	issueInvalid error
	product      spec.Product
	ref          string
	file         string
	dir          string
	// history is the newest commits the file's history lists at ref, from a
	// default project or the HISTORY variable, nil where neither names it;
	// historyMore is whether older ones follow.
	history     []string
	historyMore bool
	// blob is the file's blob id at ref, a default project's, empty where the
	// lane names its own file.
	blob string
	// prefix starts every title and name a mutation gives, the run's own mark
	// live and empty offline.
	prefix string
	// owner is the login an owner case resolves: the namespace the live
	// repository sits in, since the offline login names no account live.
	owner string
	label string
	tag   string
	// source and target are the branches a pull request the case opens
	// merges from and into.
	source string
	target string
	// reviewer is the login a review request the case sends asks.
	reviewer string
	// issueUnnamed is why a live subject names no issue, empty offline.
	issueUnnamed string
	// preludeSent is the requests the case's prelude sent, as the wire
	// counted them.
	preludeSent int
	repo        forgeapi.RepoRef
	edit        forgeapi.RepoEdit
	issue       forgeapi.IssueRef
	pr          forgeapi.PRRef
	run         forgeapi.RunRef
	// forgeID is the repository's forge id, which a merge confirms.
	forgeID int64
	// ticket is the merge ticket a prelude's merge answered.
	ticket forgeapi.MergeTicket
	// live is whether the live lane's environment names the subject.
	live bool
}

// canonicalSubject is the subject every offline case addresses.
func canonicalSubject(p spec.Product) subject {
	return subject{
		product:  p,
		ref:      headSHA,
		file:     filePath,
		dir:      dirPath,
		owner:    owner,
		label:    labelName,
		tag:      releaseTag,
		source:   sourceBranch,
		target:   targetBranch,
		reviewer: "example-reviewer",
		repo:     repoRef(p),
		edit: forgeapi.RepoEdit{
			Description: new(repoDesc), Visibility: new(forgeapi.VisibilityPublic), Topics: &[]string{repoTopic}, DefaultBranch: new(targetBranch),
		},
		issue:   forgeapi.IssueRef{Number: issueNumber},
		pr:      forgeapi.PRRef{Number: prNumber},
		run:     forgeapi.RunRef{ID: runID},
		forgeID: repoForgeID,
	}
}

// liveSubject is the subject a live case addresses: what the environment
// names, and the product's default project where it names none.
func liveSubject(p spec.Product) subject {
	s := canonicalSubject(p)
	d := defaultSubjects[p]
	s.repo = liveRepo(p, env(p, "REPO", d.repo))
	if i := strings.LastIndex(s.repo.Selector, "/"); i > 0 {
		s.owner = s.repo.Selector[:i]
	}
	s.ref = env(p, "REF", d.ref)
	s.live = true
	s.reviewer = env(p, "REVIEWER", "")
	s.issue, s.issueUnnamed, s.issueInvalid = liveIssue(p)
	return s
}

// liveRepo is the reference to one repository a live case names by its
// selector, its id derived as a consumer derives one from a git remote.
func liveRepo(p spec.Product, sel string) forgeapi.RepoRef {
	return forgeapi.RepoRef{
		ID:          forgeapi.RepoIDPrefix + hex.EncodeToString([]byte(strings.ToLower(sel))),
		Family:      family(p),
		Selector:    sel,
		DisplayPath: sel,
	}
}

// liveIssue is the issue a live read of one issue addresses: the number the
// product's ISSUE variable names, and none where it is unset, with the
// reason, since no default project vouches for an issue at any number. A
// variable that is set and holds no positive number is an error rather than a
// reason to skip, since a lane that misnames its subject would otherwise pass
// having read nothing.
func liveIssue(p spec.Product) (forgeapi.IssueRef, string, error) {
	name := liveVar(p, "ISSUE")
	raw := os.Getenv(name)
	if raw == "" {
		return forgeapi.IssueRef{}, name + " is unset, so no issue is known to exist on the live subject to read", nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return forgeapi.IssueRef{}, "", fmt.Errorf("%s = %q, want the positive number of the issue the live reads address", name, raw)
	}
	return forgeapi.IssueRef{Number: n}, "", nil
}

// env reads one of the live lane's per-product variables.
func env(p spec.Product, suffix, fallback string) string {
	if v := os.Getenv(liveVar(p, suffix)); v != "" {
		return v
	}
	return fallback
}

// liveVar is one of the live lane's per-product variables, FORGEAPI_LIVE_ then
// the product then the variable's own name.
func liveVar(p spec.Product, name string) string {
	return "FORGEAPI_LIVE_" + strings.ToUpper(string(p)) + "_" + name
}

// defaultSubjects are one stable public project per product, its vendor's own,
// read where the environment names none, so an instance URL alone runs the
// lane; the URL keeps no default, since it is what opts a run into the
// network. Each pinned commit, path, blob and history was read from its
// instance on 2026-12-20, and each directory on the paths fits one listing page.
var defaultSubjects = map[spec.Product]defaultSubject{
	spec.GitHub: {
		repo: "github/gitignore", ref: "main",
		at: "fe629aa746a67d72ea3e0f7170a4f3e5cae95a5f", file: "Global/Linux.gitignore", dir: "Global",
		blob:    "bf62b878c1f32bef9cb6ff4d4fe2dbaab65b30f1",
		history: [3]string{"9fccd00c6cddfbe267d4c755476c6cf8d13777e6", "71558441e9df93c271ff3b07ea98ec064b775a06", "6c54172ecccf3acc74ad81fe0864a0f87b18329a"},
	},
	spec.GitLab: {
		repo: "gitlab-org/editor-extensions/gitlab-jetbrains-plugin", ref: "main",
		at: "fc236e1c58654fcf84f502be3a256bbf248c5a17", file: "src/main/resources/messages/GitLabBundle.properties", dir: "src/main/resources",
		blob:    "2da8ba8c3f9d92781943c447f81393211b2bd6a7",
		history: [3]string{"8ec028f7130f2617654240133b496d0d86ffc986", "f7a0ada4d960cddb055d27df90ead299f9e869bc", "48f2b183f420bbe59e03750cba4c11712b86cd3b"},
	},
	spec.Gitea: {
		repo: "gitea/runner", ref: "main",
		at: "38238b0168ff30b513b253bad8cb6037e37a7905", file: "docs/host-mode.md", dir: "docs",
		blob:    "a57886257e03209e2dfc72a15cb852a14bc3130b",
		history: [3]string{"fdd383b5c59a5c72c5c05ec61304797791c7f2ce", "645b17de721f20d2c9da75d02312962de6c5050d", "dcba546cb362b58571ded0a6de65c52dd018871f"},
	},
	spec.Forgejo: {
		repo: "forgejo/forgejo", ref: "forgejo",
		at: "6a127ba8f1d8fd91524c1576d66f4dea9cfccaf2", file: "docker/README.md", dir: "docker",
		blob:    "709623e29013e56a744d353ac50d73352e770205",
		history: [3]string{"743d1e34ac562a8a1c177f5d50c975df1495dd39", "476b9d1589248b7bca6fb0f01825bd6955318cb3", "f220286c007badb86ee3e7e81d70149ae3c23c4c"},
	},
}

// defaultSubject is one product's default project: its repository, the ref
// the reads resolve, and the commit, file and directory the path reads
// address where the FILE and DIR variables name none, so the paths and the
// file's history never move.
type defaultSubject struct {
	repo string
	ref  string
	// at is the pinned commit. On GitHub and GitLab it is a merge of a
	// branch that changed the file, whose history lists that branch's commit
	// and not the merge, as git log's default walk and the fakes do.
	at   string
	file string
	// blob is the file's blob id at at.
	blob string
	// dir is a directory on the file's path.
	dir string
	// history is the three newest commits the file's history lists at at;
	// older ones follow. GitLab's third is a merge whose file differs from
	// both parents, which the history lists, as the fake's walk does.
	history [3]string
}

// placeholderToken is the offline token, a placeholder rather than a secret.
const placeholderToken = "conformance-placeholder"

// static is conn carrying a [forgeapi.StaticSource] of token built for conn
// under opts, so the client must open with the same opts and family pin.
func static(conn forgeapi.Connection, token string, opts ...forgeapi.Option) (forgeapi.Connection, error) {
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(token), opts...)
	if err != nil {
		return forgeapi.Connection{}, err
	}
	conn.Credential = src
	return conn, nil
}

// unboundCredential is the placeholder token bound to no destination, for a
// case whose base [forgeapi.NewStaticSource] refuses, so that the refusal the
// case reads is Open's own.
type unboundCredential struct{}

func (unboundCredential) Token(context.Context) (string, error) { return placeholderToken, nil }
func (unboundCredential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (unboundCredential) State() forgeapi.CredState             { return forgeapi.CredValid }

// fixture is one case's offline wire: the provenance line and the routes the server
// answers.
type fixture struct {
	Provenance string `json:"//"`
	path       string
	Routes     []wire `json:"routes"`
	// detection is whether the fixture is Open's, whose walk sends the other
	// families' reads first ([foreignDetection]).
	detection bool
}

// wire is one recorded response, matched by method and path, or by being a GraphQL
// request at all where the table names a DOCUMENT rather than a route.
type wire struct {
	Headers map[string]string `json:"headers"`
	// Query holds a request to each key it names at that one value, or to
	// the key's absence where it names null, so a read whose pin rides its
	// query is answered only where the request carries it.
	Query map[string]*string `json:"query"`
	// Text is an answer that is not JSON, served byte for byte where Body is
	// absent: GitHub's commit id under its sha media type.
	Text   *string `json:"text"`
	Method string  `json:"method"`
	Path   string  `json:"path"`
	// Accept is the media type a request must name to be answered, where the
	// route answers another representation under it.
	Accept string `json:"accept"`
	// Paths are a table row's routes where it names two a call may reach in
	// either order; a row naming one is served at that path alone, so a family
	// sending the wrong one is not answered anyway. A segment spelled {}
	// matches any one: a route carrying an upstream id nothing published pins.
	Paths   []string        `json:"paths"`
	Body    json.RawMessage `json:"body"`
	Status  int             `json:"status"`
	Repeat  int             `json:"repeat"`
	GraphQL bool            `json:"graphql"`
}

// loadFixture reads one case's fixture and holds it to the provenance rule: a
// fixture with no line naming its source capture and the date that capture was read
// is refused rather than served, because a recording whose origin nobody stated is a
// hand-written body wearing a recording's authority.
func loadFixture(product spec.Product, method string) (fixture, error) {
	path := filepath.Join("testdata", strings.ToLower(string(product)), method+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		return fixture{}, fmt.Errorf("reading fixture: %w", err)
	}
	f, err := decodeFixture(path, b)
	if err != nil {
		return fixture{}, err
	}
	f.detection = method == connectionRead
	return f, nil
}

// decodeFixture is the fixture b holds, refusing a key the harness does not
// read, so a misspelled match field cannot leave a route matching more than
// its author declared.
func decodeFixture(path string, b []byte) (fixture, error) {
	var f fixture
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return fixture{}, fmt.Errorf("decoding %s: %w", path, err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fixture{}, fmt.Errorf("%s holds more than one JSON value", path)
	}
	f.path = path
	if err := f.checkProvenance(); err != nil {
		return fixture{}, err
	}
	if err := f.checkRoutes(); err != nil {
		return fixture{}, err
	}
	return f, nil
}

// checkRoutes refuses a fixture declaring no route, or a route declaring what
// the server would ignore or cannot match: a text beside a JSON body, an
// empty text, a text or a body other than null on a 204, a negative repeat,
// an accept, a text, a method or a path on a document, or a REST route
// naming no method or no path.
func (f fixture) checkRoutes() error {
	if len(f.Routes) == 0 {
		return fmt.Errorf("%s declares no route", f.path)
	}
	for i := range f.Routes {
		w := &f.Routes[i]
		switch {
		case w.Text != nil && len(w.Body) > 0:
			return fmt.Errorf("%s route %d answers both a text and a JSON body", f.path, i)
		case w.Text != nil && *w.Text == "":
			return fmt.Errorf("%s route %d answers an empty text, which no route answers", f.path, i)
		case w.Status == http.StatusNoContent && (w.Text != nil || len(w.Body) > 0 && string(w.Body) != "null"):
			return fmt.Errorf("%s route %d answers a text or a body on a 204, which carries none", f.path, i)
		case w.Repeat < 0:
			return fmt.Errorf("%s route %d repeats %d times", f.path, i, w.Repeat)
		case w.GraphQL && (w.Accept != "" || w.Text != nil || w.Method != "" || w.Path != "" || len(w.Paths) > 0 || w.Query != nil):
			return fmt.Errorf("%s route %d is a document and names an accept, a text, a method, a path or a query, which a document answer never matches on", f.path, i)
		case !w.GraphQL && (w.Method == "" || w.Path == "" && len(w.Paths) == 0):
			return fmt.Errorf("%s route %d names no method or no path, which no request matches", f.path, i)
		}
	}
	return nil
}

// checkProvenance holds the header comment to what it is for: naming the recording
// the fixture was cut from and the date that recording was read.
//
// It also holds it to being READABLE by whoever reads this repository. A fixture's
// provenance ships with the fixture, so a path under a working directory this
// repository does not carry is a line nobody can resolve, and naming the recording
// and its date says everything the provenance rule asks for without one.
func (f fixture) checkProvenance() error {
	switch {
	case f.Provenance == "":
		return fmt.Errorf("%s carries no provenance line under the %q key", f.path, "//")
	case !strings.Contains(f.Provenance, "cut from"):
		return fmt.Errorf("%s provenance %q does not name the recording it was cut from", f.path, f.Provenance)
	case !strings.Contains(f.Provenance, "read 20"):
		return fmt.Errorf("%s provenance %q names no read date", f.path, f.Provenance)
	case strings.Contains(f.Provenance, "/"):
		return fmt.Errorf("%s provenance %q carries a path, want the recording named: a reader of this repository cannot resolve one", f.path, f.Provenance)
	}
	return nil
}

// payload is the body a server writes for this route: none on a 204, whose status
// allows none, which the fixture spells as null to stay valid JSON, and the text
// where the route answers one.
func (w *wire) payload() []byte {
	switch {
	case w.Status == http.StatusNoContent:
		return nil
	case w.Text != nil:
		return []byte(*w.Text)
	}
	return w.Body
}

// declares reports whether the route names this request's form, whatever
// its accept and its uses left say: a document route any GraphQL document,
// a REST route its method and one of its paths.
func (w *wire) declares(r *http.Request, body []byte) bool {
	if w.GraphQL {
		return r.Method == http.MethodPost && isGraphQL(body)
	}
	got := r.URL.EscapedPath()
	return r.Method == w.Method && (w.Path != "" && pathMatches(w.Path, got) || slices.ContainsFunc(w.Paths, func(p string) bool { return pathMatches(p, got) }))
}

// matches reports whether one recorded response answers this request: a
// request it declares, under its accept and its query where it names them.
func (w *wire) matches(r *http.Request, body []byte) bool {
	return w.declares(r, body) && (w.Accept == "" || r.Header.Get("Accept") == w.Accept) && w.queryHolds(r.URL.RawQuery)
}

// queryHolds reports whether a raw query holds the route's pins; one that
// does not parse holds none, since a parse drops the pairs it cannot read.
func (w *wire) queryHolds(raw string) bool {
	got, err := url.ParseQuery(raw)
	if err != nil {
		return false
	}
	for key, want := range w.Query {
		values, present := got[key]
		switch {
		case want == nil && present, want != nil && !slices.Equal(values, []string{*want}):
			return false
		}
	}
	return true
}

func TestAQueryPinHoldsOnlyAWellFormedRequest(t *testing.T) {
	ref := "abc"
	w := wire{Method: http.MethodGet, Path: "/x", Query: map[string]*string{"ref": &ref, "path": nil}}
	for raw, want := range map[string]bool{
		"ref=abc":            true,
		"ref=abc&per_page=2": true,
		"":                   false,
		"ref=other":          false,
		"ref=abc&ref=abc":    false,
		"ref=abc&path=docs":  false,
		"ref=abc&path=":      false,
		"ref=abc&path=%zz":   false,
		"ref=abc&ref=%zz":    false,
	} {
		r := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/x", RawQuery: raw}}
		if got := w.matches(r, nil); got != want {
			t.Errorf("matches(GET /x?%s) = %v, want %v", raw, got, want)
		}
	}
}

// pathMatches compares a route against an arriving path, segment by segment, with
// {} matching any one segment. The arriving path is the ESCAPED one, so a family
// that sends GitLab's namespace selector as a numeric id rather than as the encoded
// path fails the match rather than passing it silently.
func pathMatches(route, got string) bool {
	rs := strings.Split(route, "/")
	gs := strings.Split(got, "/")
	if len(rs) != len(gs) {
		return false
	}
	for i := range rs {
		if rs[i] != "{}" && rs[i] != gs[i] {
			return false
		}
	}
	return true
}

// isGraphQL reports whether a request body is a GraphQL request, which is how a
// document is recognized: the table names the DOCUMENT and neither GraphQL product
// has one endpoint path to fix, so a path expectation here would be an
// invention.
func isGraphQL(body []byte) bool {
	var probe struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return false
	}
	return probe.Query != ""
}

// departureFor returns the table's departure row for one field path of one entry,
// expanding the collapsed row spelling the table uses for a RUN of fields.
func departureFor(e *spec.Entry, path string) (spec.Departure, bool) {
	for _, d := range e.Departures {
		if slices.Contains(coveredPaths(d.Field), path) {
			return d, true
		}
	}
	return spec.Departure{}, false
}

// checkRuns are the ordered runs of count fields a collapsed departure row can
// name, in the order the exported surface declares them: a row reading
// "ChecksPassing .. ChecksTotal" covers every member between its two endpoints, so
// the expansion has to know the order rather than guess it.
var checkRuns = [][]string{
	{"ChecksPassing", "ChecksFailing", "ChecksPending", "ChecksNeutral", "ChecksUnknown", "ChecksTotal"},
	{"Passing", "Failing", "Pending", "Neutral", "Unknown", "Total"},
	{"Approvals", "ChangesRequested"},
}

// coveredPaths returns every field path one departure row covers: itself, or the run
// it names. An unrecognized range is returned as itself, so it matches no declared
// path and stays reported as an uncovered departure rather than silently matching
// one.
func coveredPaths(field string) []string {
	from, to, ok := strings.Cut(field, " .. ")
	if !ok {
		return []string{field}
	}
	prefix, start := "", from
	if i := strings.LastIndex(from, "."); i >= 0 {
		prefix, start = from[:i+1], from[i+1:]
	}
	for _, run := range checkRuns {
		i, j := indexOf(run, start), indexOf(run, to)
		if i < 0 || j < i {
			continue
		}
		out := make([]string, 0, j-i+1)
		for _, name := range run[i : j+1] {
			out = append(out, prefix+name)
		}
		return out
	}
	return []string{field}
}

func indexOf(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}

// boundedField is a departure row holding on some major versions only: its
// path, then "before" or "from", then the major the departure ends or starts
// at. No other comma form is read, so a row naming an option or an earlier
// answer stays the literal it is.
var boundedField = regexp.MustCompile(`^(.+), (before|from) ([0-9]+)$`)

// atVersion is e as an instance at major answers it: each bounded row in range
// becomes its bare path and each one out of range is dropped. An unknown
// version, major 0, is read as the oldest, so a before row holds there and a
// from row does not.
func atVersion(e spec.Entry, major int) spec.Entry {
	rows := make([]spec.Departure, 0, len(e.Departures))
	for _, d := range e.Departures {
		m := boundedField.FindStringSubmatch(d.Field)
		if m == nil {
			rows = append(rows, d)
			continue
		}
		bound, err := strconv.Atoi(m[3])
		if err != nil {
			rows = append(rows, d)
			continue
		}
		if (m[2] == "before") == (major < bound) {
			d.Field = m[1]
			rows = append(rows, d)
		}
	}
	e.Departures = rows
	return e
}

// bareField is a departure field with its version bound taken off, the field
// itself where it carries none.
func bareField(field string) string {
	if m := boundedField.FindStringSubmatch(field); m != nil {
		return m[1]
	}
	return field
}

// versionMajor is the major of a Gitea-family version string, the digits
// before its first dot: 28 for 28.0.0, 1 for 1.27.0, 16 for
// 16.0.5+gitea-1.22.0. It is 0 for a string that opens with no number.
func versionMajor(version string) int {
	head, _, _ := strings.Cut(version, ".")
	major, err := strconv.Atoi(head)
	if err != nil || major < 0 {
		return 0
	}
	return major
}

// fixtureMajor is the major version a fixture's GET /api/v1/version answers on
// the Gitea family, and 0 where it records no such read or another family
// serves it.
func fixtureMajor(p spec.Product, f fixture) int {
	if family(p) != forgeapi.FamilyGitea {
		return 0
	}
	route := apiRoot(p) + "/version"
	for i := range f.Routes {
		w := &f.Routes[i]
		if w.Method != http.MethodGet || (w.Path != route && !slices.Contains(w.Paths, route)) {
			continue
		}
		var body struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(w.Body, &body) == nil {
			return versionMajor(body.Version)
		}
	}
	return 0
}

// price is what one entry's published request count comes to on the canonical
// fixture, whose every list carries one item: the call's own figure plus the
// per-item figure for the products whose list rows carry no check state and cost one
// read each, failed attempts included, the per-name figure for the label names the
// call named, and each ceiling above the high end.
func price(e *spec.Entry, items, names int) (low, high int) {
	r := e.Requests
	return r.Min + r.PerItem*items + r.PerName*names,
		r.Max + (r.PerItem+r.PerItemCeiling)*items + (r.PerName+r.PerNameCeiling)*names
}

// wanted is what one of the table's request facts expects on the wire: the literal
// a query parameter must carry.
func wanted(s *spec.Sent) (string, bool) {
	switch s.Holds {
	case spec.HoldsLiteral:
		return s.Value, true
	case spec.HoldsNothing:
	}
	return "", false
}

// foreignDetection reports whether r is another family's detection read that
// Open's walk sends before product p's own: GitLab's metadata read on every
// other product, and GitHub's on the Gitea family. Each is answered 404 with no
// witness, which ends that family's read.
func foreignDetection(r *http.Request, p spec.Product) bool {
	path := r.URL.Path
	switch p {
	case spec.GitHub:
		return strings.HasSuffix(path, "/metadata")
	case spec.Gitea, spec.Forgejo:
		return strings.HasSuffix(path, "/metadata") || strings.HasSuffix(path, "/meta")
	case spec.GitLab:
	}
	return false
}

// guard runs one operation and turns a panic into an error naming it, so an
// implementation whose methods panic fails each case in turn rather than aborting
// the whole suite at the first one.
func guard[T any](fn func() (T, error)) (v T, err error) {
	defer func() {
		if p := recover(); p != nil {
			var zero T
			v, err = zero, fmt.Errorf("panicked: %v", p)
		}
	}()
	return fn()
}

// answerWitness answers the Gitea family's witness exchange, which a pinned
// client sends in Open, where a case's own routes do not: Forgejo's version
// body, or Gitea's markerless body and the 404 Gitea answers on Forgejo's own
// version route; and Gitea's API document, which a walk reads. It reports
// whether it answered.
func answerWitness(w http.ResponseWriter, r *http.Request, p spec.Product) bool {
	if r.Method != http.MethodGet {
		return false
	}
	status := http.StatusOK
	var body string
	switch path := r.URL.Path; {
	case p == spec.Forgejo && strings.HasSuffix(path, "/api/v1/version"):
		body = `{"version":"11.0.0+gitea-1.22.0"}`
	case p == spec.Gitea && strings.HasSuffix(path, "/api/v1/version"):
		body = `{"version":"1.22.0"}`
	case p == spec.Gitea && strings.HasSuffix(path, "/api/forgejo/v1/version"):
		status, body = http.StatusNotFound, `{"message":"not found"}`
	case p == spec.Gitea && strings.HasSuffix(path, "/swagger.v1.json"):
		body = `{"info":{"title":"Gitea API"},"paths":{}}`
	default:
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
	return true
}

// witness sets the header the product sends on every answer, the one a
// pinned GitHub or GitLab connection must find on its first answer.
func witness(h http.Header, p spec.Product) {
	switch p {
	case spec.GitHub:
		h.Set("X-Github-Request-Id", "EXAMPLE:REQUEST:ID")
	case spec.GitLab:
		h.Set("X-Gitlab-Meta", `{"correlation_id":"example-correlation-id","version":"1"}`)
	case spec.Gitea, spec.Forgejo:
	}
}

// baseTable is the spec table's root entries; an extension's cases live in
// its own package, which the root's slice gate runs without.
func baseTable() []spec.Entry {
	var out []spec.Entry
	for i := range spec.Table {
		if spec.Table[i].Package == "" {
			out = append(out, spec.Table[i])
		}
	}
	return out
}
