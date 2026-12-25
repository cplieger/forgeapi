package githubtest

import (
	"cmp"
	"encoding/base64"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// AlertClass is the route segment of one class of security alerts.
type AlertClass string

// The three alert classes
// (https://docs.github.com/en/rest/code-scanning/code-scanning,
// https://docs.github.com/en/rest/dependabot/alerts,
// https://docs.github.com/en/rest/secret-scanning/secret-scanning).
const (
	AlertCode       AlertClass = "code-scanning"
	AlertDependabot AlertClass = "dependabot"
	AlertSecret     AlertClass = "secret-scanning"
)

// Security is the repositories' security alerts a [Fake] serves: each alert
// as the record GitHub answers, listed newest first under the list's state
// filter, Dependabot's paged by an after cursor and the others by page, and
// a secret alert's "secret" member left out where the request sends
// hide_secret=true.
type Security struct {
	alerts map[alertKey][]map[string]any
	fails  map[pageKey]int
	mu     sync.Mutex
}

type alertKey struct {
	repo  string
	class AlertClass
}

type pageKey struct {
	alertKey
	page int
}

// Add stores record, one alert of class in repo ("owner/name") as GitHub
// answers it, its "number" naming it; a record of a number already held
// replaces it.
func (s *Security) Add(repo string, class AlertClass, record map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.alerts == nil {
		s.alerts = map[alertKey][]map[string]any{}
	}
	key := alertKey{repo, class}
	held := slices.DeleteFunc(s.alerts[key], func(r map[string]any) bool { return number(r) == number(record) })
	s.alerts[key] = append(held, maps.Clone(record))
}

// SetState sets the "state" of alert number of class in repo, as a
// dismissal, a fix or a reopening does.
func (s *Security) SetState(repo string, class AlertClass, num int, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.alerts[alertKey{repo, class}] {
		if number(r) == num {
			r[keyState] = state
		}
	}
}

// FailPage makes page of class's list in repo, counted from 1, answer
// status with GitHub's error body.
func (s *Security) FailPage(repo string, class AlertClass, page, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails == nil {
		s.fails = map[pageKey]int{}
	}
	s.fails[pageKey{alertKey{repo, class}, page}] = status
}

func number(r map[string]any) int {
	switch n := r[keyNumber].(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

func (s *Security) routes(m *seam.Mux) {
	for _, class := range []AlertClass{AlertCode, AlertDependabot, AlertSecret} {
		m.HandleFunc("GET /repos/{owner}/{repo}/"+string(class)+"/alerts", authed(func(w http.ResponseWriter, r *http.Request) { s.list(w, r, class) }))
		m.HandleFunc("GET /repos/{owner}/{repo}/"+string(class)+"/alerts/{number}", authed(func(w http.ResponseWriter, r *http.Request) { s.one(w, r, class) }))
	}
}

func created(r map[string]any) time.Time {
	switch at := r["created_at"].(type) {
	case time.Time:
		return at
	case string:
		parsed, _ := time.Parse(time.RFC3339, at)
		return parsed
	}
	return time.Time{}
}

// shown is r as a request answers it: without the secret where hide_secret
// is true.
func shown(r map[string]any, q url.Values) map[string]any {
	out := maps.Clone(r)
	if hide, _ := strconv.ParseBool(q.Get("hide_secret")); hide {
		delete(out, "secret")
	}
	return out
}

func (s *Security) list(w http.ResponseWriter, r *http.Request, class AlertClass) {
	key := alertKey{r.PathValue("owner") + "/" + r.PathValue("repo"), class}
	q := r.URL.Query()
	s.mu.Lock()
	var rows []map[string]any
	for _, a := range s.alerts[key] {
		held, _ := a[keyState].(string)
		if state := q.Get(keyState); state == "" || slices.Contains(commaSplit(state), held) {
			rows = append(rows, shown(a, q))
		}
	}
	fails := s.fails
	s.mu.Unlock()
	// Every alert list answers newest created first, each list's default sort
	// and direction (docs: List code scanning, Dependabot and secret scanning
	// alerts for a repository).
	slices.SortFunc(rows, func(a, b map[string]any) int {
		return cmp.Or(created(b).Compare(created(a)), cmp.Compare(number(b), number(a)))
	})
	page := 1
	if class == AlertDependabot {
		page = s.afterPage(q.Get("after"))
	} else if n, err := strconv.Atoi(q.Get("page")); err == nil && n > 0 {
		page = n
	}
	if status := fails[pageKey{key, page}]; status != 0 {
		raw(w, status, errorBody(status))
		return
	}
	if class != AlertDependabot {
		send(w, append([]map[string]any{}, paged(w, r, rows)...))
		return
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = defaultPerPage
	}
	size = min(size, maxPerPage)
	start, end := seam.Page{Number: page, Size: size}.In(len(rows))
	if end < len(rows) {
		q.Set("after", base64.StdEncoding.EncodeToString([]byte("cursor:"+strconv.Itoa(page+1))))
		w.Header().Set("Link", seam.NextLink(r, q))
	}
	send(w, append([]map[string]any{}, rows[start:end]...))
}

// afterPage is the page a Dependabot after cursor this fake minted names,
// 1 for none.
func (*Security) afterPage(after string) int {
	raw, err := base64.StdEncoding.DecodeString(after)
	if n, convErr := strconv.Atoi(string(raw[min(len(raw), len("cursor:")):])); err == nil && convErr == nil && n > 1 {
		return n
	}
	return 1
}

func (s *Security) one(w http.ResponseWriter, r *http.Request, class AlertClass) {
	key := alertKey{r.PathValue("owner") + "/" + r.PathValue("repo"), class}
	num, err := strconv.Atoi(r.PathValue("number"))
	s.mu.Lock()
	var found map[string]any
	for _, a := range s.alerts[key] {
		if err == nil && number(a) == num {
			found = shown(a, r.URL.Query())
		}
	}
	s.mu.Unlock()
	if found == nil {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, found)
}

// commaSplit is s's comma-separated values.
func commaSplit(s string) []string {
	var out []string
	start := 0
	for i := range len(s) + 1 {
		if i == len(s) || s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return out
}
