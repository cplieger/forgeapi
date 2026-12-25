package forgeapi

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

type learnt struct {
	after  Cursor
	resume func(t *testing.T, pages int) (Cursor, *Partial, error)
	sent   func() []string
	first  []string
	code   string
	says   string
}

func TestALearntContinuationCheckRefusesOnlyUnderAPageBudget(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T) learnt{
		"gitea_list_another_limit_on_a_warm_client":                           giteaListAnotherLimit,
		"gitea_listruns_another_limit_on_a_warm_client":                       giteaRunsAnotherLimit,
		"gitlab_owner_now_of_another_kind":                                    gitlabMyIssuesOwner{now: gitlabAliceGroup, code: CodeCursorInvalid, says: "another kind of owner"}.learnt,
		"gitlab_owner_now_without_its_namespace":                              gitlabMyIssuesOwner{now: gitlabOwnerNeither, code: CodeOwnerUnresolved, says: "no namespace the route reads"}.learnt,
		"gitlab_listrepos_numeric_owner_minted_on_the_user_route_now_a_group": gitlabNumericOwner{now: gitlabNumericGroup}.learnt,
		"gitlab_listrepos_numeric_owner_minted_on_the_group_route_now_a_user": gitlabNumericOwner{onGroup: true, now: gitlabNumericUser}.learnt,
	} {
		t.Run(name, func(t *testing.T) {
			c := setup(t)
			from := len(c.sent())
			next, partial, err := c.resume(t, 0)
			if err != nil || next != c.after || partial == nil || partial.Reason != PartialPaginationCap {
				t.Errorf("resumed under WithListPages(0) = (Next %q, %+v, %v), want the continuation handed back, %v", next, partial, err, PartialPaginationCap)
			}
			if sent := c.sent()[from:]; len(sent) != 0 {
				t.Errorf("resumed under WithListPages(0) sent %v, want nothing", sent)
			}
			from = len(c.sent())
			_, _, err = c.resume(t, 1)
			if fe, ok := errors.AsType[*Error](errOf(err)); !ok || fe.Code != c.code || !strings.Contains(err.Error(), c.says) {
				t.Errorf("resumed under WithListPages(1) = %v, want %s saying %q", err, c.code, c.says)
			}
			if sent := c.sent()[from:]; !slices.Equal(sent, c.first) {
				t.Errorf("resumed under WithListPages(1) sent %v before the refusal, want %v", sent, c.first)
			}
		})
	}
}

// giteaListAnotherLimit mints a walk sent at a limit of 1 and resumes it on a
// client that already holds a maximum giving 2, so it needs no request to refuse.
func giteaListAnotherLimit(t *testing.T) learnt {
	h := giteaNewHarness(t, map[string]string{giteaUserReposRoute: "[" + giteaRepoRow + "]", giteaOrgRoute: giteaOrgBody})
	h.driver.maxItems = 1
	first, err := h.client.ListRepos(t.Context(), WithPageBound(2))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRepos = Next %q, %v, want a continuation", first.Next, err)
	}
	return learnt{
		after: first.Next, sent: h.instance.arrived, code: CodeCursorInvalid, says: "records pages sent at a limit of",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(pages)).client.ListRepos(t.Context(), WithPageBound(2), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}

// The run list fixes its limit past its own zero-budget return.
func giteaRunsAnotherLimit(t *testing.T) learnt {
	h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/actions/runs": `{"total_count":9,"workflow_runs":[{"id":9,"status":"queued"}]}`})
	h.driver.maxItems = 1
	first, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithPageBound(2))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRuns = Next %q, %v, want a continuation", first.Next, err)
	}
	return learnt{
		after: first.Next, sent: h.instance.arrived, code: CodeCursorInvalid, says: "records pages sent at a limit of",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(pages)).client.ListRuns(t.Context(), giteaTestRef(), WithPageBound(2), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}

// gitlabMyIssuesOwner mints a walk inside alice's user walk and resumes it
// where the lookup now answers now.
type gitlabMyIssuesOwner struct{ now, code, says string }

func (o gitlabMyIssuesOwner) learnt(t *testing.T) learnt {
	lookup := gitlabDocumentRoute + " OwnerLookup"
	h := gitlabNewHarness(t, map[string]string{
		lookup:                           gitlabAliceLookup,
		"GET /api/v4/users/456/projects": `[{"id":6,"path_with_namespace":"alice/b"},{"id":5,"path_with_namespace":"alice/a"}]`,
		"GET /api/v4/projects/6/issues":  gitlabProjectIssues,
	})
	h.instance.answerHeader("X-Next-Page", "2")
	first, err := h.client.ListMyIssues(t.Context(), WithOwner("alice"))
	if err != nil || !strings.HasPrefix(string(first.Next), gitlabAcrossCursorPrefix) {
		t.Fatalf("Setup: ListMyIssues = (%+v, %v), want a continuation inside the user walk", first, err)
	}
	h.instance.mu.Lock()
	h.instance.routes[lookup] = o.now
	h.instance.mu.Unlock()
	return learnt{
		after: first.Next, sent: h.instance.arrived, first: []string{lookup}, code: o.code, says: o.says,
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := gitlabNewHarnessOver(t, h.instance, WithListPages(pages)).client.ListMyIssues(t.Context(), WithOwner("alice"), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}

const (
	gitlabAliceGroup   = `{"data":{"group":{"id":"gid://gitlab/Group/789","fullPath":"alice","webUrl":"w"},"user":null,"queryComplexity":{"score":3,"limit":200}}}`
	gitlabNumericUser  = `{"data":{"group":null,"user":{"id":"gid://gitlab/User/456","username":"123","namespace":{"id":"gid://gitlab/Namespaces::UserNamespace/900"}},"queryComplexity":{"score":3,"limit":200}}}`
	gitlabNumericGroup = `{"data":{"group":{"id":"gid://gitlab/Group/789","fullPath":"123","webUrl":"w"},"user":null,"queryComplexity":{"score":3,"limit":200}}}`
	gitlabOwnerNeither = `{"data":{"group":null,"user":null,"queryComplexity":{"score":3,"limit":200}}}`
)

type gitlabNumericOwner struct {
	now     string
	onGroup bool
}

func (o gitlabNumericOwner) learnt(t *testing.T) learnt {
	lookup := gitlabDocumentRoute + " OwnerLookup"
	routes := map[string]string{
		lookup:                           gitlabNumericUser,
		"GET /api/v4/users/456/projects": `[{"id":5,"path_with_namespace":"123/a","namespace":{"id":900,"kind":"user","full_path":"123"},"visibility":"public"}]`,
	}
	if o.onGroup {
		routes[lookup] = gitlabNumericGroup
		routes["GET /api/v4/groups/789/projects"] = `[{"id":7,"path_with_namespace":"123/b","namespace":{"id":789,"kind":"group","full_path":"123"},"visibility":"public"}]`
	}
	h := gitlabNewHarness(t, routes)
	h.instance.answerHeader("X-Next-Page", "2")
	first, err := h.client.ListRepos(t.Context(), WithOwner("123"), WithPageBound(1))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRepos = (%+v, %v), want a continuation", first, err)
	}
	h.instance.mu.Lock()
	h.instance.routes[lookup] = o.now
	h.instance.mu.Unlock()
	return learnt{
		after: first.Next, sent: h.instance.arrived, first: []string{lookup}, code: CodeOwnerUnresolved, says: "no namespace the route reads",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := gitlabNewHarnessOver(t, h.instance, WithListPages(pages)).client.ListRepos(t.Context(), WithOwner("123"), WithPageBound(1), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}
