package forgeapi

import (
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
