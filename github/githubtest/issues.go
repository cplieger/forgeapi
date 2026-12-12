package githubtest

import (
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Label is one label as GitHub's issue routes answer it
// (https://docs.github.com/en/rest/issues/labels).
type Label struct {
	Name        string
	Color       string
	Description string
	ID          int64
	// Default marks one of the labels GitHub gives a new repository.
	Default bool
}

// Issue is one record of a repository's issue routes, an issue or, with
// PullRequest set, a pull request (https://docs.github.com/en/rest/issues/issues).
type Issue struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// ClosedAt is the zero time answered as null.
	ClosedAt time.Time
	Title    string
	Body     string
	// State is "open" or "closed".
	State string
	// StateReason is "completed", "reopened", "not_planned", "duplicate" or
	// empty, answered as null.
	StateReason string
	// LockReason is REST's "off-topic", "too heated", "resolved", "spam" or
	// empty, answered as null.
	LockReason string
	// Type is the issue type's name, empty answered as no type.
	Type string
	// Author is the author's login and AuthorType its "User", "Bot" or the
	// other Actor types.
	Author     string
	AuthorType string
	Labels     []Label
	ID         int64
	Number     int
	Comments   int
	Locked     bool
	// PullRequest makes the record a pull request's.
	PullRequest bool
}

// Issues is the issue state a [Fake] serves.
type Issues struct {
	f      *Fake
	held   map[string][]Issue
	labels map[string][]Label
	mu     sync.Mutex
}

// AddLabel adds label to the labels repository repo, "owner/name", defines.
func (s *Issues) AddLabel(repo string, label Label) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.labels == nil {
		s.labels = map[string][]Label{}
	}
	s.labels[repo] = append(s.labels[repo], label)
}

// Add adds a copy of issue to repository repo, "owner/name".
func (s *Issues) Add(repo string, issue *Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[string][]Issue{}
	}
	held := *issue
	held.Labels = slices.Clone(issue.Labels)
	s.held[repo] = append(s.held[repo], held)
}

// Issue is issue number of repo as the fake holds it now, false where it
// holds none.
func (s *Issues) Issue(repo string, number int) (Issue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.held[repo], func(is Issue) bool { return is.Number == number })
	if i < 0 {
		return Issue{}, false
	}
	out := s.held[repo][i]
	out.Labels = slices.Clone(out.Labels)
	return out, true
}

func (s *Issues) routes(m *http.ServeMux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/issues", authed(s.list))
	m.HandleFunc("GET /repos/{owner}/{repo}/issues/{issue_number}", authed(s.read))
	m.HandleFunc("GET /repos/{owner}/{repo}/labels", authed(s.listLabels))
}

// listLabels answers the labels the repository defines
// (https://docs.github.com/en/rest/issues/labels#list-labels-for-a-repository).
func (s *Issues) listLabels(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.labels[repoOf(r)]))
	for _, l := range s.labels[repoOf(r)] {
		rows = append(rows, map[string]any{keyID: l.ID, keyName: l.Name, "color": l.Color, keyDescription: l.Description, "default": l.Default})
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// list answers the repository's records in the state the query names, open
// by default, carrying every label the labels parameter names.
func (s *Issues) list(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		state = "open"
	}
	var names []string
	if raw := r.URL.Query().Get("labels"); raw != "" {
		names = commaSeparated(raw)
	}
	s.mu.Lock()
	var rows []map[string]any
	for i := range s.held[repoOf(r)] {
		is := &s.held[repoOf(r)][i]
		if (state == "all" || is.State == state) && carries(is.Labels, names) {
			rows = append(rows, s.f.issueRecord(repoOf(r), is))
		}
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// carries reports whether labels hold every name of names.
func carries(labels []Label, names []string) bool {
	for _, n := range names {
		if !slices.ContainsFunc(labels, func(l Label) bool { return l.Name == n }) {
			return false
		}
	}
	return true
}

func (s *Issues) read(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("issue_number"))
	is, ok := s.Issue(repoOf(r), number)
	if err != nil || !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, s.f.issueRecord(repoOf(r), &is))
}

func (f *Fake) issueRecord(repo string, is *Issue) map[string]any {
	labels := make([]map[string]any, 0, len(is.Labels))
	for _, l := range is.Labels {
		labels = append(labels, map[string]any{keyName: l.Name, "color": l.Color, keyDescription: l.Description})
	}
	rec := map[string]any{
		keyID: is.ID, "number": is.Number, keyState: is.State, "title": is.Title, "body": is.Body,
		"user":       map[string]any{keyLogin: is.Author, keyID: 1, keyType: is.AuthorType},
		keyWebURL:    f.web + "/" + repo + "/issues/" + strconv.Itoa(is.Number),
		keyCreatedAt: stamp(is.CreatedAt), keyUpdatedAt: stamp(is.UpdatedAt), "closed_at": stamp(is.ClosedAt),
		keyLabels: labels, "comments": is.Comments, "locked": is.Locked,
		"state_reason": nullable(is.StateReason), "active_lock_reason": nullable(is.LockReason), keyType: nil,
	}
	if is.Type != "" {
		rec[keyType] = map[string]any{keyID: 1, keyName: is.Type}
	}
	if is.PullRequest {
		rec["pull_request"] = map[string]any{keyWebURL: f.web + "/" + repo + "/pull/" + strconv.Itoa(is.Number)}
	}
	return rec
}

// commaSeparated is raw's comma-separated entries.
func commaSeparated(raw string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(raw); i++ {
		if i == len(raw) || raw[i] == ',' {
			out = append(out, raw[start:i])
			start = i + 1
		}
	}
	return out
}
