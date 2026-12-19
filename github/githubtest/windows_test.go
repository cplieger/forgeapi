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
		Reviews:   append(slices.Repeat([]string{"APPROVED"}, 20), "CHANGES_REQUESTED"),
		Requested: append(slices.Repeat([]string{"example-reviewer"}, 10), "example-user"),
	})
	topical := repo
	topical.ID, topical.Name, topical.Topics = 4, "topical", make([]string, 21)
	for i := range topical.Topics {
		topical.Topics[i] = "topic-" + strconv.Itoa(i)
	}
	f.AddRepo(&topical)
	pr := answerOf(t, f, `{"operationName":"PRRead","variables":{"owner":"example","name":"example","number":2,"reviews":true}}`, "repository", "pullRequest")
	for key, want := range map[string]struct {
		nodes, total int
		last         string
	}{
		"labels":                   {100, 101, `{"color":"ededed","description":"","name":"label-99"}`},
		"latestOpinionatedReviews": {20, 21, `{"state":"APPROVED"}`},
		"reviewRequests":           {10, 11, `{"requestedReviewer":{"__typename":"User","isViewer":false}}`},
	} {
		list, _ := pr[key].(map[string]any)
		nodes, _ := list["nodes"].([]any)
		total, _ := list["totalCount"].(float64)
		if len(nodes) == 0 {
			t.Errorf("PRRead's %s = %v, want %d nodes", key, list, want.nodes)
			continue
		}
		if len(nodes) != want.nodes || int(total) != want.total || jsonOf(t, nodes[len(nodes)-1]) != want.last {
			t.Errorf("PRRead's %s = %d nodes, the last %s, totalCount %v, want %d, the last %s, and %d", key, len(nodes), jsonOf(t, nodes[len(nodes)-1]), list["totalCount"], want.nodes, want.last, want.total)
		}
	}
	search := answerOf(t, f, `{"operationName":"IssueMine","variables":{"q":"type:issue author:@me state:open","first":100}}`, "search")
	if got := nestedOf(t, search, "number", 2.0, "labels"); len(got) != 100 || jsonOf(t, got[99]) != `{"color":"ededed","description":"","name":"label-99"}` {
		t.Errorf("IssueMine's labels on issue 2 = %d nodes, want 100, label-0 to label-99", len(got))
	}
	owner := answerOf(t, f, `{"operationName":"RepoOwned","variables":{"owner":"example","first":100}}`, "repositoryOwner", "repositories")
	if got := nestedOf(t, owner, "nameWithOwner", "example/topical", "repositoryTopics"); len(got) != 20 || jsonOf(t, got[19]) != `{"topic":{"name":"topic-19"}}` {
		t.Errorf("RepoOwned's repositoryTopics on example/topical = %d nodes, want 20, topic-0 to topic-19", len(got))
	}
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

// jsonOf is v as JSON, its keys sorted.
func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return string(b)
}
