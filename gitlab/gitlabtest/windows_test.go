package gitlabtest_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// A merge request's labels and reviewers answer their first 100 rows at most, the
// documents' first: (internal/gitlabwire mergeRequestFields): hasNextPage true where
// the fake holds more and false at exactly 100, the labels' count every one.
func TestAMergeRequestsNestedListsAnswerAtMostTheirFirstRows(t *testing.T) {
	wantLabels, wantReviewers := make([]string, 100), make([]string, 100)
	for i := range 100 {
		wantLabels[i], wantReviewers[i] = "label-"+strconv.Itoa(i), "gid://gitlab/User/"+strconv.Itoa(1000+i)
	}
	for name, c := range map[string]struct {
		rows int
		more bool
	}{"past_the_window": {101, true}, "at_the_window": {100, false}} {
		t.Run(name, func(t *testing.T) {
			f := seeded(t)
			mr := gitlabtest.MergeRequest{IID: 2, Title: "Many", State: "opened", Author: "example-user", SourceBranch: "second", SourceProject: "example/example", TargetBranch: "main", HeadSHA: sha}
			for i := range c.rows {
				mr.Labels = append(mr.Labels, "label-"+strconv.Itoa(i))
				mr.Reviewers = append(mr.Reviewers, gitlabtest.Reviewer{UserID: int64(1000 + i), State: "UNREVIEWED"})
			}
			f.MergeRequests.Add(projectID, &mr)
			got := readMR(t, f, 2)
			l, r := got.Labels, got.Reviewers
			labels, reviewers := make([]string, len(l.Nodes)), make([]string, len(r.Nodes))
			for i, n := range l.Nodes {
				labels[i] = n.Title
			}
			for i, n := range r.Nodes {
				reviewers[i] = n.ID
			}
			if !slices.Equal(labels, wantLabels) || l.Count == nil || *l.Count != c.rows || l.PageInfo.HasNextPage == nil || *l.PageInfo.HasNextPage != c.more {
				t.Errorf("PRRead !2's labels = %v, count %v, hasNextPage %v, want label-0 to label-99, %d and %t", labels, l.Count, l.PageInfo.HasNextPage, c.rows, c.more)
			}
			if !slices.Equal(reviewers, wantReviewers) || r.PageInfo.HasNextPage == nil || *r.PageInfo.HasNextPage != c.more {
				t.Errorf("PRRead !2's reviewers = %v, hasNextPage %v, want users 1000 to 1099 and %t", reviewers, r.PageInfo.HasNextPage, c.more)
			}
		})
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
