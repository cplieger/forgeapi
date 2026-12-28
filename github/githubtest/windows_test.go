package githubtest_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// A document's nested list answers its first rows, at most its fixed first:, its
// totalCount, where it selects one, counting every row the fake holds
// (internal/githubwire pullRequestFields, IssueMine, RepoOwned). Each list holds one
// row past its limit, but the topics: a repository holds at most 20, the document's
// first:. The rows alternate or name their index, so the test sees which came back.
func TestANestedListAnswersAtMostItsDocumentsFirstRows(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	labels := make([]githubtest.Label, 101)
	for i := range labels {
		labels[i] = githubtest.Label{Name: "label-" + strconv.Itoa(i), Color: "ededed"}
	}
	held := issue
	held.ID, held.Number, held.Labels = 12, 2, labels
	f.Issues.Add("example/example", &held)
	f.Pulls.Add("example/example", &githubtest.PullRequest{
		Number: 2, Title: "Many", State: "OPEN", Author: "example-author", AuthorType: "User", HeadRef: "example-feature", BaseRef: "main",
		HeadSHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", Labels: labels,
		Reviews:   rowsOf(21, func(i int) string { return reviewStates[i%2] }),
		Requested: requests(viewerRequest),
	})
	f.Pulls.Add("example/example", &githubtest.PullRequest{
		Number: 3, Title: "Asked", State: "OPEN", Author: "example-author", AuthorType: "User", HeadRef: "example-asked", BaseRef: "main",
		HeadSHA: "2a1f8c4d0b6e95731fa2d4c8b7e6a59f3a1c2d4e", Requested: requests(10),
	})
	topical := repo
	topical.ID, topical.Name, topical.Topics = 4, "topical", make([]string, 20)
	for i := range topical.Topics {
		topical.Topics[i] = "topic-" + strconv.Itoa(i)
	}
	f.AddRepo(&topical)
	labelRows := rowsOf(100, func(i int) string {
		return `{"color":"ededed","description":"","name":"label-` + strconv.Itoa(i) + `"}`
	})
	requested := func(viewer int) []string {
		return rowsOf(10, func(i int) string {
			return `{"requestedReviewer":{"__typename":"User","isViewer":` + strconv.FormatBool(i == viewer) + `}}`
		})
	}
	t.Run("PRRead", func(t *testing.T) {
		for _, read := range []struct {
			want   map[string][]string
			number int
		}{
			{number: 2, want: map[string][]string{
				"labels":                   labelRows,
				"latestOpinionatedReviews": rowsOf(20, func(i int) string { return `{"commit":{"oid":"` + sha + `"},"state":"` + reviewStates[i%2] + `"}` }),
				"reviewRequests":           requested(viewerRequest),
			}},
			{number: 3, want: map[string][]string{"reviewRequests": requested(-1)}},
		} {
			pr := answerOf(t, f, `{"operationName":"PRRead","variables":{"owner":"example","name":"example","number":`+strconv.Itoa(read.number)+`,"reviews":true}}`, "repository", "pullRequest")
			for key, rows := range read.want {
				list, _ := pr[key].(map[string]any)
				nodes, _ := list["nodes"].([]any)
				total, _ := list["totalCount"].(float64)
				if got := jsonsOf(t, nodes); !slices.Equal(got, rows) || int(total) != len(rows)+1 {
					t.Errorf("PRRead's %s on pull request %d = %v, totalCount %v, want %v and %d", key, read.number, got, list["totalCount"], rows, len(rows)+1)
				}
			}
		}
	})
	t.Run("IssueMine", func(t *testing.T) {
		search := answerOf(t, f, `{"operationName":"IssueMine","variables":{"q":"type:issue author:@me state:open","first":100}}`, "search")
		if got := jsonsOf(t, nestedOf(t, search, "number", 2.0, "labels")); !slices.Equal(got, labelRows) {
			t.Errorf("IssueMine's labels on issue 2 = %v, want %v", got, labelRows)
		}
	})
	t.Run("RepoOwned", func(t *testing.T) {
		owner := answerOf(t, f, `{"operationName":"RepoOwned","variables":{"owner":"example","first":100}}`, "repositoryOwner", "repositories")
		want := rowsOf(20, func(i int) string { return `{"topic":{"name":"topic-` + strconv.Itoa(i) + `"}}` })
		if got := jsonsOf(t, nestedOf(t, owner, "nameWithOwner", "example/topical", "repositoryTopics")); !slices.Equal(got, want) {
			t.Errorf("RepoOwned's repositoryTopics on example/topical = %v, want %v", got, want)
		}
	})
}

// The reviews alternate their states and the viewer's request sits among the
// others, so each selected list's order shows in its rows.
var reviewStates = [2]string{"APPROVED", "CHANGES_REQUESTED"}

const viewerRequest = 3

func requests(viewer int) []string {
	return rowsOf(11, func(i int) string {
		if i == viewer {
			return "example-user"
		}
		return "example-reviewer-" + strconv.Itoa(i)
	})
}

func rowsOf(n int, row func(i int) string) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = row(i)
	}
	return rows
}

// answerOf is the object at path below data in f's answer to the document
// body names.
func answerOf(t *testing.T, f *githubtest.Fake, body string, path ...string) map[string]any {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/graphql", strings.NewReader(body))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("POST %s: %v", body, err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d: %v", body, resp.StatusCode, err)
	}
	at, _ := doc["data"].(map[string]any)
	for _, key := range path {
		at, _ = at[key].(map[string]any)
	}
	if at == nil {
		t.Fatalf("POST %s = %v, want data.%s", body, doc, strings.Join(path, "."))
	}
	return at
}

// nestedOf is the nodes list's node whose key is value answers under nested,
// failing t where list holds no such node.
func nestedOf(t *testing.T, list map[string]any, key string, value any, nested string) []any {
	t.Helper()
	nodes, _ := list["nodes"].([]any)
	for _, n := range nodes {
		if node, _ := n.(map[string]any); node[key] == value {
			inner, _ := node[nested].(map[string]any)
			rows, _ := inner["nodes"].([]any)
			return rows
		}
	}
	t.Fatalf("no node with %s %v in %v", key, value, list)
	return nil
}

func jsonsOf(t *testing.T, nodes []any) []string {
	t.Helper()
	rows := make([]string, len(nodes))
	for i, node := range nodes {
		b, err := json.Marshal(node)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		rows[i] = string(b)
	}
	return rows
}

// GitHub's search counts every result and serves the first 1,000 (docs.github.com,
// "About the search API"), so a walk over more ends with the mark that says so.
func TestASearchServesItsFirstThousandResults(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	for n := 1; n <= 1001; n++ {
		f.Pulls.Add("example/example", &githubtest.PullRequest{Number: 5000 + n, Title: "One of many", State: "OPEN", Author: "many", AuthorType: "User", HeadRef: "b", BaseRef: "main", HeadSHA: "a1", Assignees: []string{user.Login}})
		f.Issues.Add("example/example", &githubtest.Issue{Number: 7000 + n, ID: int64(7000 + n), Title: "One of many", State: "open", Author: "many", AuthorType: "User", Assignees: []string{user.Login}})
	}
	c := f.Client(t, "ghp_test")
	lean := []forgeapi.ListOption{forgeapi.WithAssigned(true), forgeapi.WithMergeState(false), forgeapi.WithReviews(false)}
	rows, mark := 0, (*forgeapi.Partial)(nil)
	for opts := []forgeapi.ListOption{forgeapi.WithAssigned(true)}; ; {
		page, err := c.ListMyPRs(t.Context(), opts...)
		if err != nil {
			t.Fatalf("ListMyPRs after %d rows = %v", rows, err)
		}
		rows += len(page.Items)
		if mark = page.Partial; page.Next == "" {
			break
		}
		// From the second page on without the slow parts: the walk goes on.
		opts = append(lean[:3:3], forgeapi.WithAfter(page.Next))
	}
	if rows != 1000 || mark == nil || mark.Reason != forgeapi.PartialResultWindow || mark.OmittedAtLeast != 1 {
		t.Errorf("the walk ends after %d rows with %+v, want 1000 and one result past the window", rows, mark)
	}
	page, err := c.ListMyIssues(t.Context(), forgeapi.WithAssigned(true))
	for err == nil && page.Next != "" {
		page, err = c.ListMyIssues(t.Context(), forgeapi.WithAssigned(true), forgeapi.WithAfter(page.Next))
	}
	if err != nil || page.Partial == nil || page.Partial.Reason != forgeapi.PartialResultWindow {
		t.Errorf("the issues' walk ends with %+v, %v, want the window named", page.Partial, err)
	}
}
