package gitlabtest_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// A merge request's labels and reviewers answer their first 100 rows at most, the
// documents' first: (internal/gitlabwire mergeRequestFields): hasNextPage true where
// the fake holds more and false at exactly 100, the labels' count every one.
func TestAMergeRequestsNestedListsAnswerAtMostTheirFirstRows(t *testing.T) {
	f := seeded(t)
	for iid, rows := range map[int]int{2: 101, 3: 100} {
		mr := gitlabtest.MergeRequest{IID: iid, Title: "Many", State: "opened", Author: "example-user", SourceBranch: "second", SourceProject: "example/example", TargetBranch: "main", HeadSHA: sha}
		for i := range rows {
			mr.Labels = append(mr.Labels, "label-"+strconv.Itoa(i))
			mr.Reviewers = append(mr.Reviewers, gitlabtest.Reviewer{UserID: int64(1000 + i), State: "UNREVIEWED"})
		}
		f.MergeRequests.Add(projectID, &mr)
	}
	for iid, want := range map[int]struct {
		count int
		more  bool
	}{2: {101, true}, 3: {100, false}} {
		got := readMR(t, f, iid)
		l, r := got.Labels, got.Reviewers
		switch {
		case len(l.Nodes) != 100 || l.Nodes[99].Title != "label-99" || l.Count == nil || *l.Count != want.count || l.PageInfo.HasNextPage == nil || *l.PageInfo.HasNextPage != want.more:
			t.Errorf("PRRead !%d's labels = %d nodes, count %v, hasNextPage %v, want label-0 to label-99, %d and %t", iid, len(l.Nodes), l.Count, l.PageInfo.HasNextPage, want.count, want.more)
		case len(r.Nodes) != 100 || r.Nodes[99].ID != "gid://gitlab/User/1099" || r.PageInfo.HasNextPage == nil || *r.PageInfo.HasNextPage != want.more:
			t.Errorf("PRRead !%d's reviewers = %d nodes, hasNextPage %v, want users 1000 to 1099 and %t", iid, len(r.Nodes), r.PageInfo.HasNextPage, want.more)
		}
	}
}

type nestedList struct {
	Count    *int `json:"count"`
	PageInfo struct {
		HasNextPage *bool `json:"hasNextPage"`
	} `json:"pageInfo"`
	Nodes []struct {
		Title string `json:"title"`
		ID    string `json:"id"`
	} `json:"nodes"`
}

type mrLists struct {
	Labels    nestedList `json:"labels"`
	Reviewers nestedList `json:"reviewers"`
}

// readMR is f's PRRead answer for merge request iid of the example project.
func readMR(t *testing.T, f *gitlabtest.Fake, iid int) mrLists {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.WebURL()+"/api/graphql",
		strings.NewReader(`{"operationName":"PRRead","variables":{"fullPath":"example/example","iid":"`+strconv.Itoa(iid)+`"}}`))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("PRIVATE-TOKEN", "glpat-example")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("POST PRRead: %v", err)
	}
	defer resp.Body.Close()
	var doc struct {
		Data struct {
			Project struct {
				MergeRequest *mrLists `json:"mergeRequest"`
			} `json:"project"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || resp.StatusCode != http.StatusOK || doc.Data.Project.MergeRequest == nil {
		t.Fatalf("PRRead !%d = %d: %v", iid, resp.StatusCode, err)
	}
	return *doc.Data.Project.MergeRequest
}
