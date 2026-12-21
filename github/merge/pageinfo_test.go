package merge_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/merge"
)

// Expected values come from the Relay cursor connections specification's
// PageInfo (hasNextPage: Boolean!) as GitHub's schema declares it: a stack
// page that says more entries follow names the cursor to read them after.
func TestAStackPageThatCannotSayWhereTheStackGoesOnIsRefused(t *testing.T) {
	for name, info := range map[string]string{
		"no_has_next_page": `"pageInfo":{"endCursor":"20"}`,
		"a_null_cursor":    `"pageInfo":{"hasNextPage":true,"endCursor":null}`,
		"an_empty_cursor":  `"pageInfo":{"hasNextPage":true,"endCursor":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			stacked(t, f, repoName, 11, true)
			f.AnswerDocument("QueueStackPage", http.StatusOK, `{"data":{"repository":{"databaseId":`+strconv.Itoa(repoID)+`,"nameWithOwner":"`+repoName+`","pullRequest":{"stack":{"baseRefName":"main","entries":{`+info+
				`,"nodes":[{"position":11,"pullRequest":{"number":11,"state":"OPEN","headRefOid":"head-11","isMergeQueueEnabled":false}}]}}}}}}`)
			c := f.Client(t, "ghp_example")
			n := len(f.Requests())
			page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{11})
			if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || len(page.Items) != 0 {
				t.Errorf("ListTargets whose stack page answers %s = (%d rows, %v), want %s", info, len(page.Items), e, forgeapi.CodeAnswerMismatch)
			}
			if got := documents(t, f, n); len(got) != 2 {
				t.Errorf("sent %v, want the targets document and the one stack page", got)
			}
		})
	}
}
