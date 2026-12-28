package forgeapi

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// TestGitHubAsksForMoreRowsWithoutTheSlowParts: merge state, reviews and last
// words are what makes a row slow, so 50 rows need all three left out, and a
// caller's own bound stays the most asked for.
func TestGitHubAsksForMoreRowsWithoutTheSlowParts(t *testing.T) {
	const list, search = 30, 15
	for name, test := range map[string]struct {
		opts       []ListOption
		list, mine float64
	}{
		"everything":           {list: list, mine: search},
		"no_merge_state":       {opts: []ListOption{WithMergeState(false)}, list: list, mine: search},
		"no_reviews":           {opts: []ListOption{WithReviews(false)}, list: list, mine: search},
		"neither":              {opts: []ListOption{WithMergeState(false), WithReviews(false)}, list: 50, mine: 50},
		"neither_with_words":   {opts: []ListOption{WithMergeState(false), WithReviews(false), WithLastWords(true)}, list: list, mine: search},
		"neither_and_bound_7":  {opts: []ListOption{WithMergeState(false), WithReviews(false), WithPageBound(7)}, list: 7, mine: 7},
		"neither_and_bound_80": {opts: []ListOption{WithMergeState(false), WithReviews(false), WithPageBound(80)}, list: 50, mine: 50},
	} {
		t.Run(name, func(t *testing.T) {
			var set transport.ListSettings
			for _, o := range test.opts {
				o.applyListOption(&set)
			}
			asked := func(call func(*Client) error) any {
				h := githubNewHarness(t, map[string]string{githubGraphQLRoute: `{"data":null}`})
				_ = call(h.client) // the answer is no list: only the question counts
				sent := githubSearchSent(t, h)
				if sent["mergeState"] != !set.SkipMergeState || sent["reviews"] != !set.SkipReviews || sent["lastWords"] != set.LastWords {
					t.Errorf("the question asks %v, want the parts the options name", sent)
				}
				return sent["first"]
			}
			if got := asked(func(c *Client) error { _, err := c.ListPRs(t.Context(), githubTestRef(), test.opts...); return err }); got != test.list {
				t.Errorf("ListPRs asks for %v rows, want %v", got, test.list)
			}
			if got := asked(func(c *Client) error { _, err := c.ListMyPRs(t.Context(), test.opts...); return err }); got != test.mine {
				t.Errorf("ListMyPRs asks for %v rows, want %v", got, test.mine)
			}
		})
	}
}

// Anybody can write texts as long as GitHub takes, 65,536 characters
// (github.com/orgs/community/discussions/27190), and a page full of them is
// still a page.
func TestAPageOfTheLongestTextsIsRead(t *testing.T) {
	text, err := json.Marshal(strings.Repeat("\U0001F600", 65_536))
	if err != nil {
		t.Fatal(err)
	}
	node := strings.Replace(githubPullNode(githubNinePassing, ""), `"body":"b"`, `"body":`+string(text), 1)
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullsAnswer("example/example", slices.Repeat([]string{node}, 100)...)})
	page, err := h.client.ListPRs(t.Context(), githubTestRef(), WithMergeState(false), WithReviews(false))
	if err != nil || len(page.Items) == 0 {
		t.Errorf("ListPRs of the longest texts = %d rows, %v, want the page", len(page.Items), err)
	}
}
