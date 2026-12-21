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
// whose first entries leave out a pull request below this one is read again
// only where its page says more entries follow, so a page that cannot say
// so is refused.
func TestAStackPageThatCannotSayWhereTheStackGoesOnIsRefused(t *testing.T) {
	for name, info := range map[string]string{
		"no_has_next_page": `"pageInfo":{"endCursor":"20"}`,
		"a_null_cursor":    `"pageInfo":{"hasNextPage":true,"endCursor":null}`,
		"an_empty_cursor":  `"pageInfo":{"hasNextPage":true,"endCursor":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			member := `{"number":2,"state":"OPEN","headRefOid":"head-2","isMergeQueueEnabled":false}`
			f.AnswerDocument("QueueTargets", http.StatusOK, `{"data":{"repository":{"databaseId":`+strconv.Itoa(repoID)+`,"nameWithOwner":"`+repoName+`","pr0":{"id":"PR_2","number":2,"state":"OPEN","headRefOid":"head-2","baseRefName":"topic-1","isMergeQueueEnabled":false,"mergeQueueEntry":null,"autoMergeRequest":null,`+
				`"stackEntry":{"position":2},"stack":{"baseRefName":"main","entries":{`+info+`,"nodes":[{"position":2,"pullRequest":`+member+`}]}}}}}}`)
			c := f.Client(t, "ghp_example")
			n := len(f.Requests())
			page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{2})
			if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || len(page.Items) != 0 {
				t.Errorf("ListTargets whose stack answers %s = (%d rows, %v), want %s", info, len(page.Items), e, forgeapi.CodeAnswerMismatch)
			}
			if got := documents(t, f, n); len(got) != 1 {
				t.Errorf("sent %v, want the targets document alone", got)
			}
		})
	}
}
