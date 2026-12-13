package forgeapi_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// The subject every gate case below merges, arms or cancels: one open pull
// request, number 1, at gateHead into main, in a repository whose forge id
// is the one the person confirmed.
const (
	gateHead   = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	gateRepoID = 3
	gateMRID   = 7
)

// marks records each attempt a client's hook sees, in order.
type marks struct {
	seen []forgeapi.Attempt
	mu   sync.Mutex
}

func (m *marks) option() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.seen = append(m.seen, a)
		return nil
	}})
}

func (m *marks) since(n int) []forgeapi.Attempt {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.seen[n:])
}

func (m *marks) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.seen)
}

// gateCase is one merge, arm or cancel on one product's fake: run sends it,
// sent answers each request the fake received after the mark, named by its
// route and, for a GraphQL document, its operation, and writes is the
// requests the forge's own documents make writes.
type gateCase struct {
	run    func(context.Context, *forgeapi.Client) error
	sent   func(from int) []string
	writes []string
}

func gateMerge(ref forgeapi.RepoRef, req forgeapi.MergeRequest) func(context.Context, *forgeapi.Client) error {
	return func(ctx context.Context, c *forgeapi.Client) error {
		out, err := c.MergePR(ctx, ref, forgeapi.PRRef{Number: 1}, req)
		if err == nil && out.Refusal != nil {
			return out.Refusal
		}
		return err
	}
}

func gateCancel(ref forgeapi.RepoRef, id int64) func(context.Context, *forgeapi.Client) error {
	return func(ctx context.Context, c *forgeapi.Client) error {
		return c.CancelAutoMerge(ctx, ref, forgeapi.PRRef{Number: 1}, forgeapi.CancelRequest{RepoForgeID: id, HeadSHA: gateHead, BaseRef: "main"})
	}
}

// The subject's address on each family.
var (
	githubGateRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	gitlabGateRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/app"}
	giteaGateRef  = forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "example/example"}
)

// githubGate is a GitHub fake of product p holding the subject in merge
// state state, armed where armed is set.
func githubGate(t *testing.T, p forgeapi.Product, state string, armed bool) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, p)
	f.SetUser(&githubtest.User{ID: 42, Login: "example-user", Scopes: []string{"repo"}})
	f.AddRepo(&githubtest.Repo{ID: gateRepoID, Owner: forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}, Name: "example", DefaultBranch: "main", Push: true, MergeCommit: true})
	f.Pulls.Add("example/example", &githubtest.PullRequest{
		Number: 1, State: "OPEN", Title: "Example pull request", Author: "example-user", HeadRef: "example-feature",
		HeadSHA: gateHead, BaseRef: "main", MergeState: state, AutoMerge: armed,
	})
	return f
}

// githubSent names each request f received after from: a GraphQL document
// by its operation, every other by its route.
func githubSent(t *testing.T, f *githubtest.Fake) func(int) []string {
	return func(from int) []string {
		var out []string
		for _, r := range f.Requests()[from:] {
			name := r.Route
			if r.Route == "POST /graphql" {
				var doc struct {
					Name string `json:"operationName"`
				}
				if err := json.Unmarshal([]byte(r.Body), &doc); err != nil {
					t.Errorf("Setup: decoding a document: %v", err)
				}
				name += " " + doc.Name
			}
			out = append(out, name)
		}
		return out
	}
}

// gitlabGate is a GitLab Community Edition 19.5 fake holding the subject's
// merge request at status, armed where armed is set; 19.5 is the floor of
// cancel_auto_merge (lib/api/merge_requests.rb:1009-1031).
func gitlabGate(t *testing.T, status, pipeline string, armed bool) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.SetMetadata("19.5.0", "2fa7bc5d", false)
	f.AddProject(&gitlabtest.Project{ID: gateMRID, Path: "group/app", Name: "app", Visibility: "private", AccessLevel: 40})
	f.MergeRequests.Add(gateMRID, &gitlabtest.MergeRequest{
		IID: 1, Title: "Example merge request", State: "opened", Author: "example-user", SourceBranch: "example-feature",
		TargetBranch: "main", HeadSHA: gateHead, DetailedMergeStatus: status, PipelineStatus: pipeline, Mergeable: true, AutoMerge: armed,
	})
	return f
}

func gitlabSent(f *gitlabtest.Fake) func(int) []string {
	return func(from int) []string {
		var out []string
		for _, r := range f.Requests()[from:] {
			out = append(out, r.Route)
		}
		return out
	}
}

// giteaGate is a Gitea or Forgejo fake holding the subject, its required
// checks pending where pending is set and its merge scheduled where
// scheduled is.
func giteaGate(t *testing.T, p forgeapi.Product, pending, scheduled bool) *giteatest.Fake {
	t.Helper()
	f := giteatest.New(t, p)
	f.SetUser(&giteatest.User{ID: 42, Login: "example-user"})
	f.AddRepo(&giteatest.Repo{ID: gateRepoID, Owner: "example", Name: "example", DefaultBranch: "main", Push: true})
	f.Pulls.Add("example/example", &giteatest.PullRequest{
		Number: 1, Title: "Example pull request", State: "open", Author: "example-user", HeadRef: "example-feature",
		HeadSHA: gateHead, BaseRef: "main", Mergeable: true, ChecksPending: pending, Scheduled: scheduled,
	})
	return f
}

func giteaSent(f *giteatest.Fake) func(int) []string {
	return func(from int) []string {
		var out []string
		for _, r := range f.Requests()[from:] {
			out = append(out, r.Route)
		}
		return out
	}
}

// B4's gate on the write mark: every base merge, arm and cancel row, REST
// and GraphQL, marks exactly the attempts its forge's documents make writes,
// one hook call per request, and nothing else, a version read, a target
// read and a reread included. The write routes are each forge's own:
// GitHub's merge-async and merge routes and the enablePullRequestAutoMerge
// and disablePullRequestAutoMerge mutations
// (https://docs.github.com/en/rest/pulls/pulls, https://docs.github.com/en/graphql/reference/mutations),
// GitLab's PUT .../merge and POST .../cancel_auto_merge
// (lib/api/merge_requests.rb:893-1031 at v19.6.3-ee), and the Gitea
// family's POST and DELETE .../pulls/{index}/merge
// (routers/api/v1/api.go at Gitea v1.27.3 and Forgejo v17.0.3).
func TestEveryMergeArmAndCancelMarksExactlyItsWrites(t *testing.T) {
	githubArm := forgeapi.MergeRequest{RepoForgeID: gateRepoID, HeadSHA: gateHead, BaseRef: "main", Strategy: "merge", AutoMerge: true, ArmLatestHead: true}
	githubNow := forgeapi.MergeRequest{RepoForgeID: gateRepoID, HeadSHA: gateHead, BaseRef: "main", Strategy: "merge"}
	gitlabNow := forgeapi.MergeRequest{RepoForgeID: gateMRID, HeadSHA: gateHead, BaseRef: "main"}
	gitlabArm := gitlabNow
	gitlabArm.AutoMerge = true
	giteaNow := forgeapi.MergeRequest{RepoForgeID: gateRepoID, HeadSHA: gateHead, BaseRef: "main", Intent: forgeapi.IntentNoSquash}
	giteaArm := giteaNow
	giteaArm.AutoMerge, giteaArm.ArmLatestHead = true, true
	const glMerge, glCancel = "PUT /projects/7/merge_requests/1/merge", "POST /projects/7/merge_requests/1/cancel_auto_merge"
	const gtMerge, gtCancel = "POST /repos/example/example/pulls/1/merge", "DELETE /repos/example/example/pulls/1/merge"

	cases := map[string]func(*testing.T, *marks) (*forgeapi.Client, gateCase){
		"github.com_merge": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := githubGate(t, forgeapi.ProductGitHubCom, "CLEAN", false)
			return f.Client(t, "ghp_example", m.option()), gateCase{run: gateMerge(githubGateRef, githubNow), sent: githubSent(t, f), writes: []string{"PUT /repos/example/example/pulls/1/merge-async"}}
		},
		"ghes_merge": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := githubGate(t, forgeapi.ProductGHES, "CLEAN", false)
			return f.Client(t, "ghp_example", m.option()), gateCase{run: gateMerge(githubGateRef, githubNow), sent: githubSent(t, f), writes: []string{"PUT /repos/example/example/pulls/1/merge"}}
		},
		"github.com_arm": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := githubGate(t, forgeapi.ProductGitHubCom, "BLOCKED", false)
			return f.Client(t, "ghp_example", m.option()), gateCase{run: gateMerge(githubGateRef, githubArm), sent: githubSent(t, f), writes: []string{"POST /graphql EnableAutoMerge"}}
		},
		"ghes_cancel": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := githubGate(t, forgeapi.ProductGHES, "BLOCKED", true)
			return f.Client(t, "ghp_example", m.option()), gateCase{run: gateCancel(githubGateRef, gateRepoID), sent: githubSent(t, f), writes: []string{"POST /graphql DisableAutoMerge"}}
		},
		"gitlab_merge": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := gitlabGate(t, "MERGEABLE", "SUCCESS", false)
			return f.Client(t, "glpat-example", m.option()), gateCase{run: gateMerge(gitlabGateRef, gitlabNow), sent: gitlabSent(f), writes: []string{glMerge}}
		},
		"gitlab_arm": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := gitlabGate(t, "CI_STILL_RUNNING", "RUNNING", false)
			return f.Client(t, "glpat-example", m.option()), gateCase{run: gateMerge(gitlabGateRef, gitlabArm), sent: gitlabSent(f), writes: []string{glMerge}}
		},
		"gitlab_cancel": func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := gitlabGate(t, "CI_STILL_RUNNING", "RUNNING", true)
			return f.Client(t, "glpat-example", m.option()), gateCase{run: gateCancel(gitlabGateRef, gateMRID), sent: gitlabSent(f), writes: []string{glCancel}}
		},
	}
	for name, p := range map[string]forgeapi.Product{"gitea": forgeapi.ProductGitea, "forgejo": forgeapi.ProductForgejo} {
		cases[name+"_merge"] = func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := giteaGate(t, p, false, false)
			return f.Client(t, "example-token", m.option()), gateCase{run: gateMerge(giteaGateRef, giteaNow), sent: giteaSent(f), writes: []string{gtMerge}}
		}
		// The arm is two writes: the merge form, refused 405 for the
		// pending checks, then the schedule (FA §5.3).
		cases[name+"_arm"] = func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := giteaGate(t, p, true, false)
			return f.Client(t, "example-token", m.option()), gateCase{run: gateMerge(giteaGateRef, giteaArm), sent: giteaSent(f), writes: []string{gtMerge, gtMerge}}
		}
		cases[name+"_cancel"] = func(t *testing.T, m *marks) (*forgeapi.Client, gateCase) {
			f := giteaGate(t, p, true, true)
			return f.Client(t, "example-token", m.option()), gateCase{run: gateCancel(giteaGateRef, gateRepoID), sent: giteaSent(f), writes: []string{gtCancel}}
		}
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			m := &marks{}
			c, test := build(t, m)
			from, sentFrom := m.count(), len(test.sent(0))
			if err := test.run(t.Context(), c); err != nil {
				t.Fatalf("the call = %v, want it to succeed", err)
			}
			attempts, sent := m.since(from), test.sent(sentFrom)
			if len(attempts) != len(sent) {
				t.Fatalf("%d attempts for the %d requests %v, want one each", len(attempts), len(sent), sent)
			}
			var marked, writes []string
			for i, a := range attempts {
				if a.Write {
					marked = append(marked, sent[i])
				}
				if slices.Contains(test.writes, sent[i]) {
					writes = append(writes, sent[i])
				}
			}
			if !slices.Equal(marked, test.writes) || !slices.Equal(writes, test.writes) {
				t.Errorf("marked %v of %v and sent the writes %v, want exactly %v marked", marked, sent, writes, test.writes)
			}
		})
	}
}
