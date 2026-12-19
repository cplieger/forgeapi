package githubtest

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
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
	f         *Fake
	alerts    map[alertKey][]map[string]any
	fails     map[pageKey]int
	instances map[alertNumber][]map[string]any
	locations map[alertNumber][]map[string]any
	mu        sync.Mutex
}

type alertNumber struct {
	alertKey
	number int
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

// AddInstance adds record, one place code-scanning alert num in repo
// stands as GitHub answers an instance, to the ones its instances route
// lists after the alert's most_recent_instance.
func (s *Security) AddInstance(repo string, num int, record map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.instances == nil {
		s.instances = map[alertNumber][]map[string]any{}
	}
	key := alertNumber{alertKey{repo, AlertCode}, num}
	s.instances[key] = append(s.instances[key], maps.Clone(record))
}

// AddLocation adds record, one place secret alert num in repo was found as
// GitHub answers a location ({"type": ..., "details": {...}}), to the ones
// its locations route lists after its first_location_detected, which it
// lists as a commit where it carries a blob_url.
func (s *Security) AddLocation(repo string, num int, record map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locations == nil {
		s.locations = map[alertNumber][]map[string]any{}
	}
	key := alertNumber{alertKey{repo, AlertSecret}, num}
	s.locations[key] = append(s.locations[key], maps.Clone(record))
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
		m.HandleFunc("PATCH /repos/{owner}/{repo}/"+string(class)+"/alerts/{number}", authed(func(w http.ResponseWriter, r *http.Request) { s.update(w, r, class) }))
	}
	m.HandleFunc("GET /repos/{owner}/{repo}/code-scanning/alerts/{number}/instances", authed(s.listInstances))
	m.HandleFunc("GET /repos/{owner}/{repo}/secret-scanning/alerts/{number}/locations", authed(s.listLocations))
}

// created is when alert r was created, a [time.Time] or its RFC 3339 text,
// the zero time where r states neither: every alert list answers newest
// created first, each list's default sort and direction (docs: List code
// scanning, Dependabot and secret scanning alerts for a repository).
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

// find is alert num of key, nil where none is held; the caller holds s.mu.
func (s *Security) find(key alertKey, num string) map[string]any {
	n, err := strconv.Atoi(num)
	for _, a := range s.alerts[key] {
		if err == nil && number(a) == n {
			return a
		}
	}
	return nil
}

// closing is each class's closing state and the members its write and
// record carry: the reason, the comment, when and by whom
// (https://docs.github.com/en/rest/code-scanning/code-scanning#update-a-code-scanning-alert,
// https://docs.github.com/en/rest/dependabot/alerts#update-a-dependabot-alert,
// https://docs.github.com/en/rest/secret-scanning/secret-scanning#update-a-secret-scanning-alert).
var closing = map[AlertClass][5]string{
	AlertCode:       {"dismissed", "dismissed_reason", "dismissed_comment", "dismissed_at", "dismissed_by"},
	AlertDependabot: {"dismissed", "dismissed_reason", "dismissed_comment", "dismissed_at", "dismissed_by"},
	AlertSecret:     {"resolved", "resolution", "resolution_comment", "resolved_at", "resolved_by"},
}

// update is an alert's PATCH: its state with the reason a closing
// requires, its assignees and a secret's validity, answered 400 where a
// closing names no reason and 422 for a body that sets nothing, the alert
// answered whole as it now stands, a secret alert's secret included, since
// the route takes no hide_secret.
func (s *Security) update(w http.ResponseWriter, r *http.Request, class AlertClass) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		raw(w, http.StatusBadRequest, errorBody(http.StatusBadRequest))
		return
	}
	who := map[string]any{keyLogin: s.f.login(), keyID: s.f.userID(), keyType: typeUser}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.find(alertKey{r.PathValue("owner") + "/" + r.PathValue("repo"), class}, r.PathValue("number"))
	if a == nil {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	if !has(body, keyState) && !has(body, "assignees") && !has(body, "assignee") && !has(body, "validity") {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	if status := s.setState(a, body, class, who); status != 0 {
		raw(w, status, errorBody(status))
		return
	}
	assign(a, body)
	send(w, a)
}

func has(body map[string]any, key string) bool {
	_, ok := body[key]
	return ok
}

// setState applies body's state to alert a of class, as who, answering the
// error status GitHub gives a state it refuses, 0 where none.
func (s *Security) setState(a, body map[string]any, class AlertClass, who map[string]any) int {
	c := closing[class]
	switch state, _ := body[keyState].(string); {
	case !has(body, keyState):
	case state == c[0] && body[c[1]] == nil:
		return http.StatusBadRequest
	case state == c[0]:
		a[keyState], a[c[1]], a[c[2]], a[c[3]], a[c[4]] = state, body[c[1]], body[c[2]], stamp(s.f.now()), who
	case state == "open":
		a[keyState], a[c[1]], a[c[3]], a[c[4]] = state, nil, nil, nil
		if class == AlertSecret {
			a[c[2]] = body[c[2]]
		}
	default:
		return http.StatusUnprocessableEntity
	}
	return 0
}

// assign applies body's assignees and validity to alert a.
func assign(a, body map[string]any) {
	if logins, ok := body["assignees"].([]any); ok {
		users := make([]any, 0, len(logins))
		for i, l := range logins {
			users = append(users, map[string]any{keyLogin: l, keyID: 100 + i, keyType: typeUser})
		}
		a["assignees"] = users
	}
	if has(body, "assignee") {
		a["assigned_to"] = nil
		if l, ok := body["assignee"].(string); ok {
			a["assigned_to"] = map[string]any{keyLogin: l, keyID: 100, keyType: typeUser}
		}
	}
	if has(body, "validity") {
		a["validity"] = cmp.Or(body["validity"], any("unknown"))
	}
}

func (s *Security) listInstances(w http.ResponseWriter, r *http.Request) {
	key := alertKey{r.PathValue("owner") + "/" + r.PathValue("repo"), AlertCode}
	q := r.URL.Query()
	ref := q.Get("ref")
	if pr := q.Get("pr"); pr != "" {
		ref = "refs/pull/" + pr + "/merge"
	}
	s.mu.Lock()
	a := s.find(key, r.PathValue("number"))
	var rows []map[string]any
	if a != nil {
		n, _ := strconv.Atoi(r.PathValue("number"))
		all := append([]map[string]any{}, s.instances[alertNumber{key, n}]...)
		if recent, ok := a["most_recent_instance"].(map[string]any); ok {
			all = append([]map[string]any{recent}, all...)
		}
		for _, in := range all {
			if ref == "" || in["ref"] == ref {
				rows = append(rows, maps.Clone(in))
			}
		}
	}
	s.mu.Unlock()
	if a == nil {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

func (s *Security) listLocations(w http.ResponseWriter, r *http.Request) {
	key := alertKey{r.PathValue("owner") + "/" + r.PathValue("repo"), AlertSecret}
	s.mu.Lock()
	a := s.find(key, r.PathValue("number"))
	var rows []map[string]any
	if a != nil {
		if first, ok := a["first_location_detected"].(map[string]any); ok && first["blob_url"] != nil {
			rows = append(rows, map[string]any{keyType: "commit", "details": maps.Clone(first)})
		}
		n, _ := strconv.Atoi(r.PathValue("number"))
		rows = append(rows, s.locations[alertNumber{key, n}]...)
	}
	s.mu.Unlock()
	if a == nil {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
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
