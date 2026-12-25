package githubtest

import (
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Commit is one commit of a repository a [Fake] serves, which the commit
// route and the CommitRollup document resolve by its id, by a branch of
// Branches, or by a tag naming it.
type Commit struct {
	SHA string
	// Branches are branches at the commit: where several commits list one,
	// it names the last one added, as a push moves it.
	Branches []string
}

// Status is one commit status
// (https://docs.github.com/en/rest/commits/statuses).
type Status struct {
	CreatedAt time.Time
	// State is "error", "failure", "pending" or "success".
	State       string
	Context     string
	Description string
	TargetURL   string
	ID          int64
}

// CheckRun is one check run on a commit, as the CommitRollup document's
// CheckRun answers it.
type CheckRun struct {
	StartedAt time.Time
	// CompletedAt is the zero time answered as null.
	CompletedAt time.Time
	Name        string
	// Status is the REST status, "queued", "in_progress", "completed" or
	// the others GitHub names.
	Status string
	// Conclusion is the REST conclusion of a completed run, "" answered as
	// null.
	Conclusion string
	DetailsURL string
}

// Commits is the commits, statuses and check runs a [Fake] serves.
type Commits struct {
	f        *Fake
	commits  map[string][]Commit
	statuses map[string][]Status
	checks   map[string][]CheckRun
	mu       sync.Mutex
	lastID   int64
}

// Add adds a copy of c to repository repo, "owner/name".
func (s *Commits) Add(repo string, c *Commit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commits == nil {
		s.commits = map[string][]Commit{}
	}
	held := *c
	held.Branches = slices.Clone(c.Branches)
	s.commits[repo] = append(s.commits[repo], held)
}

// AddStatus adds st to commit sha of repo, newest last.
func (s *Commits) AddStatus(repo, sha string, st *Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statuses == nil {
		s.statuses = map[string][]Status{}
	}
	s.statuses[repo+"@"+sha] = append(s.statuses[repo+"@"+sha], *st)
	s.lastID = max(s.lastID, st.ID)
}

// AddCheckRun adds run to commit sha of repo.
func (s *Commits) AddCheckRun(repo, sha string, run *CheckRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checks == nil {
		s.checks = map[string][]CheckRun{}
	}
	s.checks[repo+"@"+sha] = append(s.checks[repo+"@"+sha], *run)
}

// Statuses is every status of commit sha of repo, oldest first.
func (s *Commits) Statuses(repo, sha string) []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statuses[repo+"@"+sha])
}

// revisions shares each commit's slices and tree, which nothing edits once
// the commit is added. It takes Releases.mu and s.mu one after the other,
// never both at once.
func (s *Commits) revisions(repo *Repo) seam.Revisions[Commit] {
	name := repo.Owner.Login + "/" + repo.Name
	tags := map[string]string{}
	for _, t := range s.f.Releases.Tags(name) {
		tags[t.Name] = t.Commit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return seam.Revisions[Commit]{
		Commits: slices.Clone(s.commits[name]), ID: func(c *Commit) string { return c.SHA }, Branches: func(c *Commit) []string { return c.Branches },
		Tags: tags, Head: repo.DefaultBranch,
	}
}

// rollup answers the CommitRollup document: the newest status of each
// context and every check run of the commit the expression names, a page
// of them under first and after, with the whole set's counts by state.
func (f *Fake) rollup(w http.ResponseWriter, v *docVariables) {
	r, repo, ok := f.docRepo(v, v.Owner+"/"+v.Name)
	if !ok {
		f.unresolved(w, v.First, v)
		return
	}
	s := f.Commits
	c, found := s.revisions(&r).Revision(v.Ref)
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, keyObject: nil}
	if found {
		data[keyObject] = map[string]any{typename: "Commit", keyID: commitID(r.ID, c.SHA), keyOID: c.SHA, "statusCheckRollup": s.rollupOf(repo, c.SHA, v)}
	}
	f.sendDocument(w, v.First, map[string]any{keyRepository: data})
}

// commitID is the node id of commit sha in the repository of id repoID.
// GitHub names a pull request's commits by the repository the pull request
// belongs to, a fork's included, so its last commit and the repository's
// object at that sha answer one id and one rollup.
func commitID(repoID int64, sha string) string {
	return "C_" + strconv.FormatInt(repoID, 10) + "_" + sha
}

// rollupOf is the status rollup of commit sha in repo, a page of its
// contexts under v's first and after, nil where it carries none.
func (s *Commits) rollupOf(repo, sha string, v *docVariables) any {
	s.mu.Lock()
	nodes, statusCounts := newestContexts(s.statuses[repo+"@"+sha])
	checkCounts := map[string]int{}
	for _, run := range s.checks[repo+"@"+sha] {
		state := run.Status
		if state == "completed" {
			state = run.Conclusion
		}
		checkCounts[upper(state)]++
		nodes = append(nodes, map[string]any{
			typename: "CheckRun", keyName: run.Name, "status": upper(run.Status), keyConclusion: nullable(upper(run.Conclusion)),
			"detailsUrl": run.DetailsURL, "startedAt": stamp(run.StartedAt), "completedAt": stamp(run.CompletedAt),
		})
	}
	s.mu.Unlock()
	if len(nodes) == 0 {
		return nil
	}
	start, end := window(v, len(nodes))
	return map[string]any{"contexts": map[string]any{
		keyTotalCount: len(nodes), "checkRunCountsByState": counts(checkCounts), "statusContextCountsByState": counts(statusCounts),
		keyPageInfo: map[string]any{keyHasNextPage: end < len(nodes), keyEndCursor: strconv.Itoa(end)},
		keyNodes:    nodes[start:end],
	}}
}

// newestContexts is the newest status of each context, as a StatusContext
// node, and the count of each GraphQL state among them.
func newestContexts(held []Status) (nodes []map[string]any, counted map[string]int) {
	counted = map[string]int{}
	seen := map[string]bool{}
	for i := len(held) - 1; i >= 0; i-- {
		st := &held[i]
		if seen[st.Context] {
			continue
		}
		seen[st.Context] = true
		counted[upper(st.State)]++
		nodes = append(nodes, map[string]any{
			typename: "StatusContext", "context": st.Context, keyDescription: st.Description, "targetUrl": st.TargetURL,
			keyState: upper(st.State), keyCreatedDoc: stamp(st.CreatedAt),
		})
	}
	return nodes, counted
}

// counts is a count map as a count array, in a fixed order.
func counts(by map[string]int) []map[string]any {
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{keyState: k, "count": by[k]})
	}
	return out
}

// upper is s with its ASCII letters upper case, GitHub's folding of a
// variable name; this package imports no strings, which its match test
// holds.
func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'a' <= c && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}
