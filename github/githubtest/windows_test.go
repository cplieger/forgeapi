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
// (internal/githubwire pullRequestFields, IssueMine, RepoOwned). The row past each
// limit differs from the rest, so the test sees which rows came back.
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
		Number: 2, Title: "Many", State: "OPEN", Author: "example-user", AuthorType: "User", HeadRef: "example-feature", BaseRef: "main",
		HeadSHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", Labels: labels,
		Reviews: append(rowsOf(20, func(i int) string { return reviewStates[i%2] }), "COMMENTED"),
		Requested: append(rowsOf(10, func(i int) string {
			if i == viewerRequest {
				return "example-user"
			}
			return "example-reviewer"
		}), "example-user"),
	})
	topical := repo
	topical.ID, topical.Name, topical.Topics = 4, "topical", make([]string, 21)
	for i := range topical.Topics {
		topical.Topics[i] = "topic-" + strconv.Itoa(i)
	}
	f.AddRepo(&topical)
	labelRows := rowsOf(100, func(i int) string {
		return `{"color":"ededed","description":"","name":"label-` + strconv.Itoa(i) + `"}`
	})
	t.Run("PRRead", func(t *testing.T) {
		pr := answerOf(t, f, `{"operationName":"PRRead","variables":{"owner":"example","name":"example","number":2,"reviews":true}}`, "repository", "pullRequest")
		for key, want := range map[string]struct {
			rows  []string
			total int
		}{
			"labels":                   {labelRows, 101},
			"latestOpinionatedReviews": {rowsOf(20, func(i int) string { return `{"state":"` + reviewStates[i%2] + `"}` }), 21},
			"reviewRequests": {rowsOf(10, func(i int) string {
				return `{"requestedReviewer":{"__typename":"User","isViewer":` + strconv.FormatBool(i == viewerRequest) + `}}`
			}), 11},
		} {
			list, _ := pr[key].(map[string]any)
			nodes, _ := list["nodes"].([]any)
			total, _ := list["totalCount"].(float64)
			if got := jsonsOf(t, nodes); !slices.Equal(got, want.rows) || int(total) != want.total {
				t.Errorf("PRRead's %s = %v, totalCount %v, want %v and %d", key, got, list["totalCount"], want.rows, want.total)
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
