package githubtest

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Apps is a [Fake]'s GitHub App state: the App, its installations, the
// installation tokens it mints and the manifest codes it converts, in the
// shapes GitHub's REST pages document
// (https://docs.github.com/en/rest/apps/apps,
// https://docs.github.com/en/rest/apps/installations).
type Apps struct {
	f         *Fake
	tokens    map[string]grant
	manifests map[string]Manifest
	installs  []Installation
	app       App
	mu        sync.Mutex
	minted    int
}

// App is the GitHub App GET /app answers under the App's JWT.
type App struct {
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Permissions map[string]string
	Events      []string
	Slug        string
	Name        string
	ClientID    string
	Description string
	ExternalURL string
	Owner       forgeapi.Owner
	ID          int64
}

// Installation is one installation of the App an [Apps] serves.
type Installation struct {
	// CreatedAt is the installation's created_at, and its updated_at until
	// a suspension changes it.
	CreatedAt time.Time
	// SuspendedAt is when the installation was suspended, zero while it is
	// not.
	SuspendedAt time.Time
	// Permissions maps each permission the installation holds to its level;
	// nil holds metadata read.
	Permissions map[string]string
	// Repos are the ids of the repositories a Selected installation reaches.
	Repos []int64
	// Events are the webhook events the installation subscribes to.
	Events []string
	// Account is the account the App is installed on, whose repositories
	// [Fake.AddRepo] added the installation reaches.
	Account forgeapi.Owner
	ID      int64
	// Selected reports that the installation reaches only Repos, GitHub's
	// repository_selection "selected"; false reaches every repository
	// Account owns, "all".
	Selected bool
}

// Manifest is what converting one manifest code answers: the App it
// created and the App's three secrets.
type Manifest struct {
	PEM           string
	ClientSecret  string
	WebhookSecret string
	App           App
}

// grant is one minted token's reach: its installation, the ids of the
// repositories it was narrowed to, nil for the installation's whole reach,
// and the permissions it was minted with.
type grant struct {
	permissions  map[string]string
	repos        []int64
	installation int64
}

// tokenRequest is the body of a token request:
// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
type tokenRequest struct {
	Permissions   map[string]string `json:"permissions"`
	Repositories  []string          `json:"repositories"`
	RepositoryIDs []int64           `json:"repository_ids"`
}

// SetApp makes a copy of app the App GET /app answers, which every
// installation names.
func (a *Apps) SetApp(app *App) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.app = *app
	a.app.Permissions, a.app.Events = maps.Clone(app.Permissions), slices.Clone(app.Events)
}

// AddInstallation adds a copy of in, which the App's installation routes
// and GET /user/installations answer and which mints installation tokens
// at POST /app/installations/{installation_id}/access_tokens.
func (a *Apps) AddInstallation(in *Installation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.installs = append(a.installs, held(in))
}

func held(in *Installation) Installation {
	out := *in
	out.Permissions, out.Repos, out.Events = maps.Clone(in.Permissions), slices.Clone(in.Repos), slices.Clone(in.Events)
	return out
}

// Installation is a copy of installation id as the fake holds it now, false
// where it holds none, as after a delete.
func (a *Apps) Installation(id int64) (Installation, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.installs, func(in Installation) bool { return in.ID == id })
	if i < 0 {
		return Installation{}, false
	}
	return held(&a.installs[i]), true
}

// AddManifest makes code convert once to a copy of m at
// POST /app-manifests/{code}/conversions; a spent code answers 404.
func (a *Apps) AddManifest(code string, m *Manifest) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.manifests == nil {
		a.manifests = map[string]Manifest{}
	}
	out := *m
	out.App.Permissions, out.App.Events = maps.Clone(m.App.Permissions), slices.Clone(m.App.Events)
	a.manifests[code] = out
}

// Minted is how many installation tokens the fake has minted.
func (a *Apps) Minted() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.minted
}

func (a *Apps) routes(m *seam.Mux) {
	const installation = "/app/installations/{installation_id}"
	const userRepos = "/user/installations/{installation_id}/repositories"
	m.HandleFunc("POST "+installation+"/access_tokens", appJWT(a.mint))
	m.HandleFunc("GET /app", appJWT(a.readApp))
	m.HandleFunc("GET /app/installations", appJWT(a.listInstallations))
	m.HandleFunc("GET "+installation, appJWT(a.readInstallation))
	m.HandleFunc("DELETE "+installation, appJWT(a.deleteInstallation))
	m.HandleFunc("PUT "+installation+"/suspended", appJWT(a.suspend(true)))
	m.HandleFunc("DELETE "+installation+"/suspended", appJWT(a.suspend(false)))
	m.HandleFunc("GET /repos/{owner}/{repo}/installation", appJWT(a.repoInstallation))
	m.HandleFunc("GET /installation/repositories", a.inventory)
	m.HandleFunc("GET /user/installations", authed(a.userInstallations))
	m.HandleFunc("GET "+userRepos, authed(a.userRepos))
	m.HandleFunc("PUT "+userRepos+"/{repository_id}", authed(a.userRepo(true)))
	m.HandleFunc("DELETE "+userRepos+"/{repository_id}", authed(a.userRepo(false)))
	m.HandleFunc("POST /app-manifests/{code}/conversions", a.convert)
}

// appJWT answers a request whose Authorization is not a bearer JWT 401, as
// GitHub answers an App route sent anything but the App's JWT.
func appJWT(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !bearerJWT(r.Header.Get("Authorization")) {
			raw(w, http.StatusUnauthorized, `{"message":"A JSON web token could not be decoded","documentation_url":"https://docs.github.com/rest","status":"401"}`)
			return
		}
		next(w, r)
	}
}

// bearerJWT reports whether auth is the Bearer scheme and a token of three
// non-empty dot-separated parts.
func bearerJWT(auth string) bool {
	tok, scheme := tokenOf(auth)
	if scheme != schemeBearer {
		return false
	}
	parts, part := 0, 0
	for _, c := range tok + "." {
		if c != '.' {
			part++
			continue
		}
		if part == 0 {
			return false
		}
		parts, part = parts+1, 0
	}
	return parts == 3
}

func (a *Apps) installation(id string) (Installation, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return Installation{}, false
	}
	return a.Installation(n)
}

// reach is the repositories installation in reaches, in the order f holds
// them.
func (f *Fake) reach(in *Installation) []Repo {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Repo
	for i := range f.repos {
		r := &f.repos[i]
		if r.Owner.Login == in.Account.Login && (!in.Selected || slices.Contains(in.Repos, r.ID)) {
			out = append(out, *r)
		}
	}
	return out
}

// Authorization schemes GitHub reads a token under.
const (
	schemeBearer = "bearer"
	schemeToken  = "token"
)

// tokenOf is the credential auth carries and its scheme, lower case: a
// token under the Bearer or the token scheme, the scheme in any case and
// the token past one or more spaces (RFC 9110, section 11.1), as GitHub
// reads one; auth whole under another scheme; "" for no credential.
func tokenOf(auth string) (token, scheme string) {
	for _, s := range [...]string{schemeBearer, schemeToken} {
		if len(auth) >= len(s) && seam.FoldASCII(auth[:len(s)]) == s && (len(auth) == len(s) || auth[len(s)] == ' ') {
			rest := auth[len(s):]
			for rest != "" && rest[0] == ' ' {
				rest = rest[1:]
			}
			return rest, s
		}
	}
	return auth, ""
}

// grantOf is the reach of the installation token auth carries, false where
// it carries none the fake minted.
func (a *Apps) grantOf(auth string) (grant, bool) {
	tok, scheme := tokenOf(auth)
	if scheme == "" || tok == "" {
		return grant{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	g, ok := a.tokens[tok]
	return g, ok
}

// granted is the repositories g's token reaches: its installation's, cut
// to the ones it was narrowed to.
func (a *Apps) granted(g grant) []Repo {
	in, ok := a.Installation(g.installation)
	if !ok {
		return nil
	}
	reach := a.f.reach(&in)
	if g.repos != nil {
		reach = slices.DeleteFunc(reach, func(r Repo) bool { return !slices.Contains(g.repos, r.ID) })
	}
	return reach
}

// holds reports whether g's token reaches repository id.
func (a *Apps) holds(g grant, id int64) bool {
	return slices.ContainsFunc(a.granted(g), func(r Repo) bool { return r.ID == id })
}

// mint answers a token request: the permissions asked for, or the
// installation's own, over the repositories named, which answer
// repository_selection "selected", or every one the installation reaches,
// which answer its own selection. A name or id outside the installation's
// reach, or a permission above the installation's level, answers 422.
func (a *Apps) mint(w http.ResponseWriter, r *http.Request) {
	in, ok := a.installation(r.PathValue("installation_id"))
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	var req tokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		raw(w, http.StatusBadRequest, errorBody(http.StatusBadRequest))
		return
	}
	reach := a.f.reach(&in)
	named := make([]map[string]any, 0, len(req.Repositories)+len(req.RepositoryIDs))
	var ids []int64
	for _, name := range req.Repositories {
		i := slices.IndexFunc(reach, func(x Repo) bool { return seam.FoldASCII(x.Name) == seam.FoldASCII(name) })
		if i < 0 {
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		}
		named, ids = append(named, tokenRepo(&reach[i])), append(ids, reach[i].ID)
	}
	for _, id := range req.RepositoryIDs {
		i := slices.IndexFunc(reach, func(x Repo) bool { return x.ID == id })
		if i < 0 {
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		}
		named, ids = append(named, tokenRepo(&reach[i])), append(ids, id)
	}
	perms := req.Permissions
	if perms == nil {
		perms = permissionsOf(&in)
	}
	if !grantsAll(&in, perms) {
		raw(w, http.StatusUnprocessableEntity, `{"message":"The permissions requested are not granted to this installation.","documentation_url":"https://docs.github.com/rest/apps/apps#create-an-installation-access-token-for-an-app","status":"422"}`)
		return
	}
	selection := valueAll
	if in.Selected || len(named) > 0 {
		selection = valueSelected
	}
	a.mu.Lock()
	a.minted++
	tok := "ghs_fake" + strconv.Itoa(a.minted)
	if a.tokens == nil {
		a.tokens = map[string]grant{}
	}
	a.tokens[tok] = grant{installation: in.ID, repos: ids, permissions: maps.Clone(perms)}
	a.mu.Unlock()
	answer := map[string]any{
		"token":                tok,
		"expires_at":           time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		keyPermissions:         perms,
		"repository_selection": selection,
	}
	if len(named) > 0 {
		answer[keyRepositories] = named
	}
	sendAt(w, http.StatusCreated, answer)
}

// sendAt answers v as JSON at status.
func sendAt(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		raw(w, http.StatusInternalServerError, errorBody(http.StatusInternalServerError))
		return
	}
	raw(w, status, string(body))
}

// GitHub's permission levels, each holding the ones before it.
const (
	levelRead  = "read"
	levelWrite = "write"
	levelAdmin = "admin"
)

var levels = map[string]int{levelRead: 1, levelWrite: 2, levelAdmin: 3}

// grantsAll reports whether in holds every permission asked at the level
// asked or above.
func grantsAll(in *Installation, asked map[string]string) bool {
	held := permissionsOf(in)
	for name, level := range asked {
		if levels[level] == 0 || levels[level] > levels[held[name]] {
			return false
		}
	}
	return true
}

// permissionsOf is in's permissions with metadata read, which GitHub grants
// every installation and only read
// (https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/choosing-permissions-for-a-github-app).
func permissionsOf(in *Installation) map[string]string {
	held := maps.Clone(in.Permissions)
	if held == nil {
		held = map[string]string{}
	}
	held["metadata"] = levelRead
	return held
}

// tokenRepo is the repository record a token's answer lists.
func tokenRepo(r *Repo) map[string]any {
	return map[string]any{keyID: r.ID, keyName: r.Name, keyFullName: r.Owner.Login + "/" + r.Name, valuePrivate: r.Private}
}

// appPage is the App's page: under /apps on github.com and /github-apps on
// GHES.
func (a *Apps) appPage(slug string) string {
	if a.f.product == forgeapi.ProductGHES {
		return a.f.web + "/github-apps/" + slug
	}
	return a.f.web + "/apps/" + slug
}

// appRecord is GitHub's integration record of app.
func (a *Apps) appRecord(app *App, installations int) map[string]any {
	perms := app.Permissions
	if perms == nil {
		perms = map[string]string{"metadata": levelRead}
	}
	return map[string]any{
		keyID: app.ID, "slug": app.Slug, "client_id": app.ClientID, "owner": a.f.ownerRecord(&app.Owner),
		keyName: app.Name, keyDescription: app.Description, "external_url": app.ExternalURL,
		keyWebURL: a.appPage(app.Slug), keyCreatedAt: stamp(app.CreatedAt), keyUpdatedAt: stamp(app.UpdatedAt),
		keyPermissions: perms, "events": append([]string{}, app.Events...), "installations_count": installations,
	}
}

func (a *Apps) readApp(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	app, n := a.app, len(a.installs)
	a.mu.Unlock()
	if app.ID == 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, a.appRecord(&app, n))
}

// installationRecord is GitHub's installation record of in.
func (a *Apps) installationRecord(in *Installation) map[string]any {
	a.mu.Lock()
	app := a.app
	a.mu.Unlock()
	id := strconv.FormatInt(in.ID, 10)
	selection, page := valueAll, a.f.web+"/settings/installations/"+id
	if in.Selected {
		selection = valueSelected
	}
	if in.Account.Kind == forgeapi.OwnerOrg {
		page = a.f.web + "/organizations/" + in.Account.Login + "/settings/installations/" + id
	}
	updated := in.CreatedAt
	if !in.SuspendedAt.IsZero() {
		updated = in.SuspendedAt
	}
	return map[string]any{
		keyID: in.ID, "account": a.f.ownerRecord(&in.Account), "repository_selection": selection,
		"access_tokens_url": a.f.APIURL() + "/app/installations/" + id + "/access_tokens",
		"repositories_url":  a.f.APIURL() + "/installation/repositories", keyWebURL: page,
		"app_id": app.ID, "app_slug": app.Slug, "client_id": app.ClientID,
		"target_id": in.Account.ForgeID, "target_type": typeOf(in.Account.Kind),
		keyPermissions: permissionsOf(in), "events": append([]string{}, in.Events...),
		keyCreatedAt: stamp(in.CreatedAt), keyUpdatedAt: stamp(updated),
		"single_file_name": nil, "suspended_by": nil, "suspended_at": stamp(in.SuspendedAt),
	}
}

// installationRows is a page of every installation the fake holds, under
// r's paging.
func (a *Apps) installationRows(w http.ResponseWriter, r *http.Request) []map[string]any {
	a.mu.Lock()
	installs := slices.Clone(a.installs)
	a.mu.Unlock()
	rows := make([]map[string]any, 0, len(installs))
	for i := range installs {
		rows = append(rows, a.installationRecord(&installs[i]))
	}
	return append([]map[string]any{}, paged(w, r, rows)...)
}

func (a *Apps) listInstallations(w http.ResponseWriter, r *http.Request) {
	send(w, a.installationRows(w, r))
}

// userInstallations answers an App user token's installations: every one
// the fake holds.
func (a *Apps) userInstallations(w http.ResponseWriter, r *http.Request) {
	rows := a.installationRows(w, r)
	a.mu.Lock()
	total := len(a.installs)
	a.mu.Unlock()
	send(w, map[string]any{"total_count": total, "installations": rows})
}

func (a *Apps) readInstallation(w http.ResponseWriter, r *http.Request) {
	in, ok := a.installation(r.PathValue("installation_id"))
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, a.installationRecord(&in))
}

// repoInstallation answers the installation that reaches repository
// {owner}/{repo}, and 404 where none does.
func (a *Apps) repoInstallation(w http.ResponseWriter, r *http.Request) {
	owner, name := r.PathValue("owner"), r.PathValue("repo")
	a.mu.Lock()
	installs := slices.Clone(a.installs)
	a.mu.Unlock()
	for i := range installs {
		if slices.ContainsFunc(a.f.reach(&installs[i]), func(x Repo) bool { return x.Owner.Login == owner && x.Name == name }) {
			send(w, a.installationRecord(&installs[i]))
			return
		}
	}
	raw(w, http.StatusNotFound, notFoundBody)
}

func (a *Apps) deleteInstallation(w http.ResponseWriter, r *http.Request) {
	in, ok := a.installation(r.PathValue("installation_id"))
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	a.mu.Lock()
	a.installs = slices.DeleteFunc(a.installs, func(x Installation) bool { return x.ID == in.ID })
	a.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// suspend sets or clears an installation's suspension.
func (a *Apps) suspend(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in, ok := a.installation(r.PathValue("installation_id"))
		if !ok {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		at := time.Time{}
		if on {
			at = time.Now().UTC().Truncate(time.Second)
		}
		a.update(in.ID, func(x *Installation) { x.SuspendedAt = at })
		w.WriteHeader(http.StatusNoContent)
	}
}

// update applies change to installation id.
func (a *Apps) update(id int64, change func(*Installation)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i := slices.IndexFunc(a.installs, func(x Installation) bool { return x.ID == id }); i >= 0 {
		change(&a.installs[i])
	}
}

// repoPage answers the repositories rows, paged under r, with their total
// and, where selection is not empty, the installation's selection.
func (a *Apps) repoPage(w http.ResponseWriter, r *http.Request, rows []Repo, selection string) {
	records := make([]map[string]any, 0, len(rows))
	for i := range rows {
		records = append(records, a.f.repoRecord(&rows[i], true))
	}
	answer := map[string]any{"total_count": len(records), keyRepositories: append([]map[string]any{}, paged(w, r, records)...)}
	if selection != "" {
		answer["repository_selection"] = selection
	}
	send(w, answer)
}

// inventory answers an installation token's repositories: its whole grant,
// or the repositories it was narrowed to. Any other token answers 403.
func (a *Apps) inventory(w http.ResponseWriter, r *http.Request) {
	g, ok := a.grantOf(r.Header.Get("Authorization"))
	if !ok {
		raw(w, http.StatusForbidden, errorBody(http.StatusForbidden))
		return
	}
	a.repoPage(w, r, a.granted(g), "")
}

func (a *Apps) userRepos(w http.ResponseWriter, r *http.Request) {
	in, ok := a.installation(r.PathValue("installation_id"))
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	selection := valueAll
	if in.Selected {
		selection = valueSelected
	}
	a.repoPage(w, r, a.f.reach(&in), selection)
}

// userRepo adds a repository of the installation's account to a selected
// installation, or removes one. Removing one from an installation on every
// repository, or its last, answers 422, as GitHub documents
// (https://docs.github.com/en/rest/apps/installations#remove-a-repository-from-an-app-installation).
func (a *Apps) userRepo(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in, ok := a.installation(r.PathValue("installation_id"))
		id, err := strconv.ParseInt(r.PathValue("repository_id"), 10, 64)
		if !ok || err != nil || !a.f.owns(&in.Account, id) {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		switch {
		case add && in.Selected && !slices.Contains(in.Repos, id):
			a.update(in.ID, func(x *Installation) { x.Repos = append(x.Repos, id) })
		case !add && (!in.Selected || len(in.Repos) == 1 && in.Repos[0] == id):
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		case !add:
			a.update(in.ID, func(x *Installation) { x.Repos = slices.DeleteFunc(x.Repos, func(n int64) bool { return n == id }) })
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// owns reports whether account owns repository id.
func (f *Fake) owns(account *forgeapi.Owner, id int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.repos, func(r Repo) bool { return r.ID == id && r.Owner.Login == account.Login })
}

// convert answers a manifest code once with the App it created and its
// secrets, and a spent or unknown code 404.
func (a *Apps) convert(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	a.mu.Lock()
	m, ok := a.manifests[code]
	delete(a.manifests, code)
	a.mu.Unlock()
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	rec := a.appRecord(&m.App, 0)
	delete(rec, "installations_count")
	rec["client_secret"], rec["webhook_secret"], rec["pem"] = m.ClientSecret, m.WebhookSecret, m.PEM
	sendAt(w, http.StatusCreated, rec)
}
