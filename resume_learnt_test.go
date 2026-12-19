package forgeapi

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// learnt is one list whose continuation check needs a fact the call learns.
type learnt struct {
	after  Cursor
	resume func(t *testing.T, pages int) (Cursor, *Partial, error)
	sent   func() []string
	first  []string
	says   string
}

// [WithAfter] owns the order this pins.
func TestALearntContinuationCheckRefusesOnlyUnderAPageBudget(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T) learnt{
		"github_listdir_offset_past_its_tree":                                    githubDirPastItsTree,
		"github_listowners_fine_grained_token":                                   githubOwnerResume{minter: "unit-placeholder", token: "github_pat_placeholder", prefix: githubCursorPrefix, says: "one page"}.learnt,
		"github_listowners_app_walk_on_another_kind":                             githubOwnerResume{minter: "ghu_placeholder", token: "unit-placeholder", prefix: githubOrgsCursorPrefix, says: "another kind of token"}.learnt,
		"github_listowners_app_walk_under_a_fine_grained_token_on_a_warm_client": githubOwnerResume{minter: "ghu_placeholder", token: "github_pat_placeholder", prefix: githubOrgsCursorPrefix, says: "one page", warm: true}.learnt,
		"gitea_listdir_another_tree_page_size":                                   giteaDirAnotherTreeSize,
		"gitea_list_another_limit_on_a_warm_client":                              giteaListAnotherLimit,
		"gitea_listruns_another_limit_on_a_warm_client":                          giteaRunsAnotherLimit,
		"gitlab_owner_now_of_another_kind":                                       gitlabOwnerOfAnotherKind,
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
			if _, _, err := c.resume(t, 1); asError(t, err).Code != CodeCursorInvalid || !strings.Contains(err.Error(), c.says) {
				t.Errorf("resumed under WithListPages(1) = %v, want %s saying %q", err, CodeCursorInvalid, c.says)
			}
			if sent := c.sent()[from:]; !slices.Equal(sent, c.first) {
				t.Errorf("resumed under WithListPages(1) sent %v before the refusal, want %v", sent, c.first)
			}
		})
	}
}

func githubDirPastItsTree(t *testing.T) learnt {
	h := githubNewHarness(t, filesRoutes())
	set, err := githubListOptions([]ListOption{WithPageBound(2)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	after := Cursor(h.driver.core.PageCall("ListDir", githubTestRef().Encode(), &set, "main", "docs").MintPosition(githubDirPrefix, filesDocs, "99"))
	return learnt{
		after: after, sent: h.instance.arrived, first: []string{filesPin, filesDocsGET}, says: "no entry of its tree",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := githubNewHarnessOver(t, h.instance, WithListPages(pages)).driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(after))
			return page.Next, page.Partial, err
		},
	}
}

// githubOwnerResume is ListOwners' first continuation under the minter token,
// which carries prefix, resumed under token and refused saying says. A warm
// client has read its pin and drawn its token before the resume, so it holds
// the token's kind.
type githubOwnerResume struct {
	minter, token, prefix, says string
	warm                        bool
}

func (o githubOwnerResume) learnt(t *testing.T) learnt {
	f := githubOwnerForge()
	f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8))
	srv := f.serve(t)
	first, err := ownerClientOn(t, "github", srv, tokens(o.minter)).ListOwners(t.Context(), WithPageBound(1))
	if err != nil || !strings.HasPrefix(string(first.Next), o.prefix) {
		t.Fatalf("Setup: ListOwners under %s = %+v, %v, want a continuation under %q", o.minter, first, err, o.prefix)
	}
	warmed := map[int]*Client{}
	for _, pages := range []int{0, 1} {
		if o.warm {
			warmed[pages] = ownerClientOn(t, "github", srv, tokens(o.token), WithListPages(pages))
			if _, err := warmed[pages].Whoami(t.Context()); err != nil {
				t.Fatalf("Setup: Whoami under %s = %v", o.token, err)
			}
		}
	}
	l := learnt{
		after: first.Next, sent: f.arrived, first: []string{githubVersionsRoute}, says: o.says,
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			client := warmed[pages]
			if client == nil {
				client = ownerClientOn(t, "github", srv, tokens(o.token), WithListPages(pages))
			}
			page, err := client.ListOwners(t.Context(), WithPageBound(1), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
	if o.warm {
		l.first = nil
	}
	return l
}

func giteaDirAnotherTreeSize(t *testing.T) learnt {
	const settings = "GET /api/v1/settings/api"
	replies := pagedGiteaDir()
	replies[settings] = giteaReply{body: `{"max_response_items":50,"default_git_trees_per_page":3}`}
	warm := giteaTargetHarness(t, replies)
	warm.driver.treesPerPage = 2
	first, err := warm.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(3))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: listDir page 1 = (%+v, %v), want a continuation", first, err)
	}
	return learnt{
		after: first.Next, sent: warm.instance.arrived, first: []string{settings}, says: "records tree pages of",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := giteaNewHarnessOver(t, warm.instance, time.Now, WithListPages(pages)).driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(3), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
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
		after: first.Next, sent: h.instance.arrived, says: "records pages sent at a limit of",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(pages)).client.ListRepos(t.Context(), WithPageBound(2), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}

// giteaRunsAnotherLimit is giteaListAnotherLimit on the run list, which fixes
// its limit on its own path.
func giteaRunsAnotherLimit(t *testing.T) learnt {
	h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/actions/runs": `{"total_count":9,"workflow_runs":[{"id":9,"status":"queued"}]}`})
	h.driver.maxItems = 1
	first, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithPageBound(2))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRuns = Next %q, %v, want a continuation", first.Next, err)
	}
	return learnt{
		after: first.Next, sent: h.instance.arrived, says: "records pages sent at a limit of",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(pages)).client.ListRuns(t.Context(), giteaTestRef(), WithPageBound(2), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}

func gitlabOwnerOfAnotherKind(t *testing.T) learnt {
	lookup := gitlabDocumentRoute + " OwnerLookup"
	h := gitlabNewHarness(t, map[string]string{
		lookup:                           gitlabAliceLookup,
		"GET /api/v4/users/456/projects": `[{"id":5,"path_with_namespace":"alice/a"},{"id":6,"path_with_namespace":"alice/b"}]`,
		"GET /api/v4/projects/5/issues":  gitlabProjectIssues,
	})
	h.instance.answerHeader("X-Next-Page", "2")
	first, err := h.client.ListMyIssues(t.Context(), WithOwner("alice"))
	if err != nil || !strings.HasPrefix(string(first.Next), gitlabAcrossCursorPrefix) {
		t.Fatalf("Setup: ListMyIssues = (%+v, %v), want a continuation inside the user walk", first, err)
	}
	h.instance.mu.Lock()
	h.instance.routes[lookup] = `{"data":{"group":{"id":"gid://gitlab/Group/789","fullPath":"alice","webUrl":"w"},"user":null,"queryComplexity":{"score":3,"limit":200}}}`
	h.instance.mu.Unlock()
	return learnt{
		after: first.Next, sent: h.instance.arrived, first: []string{lookup}, says: "another kind of owner",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := gitlabNewHarnessOver(t, h.instance, WithListPages(pages)).client.ListMyIssues(t.Context(), WithOwner("alice"), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
}
