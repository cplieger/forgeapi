package forgeapi

import (
	"testing"
)

// issueClients is one client per family over an instance answering every
// request 500, so a test asserting a refusal before any request reads the
// arrival count alone.
func issueClients(t *testing.T) map[string]struct {
	client *Client
	count  func() int
} {
	t.Helper()
	gh, gl, gt := githubNewHarness(t, nil), gitlabNewHarness(t, nil), giteaNewHarness(t, nil)
	return map[string]struct {
		client *Client
		count  func() int
	}{
		"github": {gh.client, gh.instance.count},
		"gitlab": {gl.client, gl.instance.count},
		"gitea":  {gt.client, func() int { return len(gt.instance.arrived()) }},
	}
}

func TestAnIssueCallItsInputsCannotCarryIsRefusedBeforeAnyRequest(t *testing.T) {
	for _, test := range []struct {
		name, code string
		call       func(c *Client, repo RepoRef) error
	}{
		{name: "an_issue_number_below_one", code: CodeRepoRefInvalid, call: func(c *Client, repo RepoRef) error {
			_, err := c.ReadIssue(t.Context(), repo, IssueRef{Number: 0})
			return err
		}},
		{name: "the_merged_state", code: CodeListStateInvalid, call: func(c *Client, repo RepoRef) error {
			_, err := c.ListIssues(t.Context(), repo, WithState(ListStateMerged))
			return err
		}},
		{name: "the_unknown_state", code: CodeListStateInvalid, call: func(c *Client, repo RepoRef) error {
			_, err := c.ListIssues(t.Context(), repo, WithState(ListStateUnknown))
			return err
		}},
		{name: "a_label_holding_a_comma", code: CodeRequestInvalid, call: func(c *Client, repo RepoRef) error {
			_, err := c.ListIssues(t.Context(), repo, WithLabels("a,b"))
			return err
		}},
		{name: "an_empty_label", code: CodeRequestInvalid, call: func(c *Client, repo RepoRef) error {
			_, err := c.ListIssues(t.Context(), repo, WithLabels(""))
			return err
		}},
		{name: "an_owner_scope", code: CodeRequestInvalid, call: func(c *Client, repo RepoRef) error {
			_, err := c.ListIssues(t.Context(), repo, WithOwner("example"))
			return err
		}},
		{name: "a_state_on_the_repository_list", code: CodeRequestInvalid, call: func(c *Client, _ RepoRef) error {
			_, err := c.ListRepos(t.Context(), WithState(ListStateOpen))
			return err
		}},
		{name: "labels_on_the_repository_list", code: CodeRequestInvalid, call: func(c *Client, _ RepoRef) error {
			_, err := c.ListRepos(t.Context(), WithLabels("bug"))
			return err
		}},
	} {
		for name, h := range issueClients(t) {
			t.Run(test.name+"_on_"+name, func(t *testing.T) {
				repo := githubTestRef()
				switch name {
				case "gitlab":
					repo = gitlabTestRepo()
				case "gitea":
					repo = giteaTestRef()
				}
				err := test.call(h.client, repo)
				var fe *Error
				if !githubAsError(err, &fe) || fe.Code != test.code {
					t.Fatalf("the call = %v, want %s", err, test.code)
				}
				if n := h.count(); n != 0 {
					t.Errorf("the refused call sent %d request(s), want none", n)
				}
			})
		}
	}
}

// A continuation names the state its call listed, so a walk under another
// state cannot resume at a page of the first.
func TestAnIssueContinuationUnderAnotherStateIsRefused(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabIssuesRoute: `[{"id":41,"iid":23,"state":"closed"}]`})
	h.instance.answerHeader("X-Next-Page", "2")
	page, err := h.client.ListIssues(t.Context(), gitlabTestRepo(), WithState(ListStateClosed))
	if err != nil || page.Next == "" {
		t.Fatalf("Setup: ListIssues = %v with next %q, want a continuation", err, page.Next)
	}
	before := h.instance.count()
	_, err = h.client.ListIssues(t.Context(), gitlabTestRepo(), WithAfter(page.Next))
	var fe *Error
	if !gitlabAsError(err, &fe) || fe.Code != CodeCursorInvalid {
		t.Fatalf("ListIssues under the default open state resuming a closed walk = %v, want %s", err, CodeCursorInvalid)
	}
	if h.instance.count() != before {
		t.Errorf("the refused resume sent a request")
	}
	h.instance.answerHeader("X-Next-Page", "")
	if _, err := h.client.ListIssues(t.Context(), gitlabTestRepo(), WithState(ListStateClosed), WithAfter(page.Next)); err != nil {
		t.Errorf("ListIssues resuming under its own state = %v, want the next page", err)
	}
}
