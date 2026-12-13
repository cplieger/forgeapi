package forgeapi_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// replacementID is the forge id of the repository created at the subject's
// address after the confirmed one, gateRepoID or gateMRID, left it.
const replacementID = 8

// reused is a client of a fake whose subject's address now holds another
// repository, with its own open pull request 1, and whose confirmed
// repository was renamed away; confirmed is the id the person confirmed.
type reused struct {
	client    *forgeapi.Client
	ref       forgeapi.RepoRef
	confirmed int64
}

func githubReused(t *testing.T, p forgeapi.Product, m *marks) reused {
	t.Helper()
	f := githubtest.New(t, p)
	f.SetUser(&githubtest.User{ID: 42, Login: "example-user", Scopes: []string{"repo"}})
	org := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	f.AddRepo(&githubtest.Repo{ID: replacementID, Owner: org, Name: "example", DefaultBranch: "main", Push: true, MergeCommit: true})
	f.AddRepo(&githubtest.Repo{ID: gateRepoID, Owner: org, Name: "example-old", DefaultBranch: "main", Push: true, MergeCommit: true})
	for _, repo := range []string{"example/example", "example/example-old"} {
		f.Pulls.Add(repo, &githubtest.PullRequest{
			Number: 1, State: "OPEN", Title: "Example pull request", Author: "example-user", HeadRef: "example-feature",
			HeadSHA: gateHead, BaseRef: "main", MergeState: "BLOCKED", AutoMerge: true,
		})
	}
	return reused{client: f.Client(t, "ghp_example", m.option()), ref: githubGateRef, confirmed: gateRepoID}
}

func gitlabReused(t *testing.T, m *marks) reused {
	t.Helper()
	f := gitlabtest.New(t)
	f.SetMetadata("19.5.0", "2fa7bc5d", false)
	f.AddProject(&gitlabtest.Project{ID: replacementID, Path: "group/app", Name: "app", Visibility: "private", AccessLevel: 40})
	f.AddProject(&gitlabtest.Project{ID: gateMRID, Path: "group/app-old", Name: "app-old", Visibility: "private", AccessLevel: 40})
	for _, id := range []int64{replacementID, gateMRID} {
		f.MergeRequests.Add(id, &gitlabtest.MergeRequest{
			IID: 1, Title: "Example merge request", State: "opened", Author: "example-user", SourceBranch: "example-feature",
			TargetBranch: "main", HeadSHA: gateHead, DetailedMergeStatus: "CI_STILL_RUNNING", PipelineStatus: "RUNNING", Mergeable: true, AutoMerge: true,
		})
	}
	return reused{client: f.Client(t, "glpat-example", m.option()), ref: gitlabGateRef, confirmed: gateMRID}
}

func giteaReused(t *testing.T, p forgeapi.Product, m *marks) reused {
	t.Helper()
	f := giteatest.New(t, p)
	f.SetUser(&giteatest.User{ID: 42, Login: "example-user"})
	f.AddRepo(&giteatest.Repo{ID: gateRepoID, Owner: "example", Name: "example-old", DefaultBranch: "main", Push: true})
	f.AddRepo(&giteatest.Repo{ID: replacementID, Owner: "example", Name: "example", DefaultBranch: "main", Push: true})
	for _, repo := range []string{"example/example", "example/example-old"} {
		f.Pulls.Add(repo, &giteatest.PullRequest{
			Number: 1, Title: "Example pull request", State: "open", Author: "example-user", HeadRef: "example-feature",
			HeadSHA: gateHead, BaseRef: "main", Mergeable: true, ChecksPending: true, Scheduled: true,
		})
	}
	return reused{client: f.Client(t, "example-token", m.option()), ref: giteaGateRef, confirmed: gateRepoID}
}

func reusedOnEveryProduct() map[string]func(*testing.T, *marks) reused {
	return map[string]func(*testing.T, *marks) reused{
		"github.com": func(t *testing.T, m *marks) reused { return githubReused(t, forgeapi.ProductGitHubCom, m) },
		"ghes":       func(t *testing.T, m *marks) reused { return githubReused(t, forgeapi.ProductGHES, m) },
		"gitlab_ce":  gitlabReused,
		"gitea":      func(t *testing.T, m *marks) reused { return giteaReused(t, forgeapi.ProductGitea, m) },
		"forgejo":    func(t *testing.T, m *marks) reused { return giteaReused(t, forgeapi.ProductForgejo, m) },
	}
}

// B4's gate on repository reuse: where another repository took the
// confirmed one's address, a merge, an arm and a cancel through the base
// answer moved with the confirmed id and write nothing, on every product.
// GitLab addresses the confirmed project by its id and so finds it at its
// new path; every other forge reads the address and finds the replacement's
// id (FA §12.1 fact 7).
func TestAMergeArmOrCancelOnAReusedAddressWritesNothing(t *testing.T) {
	calls := map[string]func(context.Context, *forgeapi.Client, reused) error{
		"merge": func(ctx context.Context, c *forgeapi.Client, r reused) error {
			req := forgeapi.MergeRequest{RepoForgeID: r.confirmed, HeadSHA: gateHead, BaseRef: "main"}
			if r.ref.Family == forgeapi.FamilyGitHub {
				req.Strategy = "merge"
			}
			_, err := c.MergePR(ctx, r.ref, forgeapi.PRRef{Number: 1}, req)
			return err
		},
		"arm": func(ctx context.Context, c *forgeapi.Client, r reused) error {
			req := forgeapi.MergeRequest{RepoForgeID: r.confirmed, HeadSHA: gateHead, BaseRef: "main", AutoMerge: true, ArmLatestHead: true}
			if r.ref.Family == forgeapi.FamilyGitHub {
				req.Strategy = "merge"
			}
			_, err := c.MergePR(ctx, r.ref, forgeapi.PRRef{Number: 1}, req)
			return err
		},
		"cancel": func(ctx context.Context, c *forgeapi.Client, r reused) error {
			return c.CancelAutoMerge(ctx, r.ref, forgeapi.PRRef{Number: 1}, forgeapi.CancelRequest{RepoForgeID: r.confirmed, HeadSHA: gateHead, BaseRef: "main"})
		},
	}
	for product, build := range reusedOnEveryProduct() {
		for name, call := range calls {
			t.Run(product+"_"+name, func(t *testing.T) {
				m := &marks{}
				r := build(t, m)
				from := m.count()
				err := call(t.Context(), r.client, r)
				var fe *forgeapi.Error
				if !errors.As(err, &fe) || fe.Kind != forgeapi.KindMoved || fe.Code != forgeapi.CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != r.confirmed {
					t.Fatalf("the call = %v, want moved, %s, naming id %d", err, forgeapi.CodeRepoRefStale, r.confirmed)
				}
				for _, a := range m.since(from) {
					if a.Write {
						t.Errorf("the call sent the write %s, want reads alone", a.Op)
					}
				}
			})
		}
	}
}

// The reconciliation read never answers the replacement's state: GitHub and
// the Gitea family read the address and refuse it moved, and GitLab reads
// the confirmed project by its id and names where it now lives.
func TestMergeStatusOnAReusedAddressNeverReadsTheReplacement(t *testing.T) {
	for product, build := range reusedOnEveryProduct() {
		t.Run(product, func(t *testing.T) {
			r := build(t, &marks{})
			got, err := r.client.MergeStatus(t.Context(), r.ref, forgeapi.PRRef{Number: 1}, r.confirmed)
			if r.ref.Family == forgeapi.FamilyGitLab {
				if err != nil || got.Moved == nil || got.Moved.ForgeID != r.confirmed || got.Moved.To == nil || got.Moved.To.Ref.Selector != "group/app-old" {
					t.Errorf("MergeStatus = (%+v, %v), want the confirmed project's state, moved to group/app-old", got, err)
				}
				return
			}
			var fe *forgeapi.Error
			if !errors.As(err, &fe) || fe.Kind != forgeapi.KindMoved || fe.Code != forgeapi.CodeRepoRefStale || got.State != forgeapi.PRStateUnknown {
				t.Errorf("MergeStatus = (%+v, %v), want moved, %s, and no state", got, err, forgeapi.CodeRepoRefStale)
			}
		})
	}
}

// A list at the reused address answers the replacement, named by its own
// forge id, so a caller comparing it with the stored id sees the reuse; a
// REST page with no pull request to name it reads the repository once
// (FA §5.2).
func TestListPRsOnAReusedAddressNamesTheReplacement(t *testing.T) {
	for product, build := range map[string]func(*testing.T) (*forgeapi.Client, forgeapi.RepoRef, func() int){
		"github.com": func(t *testing.T) (*forgeapi.Client, forgeapi.RepoRef, func() int) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.SetUser(&githubtest.User{ID: 42, Login: "example-user", Scopes: []string{"repo"}})
			f.AddRepo(&githubtest.Repo{ID: replacementID, Owner: forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}, Name: "example", DefaultBranch: "main"})
			return f.Client(t, "ghp_example"), githubGateRef, func() int { return f.Sent("GET /repos/example/example") }
		},
		"gitlab": func(t *testing.T) (*forgeapi.Client, forgeapi.RepoRef, func() int) {
			f := gitlabtest.New(t)
			f.AddProject(&gitlabtest.Project{ID: replacementID, Path: "group/app", Name: "app", Visibility: "private", AccessLevel: 40})
			return f.Client(t, "glpat-example"), gitlabGateRef, func() int { return f.Sent("GET /projects/group%2Fapp") }
		},
		"gitea": func(t *testing.T) (*forgeapi.Client, forgeapi.RepoRef, func() int) {
			f := giteatest.New(t, forgeapi.ProductGitea)
			f.SetUser(&giteatest.User{ID: 42, Login: "example-user"})
			f.AddRepo(&giteatest.Repo{ID: replacementID, Owner: "example", Name: "example", DefaultBranch: "main"})
			return f.Client(t, "example-token"), giteaGateRef, func() int { return f.Sent("GET /repos/example/example") }
		},
		"forgejo": func(t *testing.T) (*forgeapi.Client, forgeapi.RepoRef, func() int) {
			f := giteatest.New(t, forgeapi.ProductForgejo)
			f.SetUser(&giteatest.User{ID: 42, Login: "example-user"})
			f.AddRepo(&giteatest.Repo{ID: replacementID, Owner: "example", Name: "example", DefaultBranch: "main"})
			return f.Client(t, "example-token"), giteaGateRef, func() int { return f.Sent("GET /repos/example/example") }
		},
	} {
		t.Run(product, func(t *testing.T) {
			c, ref, repoReads := build(t)
			before := repoReads()
			page, err := c.ListPRs(t.Context(), ref)
			if err != nil || len(page.Items) != 0 || page.RepoForgeID != replacementID {
				t.Fatalf("ListPRs = (%d rows naming %d, %v), want an empty page naming %d", len(page.Items), page.RepoForgeID, err, replacementID)
			}
			if ref.Family == forgeapi.FamilyGitea && repoReads()-before != 1 {
				t.Errorf("ListPRs read the repository %d times, want once", repoReads()-before)
			}
		})
	}
}
