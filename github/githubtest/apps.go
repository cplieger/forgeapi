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
)

// Apps is a [Fake]'s GitHub App state: the App's installations and the
// installation tokens it mints, in the shapes GitHub's REST pages document
// (https://docs.github.com/en/rest/apps/apps).
type Apps struct {
	f        *Fake
	installs []Installation
	mu       sync.Mutex
	minted   int
}

// Installation is one installation of the App an [Apps] serves.
type Installation struct {
	// Permissions maps each permission the installation holds to its level;
	// nil holds metadata read.
	Permissions map[string]string
	// Repos are the ids of the repositories a Selected installation reaches.
	Repos []int64
	// Account is the account the App is installed on, whose repositories
	// [Fake.AddRepo] added the installation reaches.
	Account forgeapi.Owner
	ID      int64
	// Selected reports that the installation reaches only Repos, GitHub's
	// repository_selection "selected"; false reaches every repository
	// Account owns, "all".
	Selected bool
}

// tokenRequest is the body of a token request:
// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
type tokenRequest struct {
	Permissions   map[string]string `json:"permissions"`
	Repositories  []string          `json:"repositories"`
	RepositoryIDs []int64           `json:"repository_ids"`
}

// AddInstallation adds a copy of in, which mints installation tokens at
// POST /app/installations/{installation_id}/access_tokens.
func (a *Apps) AddInstallation(in *Installation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	held := *in
	held.Permissions, held.Repos = maps.Clone(in.Permissions), slices.Clone(in.Repos)
	a.installs = append(a.installs, held)
}

// Minted is how many installation tokens the fake has minted.
func (a *Apps) Minted() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.minted
}

func (a *Apps) routes(m *http.ServeMux) {
	m.HandleFunc("POST /app/installations/{installation_id}/access_tokens", appJWT(a.mint))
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

// bearerJWT reports whether auth is "Bearer " and a token of three
// non-empty dot-separated parts.
func bearerJWT(auth string) bool {
	const prefix = "Bearer "
	if len(auth) <= len(prefix) || auth[:len(prefix)] != prefix {
		return false
	}
	parts, part := 0, 0
	for _, c := range auth[len(prefix):] + "." {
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
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.installs {
		if strconv.FormatInt(a.installs[i].ID, 10) == id {
			return a.installs[i], true
		}
	}
	return Installation{}, false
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

// mint answers a token request: the permissions asked for, or the
// installation's own, over the repositories named, which answer
// repository_selection "selected", or every one the installation reaches,
// which answer its own selection. A name or id outside the installation's
// reach answers 422.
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
	for _, name := range req.Repositories {
		i := slices.IndexFunc(reach, func(x Repo) bool { return x.Name == name })
		if i < 0 {
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		}
		named = append(named, tokenRepo(&reach[i]))
	}
	for _, id := range req.RepositoryIDs {
		i := slices.IndexFunc(reach, func(x Repo) bool { return x.ID == id })
		if i < 0 {
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		}
		named = append(named, tokenRepo(&reach[i]))
	}
	perms := req.Permissions
	if perms == nil {
		perms = in.Permissions
	}
	if perms == nil {
		perms = map[string]string{"metadata": "read"}
	}
	selection := valueAll
	if in.Selected || len(named) > 0 {
		selection = valueSelected
	}
	a.mu.Lock()
	a.minted++
	n := a.minted
	a.mu.Unlock()
	answer := map[string]any{
		"token":                "ghs_fake" + strconv.Itoa(n),
		"expires_at":           time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		"permissions":          perms,
		"repository_selection": selection,
	}
	if len(named) > 0 {
		answer["repositories"] = named
	}
	body, err := json.Marshal(answer)
	if err != nil {
		raw(w, http.StatusInternalServerError, errorBody(http.StatusInternalServerError))
		return
	}
	raw(w, http.StatusCreated, string(body))
}

// tokenRepo is the repository record a token's answer lists.
func tokenRepo(r *Repo) map[string]any {
	return map[string]any{keyID: r.ID, keyName: r.Name, keyFullName: r.Owner.Login + "/" + r.Name, valuePrivate: r.Private}
}
