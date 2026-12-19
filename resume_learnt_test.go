package forgeapi

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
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
		"github_listdir_offset_past_its_tree":                                    githubDirPastItsTree,
		"github_listowners_fine_grained_token":                                   githubOwnerResume{minter: "unit-placeholder", token: "github_pat_placeholder", prefix: githubCursorPrefix, says: "one page"}.learnt,
		"github_listowners_app_walk_on_another_kind":                             githubOwnerResume{minter: "ghu_placeholder", token: "unit-placeholder", prefix: githubOrgsCursorPrefix, says: "another kind of token"}.learnt,
		"github_listowners_app_walk_under_a_classic_token_on_a_warm_client":      githubOwnerResume{minter: "ghu_placeholder", token: "ghp_placeholder", prefix: githubOrgsCursorPrefix, says: "another kind of token", held: TokenClassic}.learnt,
		"github_listowners_app_walk_under_a_fine_grained_token_on_a_warm_client": githubOwnerResume{minter: "ghu_placeholder", token: "github_pat_placeholder", prefix: githubOrgsCursorPrefix, says: "one page", held: TokenFineGrained}.learnt,
		"gitea_listdir_another_tree_page_size":                                   giteaDirAnotherTreeSize(false),
		"gitea_listdir_another_tree_page_size_on_a_warm_client":                  giteaDirAnotherTreeSize(true),
		"gitea_list_another_limit_on_a_warm_client":                              giteaListAnotherLimit,
		"gitea_listruns_another_limit_on_a_warm_client":                          giteaRunsAnotherLimit,
		"gitea_listcommits_another_limit_on_a_warm_client":                       giteaCommitsAnotherLimit,
		"gitlab_owner_now_of_another_kind":                                       gitlabMyIssuesOwner{now: gitlabAliceGroup, code: CodeCursorInvalid, says: "another kind of owner"}.learnt,
		"gitlab_owner_now_without_its_namespace":                                 gitlabMyIssuesOwner{now: gitlabOwnerNeither, code: CodeOwnerUnresolved, says: "no namespace the route reads"}.learnt,
		"gitlab_listrepos_numeric_owner_minted_on_the_user_route_now_a_group":    gitlabNumericOwner{now: gitlabNumericGroup}.learnt,
		"gitlab_listrepos_numeric_owner_minted_on_the_group_route_now_a_user":    gitlabNumericOwner{onGroup: true, now: gitlabNumericUser}.learnt,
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

func githubDirPastItsTree(t *testing.T) learnt {
	h := githubNewHarness(t, filesRoutes())
	set, err := githubListOptions([]ListOption{WithPageBound(2)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	after := Cursor(h.driver.core.PageCall(transport.CallName{Op: "ListDir", Scope: githubTestRef().Encode(), Ref: "main", Path: "docs"}, &set).MintPosition(githubDirPrefix, filesDocs, "99"))
	return learnt{
		after: after, sent: h.instance.arrived, first: []string{filesPin, filesDocsGET}, code: CodeCursorInvalid, says: "no entry of its tree",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			page, err := githubNewHarnessOver(t, h.instance, WithListPages(pages)).driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(after))
			return page.Next, page.Partial, err
		},
	}
}

// A held kind other than TokenUnknown resumes on a client already holding it.
type githubOwnerResume struct {
	minter, token, prefix, says string
	held                        TokenKind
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
		if o.held != TokenUnknown {
			warmed[pages] = ownerClientOn(t, "github", srv, tokens(o.token), WithListPages(pages))
			if who, err := warmed[pages].Whoami(t.Context()); err != nil || who.Credential != o.held {
				t.Fatalf("Setup: Whoami under %s = (%v, %v), want the token kind %v", o.token, who.Credential, err, o.held)
			}
		}
	}
	l := learnt{
		after: first.Next, sent: f.arrived, first: []string{githubVersionsRoute}, code: CodeCursorInvalid, says: o.says,
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			client := warmed[pages]
			if client == nil {
				client = ownerClientOn(t, "github", srv, tokens(o.token), WithListPages(pages))
			}
			page, err := client.ListOwners(t.Context(), WithPageBound(1), WithAfter(first.Next))
			return page.Next, page.Partial, err
		},
	}
	if o.held != TokenUnknown {
		l.first = nil
	}
	return l
}

// giteaDirAnotherTreeSize mints a tree walk sent at pages of 2 and resumes it
// where the instance's settings give 3, read by the resume or, warm, already
// held.
func giteaDirAnotherTreeSize(warm bool) func(t *testing.T) learnt {
	return func(t *testing.T) learnt {
		const settings = "GET /api/v1/settings/api"
		replies := pagedGiteaDir()
		replies[settings] = giteaReply{body: `{"max_response_items":50,"default_git_trees_per_page":3}`}
		h := giteaTargetHarness(t, replies)
		h.driver.treesPerPage = 2
		first, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(3))
		if err != nil || first.Next == "" {
			t.Fatalf("Setup: listDir page 1 = (%+v, %v), want a continuation", first, err)
		}
		l := learnt{
			after: first.Next, sent: h.instance.arrived, first: []string{settings}, code: CodeCursorInvalid, says: "records tree pages of",
			resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
				resumer := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(pages)).driver
				if warm {
					resumer.treesPerPage = 3
				}
				page, err := resumer.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(3), WithAfter(first.Next))
				return page.Next, page.Partial, err
			},
		}
		if warm {
			l.first = nil
		}
		return l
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

// giteaCommitsAnotherLimit mints a commit walk sent at a limit of 1 and
// resumes it on a client holding a maximum giving 2, which fixes its limit
// past the zero-budget return.
func giteaCommitsAnotherLimit(t *testing.T) learnt {
	h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 1, path: ""}): gtCommitRows(gtSpan{total: 3, from: 0, to: 1})})
	h.driver.maxItems = 1
	first, err := h.client.ListCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListCommits = Next %q, %v, want a continuation", first.Next, err)
	}
	return learnt{
		after: first.Next, sent: h.instance.arrived, code: CodeCursorInvalid, says: "records pages sent at a limit of",
		resume: func(t *testing.T, pages int) (Cursor, *Partial, error) {
			resumer := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(pages))
			resumer.driver.maxItems = 50
			page, err := resumer.client.ListCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithAfter(first.Next))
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
		"GET /api/v4/users/456/projects": `[{"id":5,"path_with_namespace":"alice/a"},{"id":6,"path_with_namespace":"alice/b"}]`,
		"GET /api/v4/projects/5/issues":  gitlabProjectIssues,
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

// An all-digit owner is resolved by the lookup, which a resumed walk sends
// past its zero-budget return.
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
