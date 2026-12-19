package gitlabtest_test

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

func TestAMergeRequestWindowFarPastItsStartAnswersNoOverflow(t *testing.T) {
	f := seeded(t)
	f.MergeRequests.Add(projectID, &gitlabtest.MergeRequest{
		IID: 2, Title: "Second", State: "opened", Author: "example-user", SourceBranch: "second", SourceProject: "example/example",
		TargetBranch: "main", HeadSHA: sha, CreatedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
	})
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.WebURL()+"/api/graphql",
		strings.NewReader(`{"operationName":"PRList","variables":{"fullPath":"example/example","after":"1","first":`+strconv.Itoa(math.MaxInt)+`}}`))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("PRIVATE-TOKEN", "glpat-example")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("POST PRList: %v", err)
	}
	defer resp.Body.Close()
	var doc struct {
		Data struct {
			Project struct {
				MergeRequests struct {
					Nodes []struct {
						IID string `json:"iid"`
					} `json:"nodes"`
					PageInfo struct {
						HasNextPage *bool `json:"hasNextPage"`
					} `json:"pageInfo"`
				} `json:"mergeRequests"`
			} `json:"project"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PRList after 1, first MaxInt = %d: %v", resp.StatusCode, err)
	}
	if list := doc.Data.Project.MergeRequests; len(list.Nodes) != 1 || list.Nodes[0].IID != "1" || list.PageInfo.HasNextPage == nil || *list.PageInfo.HasNextPage {
		t.Errorf("PRList after 1, first MaxInt = %+v, want the rest of the list, newest updated first: !1 alone and no next page", list)
	}
}
