package posturecensus

import (
	"context"
	"crypto/sha256"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	gtactions "github.com/cplieger/forgeapi/v3/gitea/actions"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	ghactions "github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/forgeapi/v3/github/attestations"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	ghmerge "github.com/cplieger/forgeapi/v3/github/merge"
	"github.com/cplieger/forgeapi/v3/github/owners"
	ghsecurity "github.com/cplieger/forgeapi/v3/github/security"
	"github.com/cplieger/forgeapi/v3/gitlab/ci"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	glmerge "github.com/cplieger/forgeapi/v3/gitlab/merge"
	glsecurity "github.com/cplieger/forgeapi/v3/gitlab/security"
	"github.com/cplieger/go/core/masked"
)

// Expected values: Error.Anonymous's godoc: every error a client builds
// carries whether that client was opened with Connection.Anonymous.

// golden is the module's exported surface, from this package's directory.
var golden = filepath.Join("..", "..", "api", "forgeapi.txt")

// postureCases calls every operation that answers an error, keyed as
// [censusOperations] reads api/forgeapi.txt: "<package path> <name>". Each
// call's arguments are zero, so it is refused locally or, past its checks, by
// the census hook, never sent.
var postureCases = map[string]func(ctx context.Context, c *forgeapi.Client) error{
	"./. AddComment": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.AddComment(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{}, forgeapi.NewComment{})
		return err
	},
	"./. AddLabels": func(ctx context.Context, c *forgeapi.Client) error {
		return c.AddLabels(ctx, forgeapi.RepoRef{}, forgeapi.LabelTarget{}, nil)
	},
	"./. AddReleaseAsset": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.AddReleaseAsset(ctx, forgeapi.RepoRef{}, "", forgeapi.NewAsset{})
		return err
	},
	"./. ArchiveRepo": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ArchiveRepo(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. CancelAutoMerge": func(ctx context.Context, c *forgeapi.Client) error {
		return c.CancelAutoMerge(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, forgeapi.CancelRequest{})
	},
	"./. CancelRun": func(ctx context.Context, c *forgeapi.Client) error {
		return c.CancelRun(ctx, forgeapi.RepoRef{}, forgeapi.RunRef{}, forgeapi.RunCancel{})
	},
	"./. CloseIssue": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CloseIssue(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{}, forgeapi.IssueClose{})
		return err
	},
	"./. ClosePR": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ClosePR(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{})
		return err
	},
	"./. CommitStatus": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CommitStatus(ctx, forgeapi.RepoRef{}, "")
		return err
	},
	"./. CreateIssue": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CreateIssue(ctx, forgeapi.RepoRef{}, forgeapi.NewIssue{})
		return err
	},
	"./. CreateLabel": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CreateLabel(ctx, forgeapi.RepoRef{}, forgeapi.NewLabel{})
		return err
	},
	"./. CreatePR": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CreatePR(ctx, forgeapi.RepoRef{}, forgeapi.NewPullRequest{})
		return err
	},
	"./. CreateRelease": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CreateRelease(ctx, forgeapi.RepoRef{}, forgeapi.NewRelease{})
		return err
	},
	"./. CreateTag": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.CreateTag(ctx, forgeapi.RepoRef{}, forgeapi.NewTag{})
		return err
	},
	"./. DeleteLabel": func(ctx context.Context, c *forgeapi.Client) error {
		return c.DeleteLabel(ctx, forgeapi.RepoRef{}, "")
	},
	"./. DeleteRelease": func(ctx context.Context, c *forgeapi.Client) error {
		return c.DeleteRelease(ctx, forgeapi.RepoRef{}, "")
	},
	"./. DeleteReleaseAsset": func(ctx context.Context, c *forgeapi.Client) error {
		return c.DeleteReleaseAsset(ctx, forgeapi.RepoRef{}, "", "")
	},
	"./. DeleteTag": func(ctx context.Context, c *forgeapi.Client) error {
		return c.DeleteTag(ctx, forgeapi.RepoRef{}, "")
	},
	"./. EditIssue": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.EditIssue(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{}, forgeapi.IssueEdit{})
		return err
	},
	"./. EditLabel": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.EditLabel(ctx, forgeapi.RepoRef{}, "", forgeapi.LabelEdit{})
		return err
	},
	"./. EditPR": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.EditPR(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, forgeapi.PREdit{})
		return err
	},
	"./. EditRelease": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.EditRelease(ctx, forgeapi.RepoRef{}, "", forgeapi.ReleaseEdit{})
		return err
	},
	"./. EditRepo": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.EditRepo(ctx, forgeapi.RepoRef{}, forgeapi.RepoEdit{})
		return err
	},
	"./. GrantCaps": func(ctx context.Context, c *forgeapi.Client) error {
		// A probe naming no owner: GitLab and the Gitea family answer GrantCaps
		// with no request, so only its own refusal reaches every family.
		_, err := c.GrantCaps(ctx, forgeapi.WithProbe(""))
		return err
	},
	"./. LatestRelease": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.LatestRelease(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. ListCommits": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListCommits(ctx, forgeapi.RepoRef{}, "")
		return err
	},
	"./. ListDir": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListDir(ctx, forgeapi.RepoRef{}, forgeapi.TreePath{})
		return err
	},
	"./. ListIssues": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListIssues(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. ListLabels": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListLabels(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. ListMyIssues": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListMyIssues(ctx)
		return err
	},
	"./. ListMyPRs": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListMyPRs(ctx)
		return err
	},
	"./. ListOwners": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListOwners(ctx)
		return err
	},
	"./. ListPRs": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListPRs(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. ListReleases": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListReleases(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. ListRepos": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListRepos(ctx)
		return err
	},
	"./. ListRuns": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListRuns(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. ListTags": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ListTags(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. LockIssue": func(ctx context.Context, c *forgeapi.Client) error {
		return c.LockIssue(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{}, forgeapi.IssueLock{})
	},
	"./. MergePR": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.MergePR(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, forgeapi.MergeRequest{})
		return err
	},
	"./. MergeResult": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.MergeResult(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, forgeapi.MergeTicket(""))
		return err
	},
	"./. MergeStatus": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.MergeStatus(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, 0)
		return err
	},
	"./. ReadFile": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReadFile(ctx, forgeapi.RepoRef{}, forgeapi.TreePath{})
		return err
	},
	"./. ReadIssue": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReadIssue(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{})
		return err
	},
	"./. ReadPR": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReadPR(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{})
		return err
	},
	"./. ReadRepo": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReadRepo(ctx, forgeapi.RepoSelector{})
		return err
	},
	"./. ReadRun": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReadRun(ctx, forgeapi.RepoRef{}, forgeapi.RunRef{})
		return err
	},
	"./. ReleaseByTag": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReleaseByTag(ctx, forgeapi.RepoRef{}, "")
		return err
	},
	"./. RemoveLabels": func(ctx context.Context, c *forgeapi.Client) error {
		return c.RemoveLabels(ctx, forgeapi.RepoRef{}, forgeapi.LabelTarget{}, nil)
	},
	"./. ReopenIssue": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReopenIssue(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{})
		return err
	},
	"./. ReopenPR": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ReopenPR(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{})
		return err
	},
	"./. RepoAffordances": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.RepoAffordances(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. RequestReview": func(ctx context.Context, c *forgeapi.Client) error {
		return c.RequestReview(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, nil)
	},
	"./. RerunFailedChecks": func(ctx context.Context, c *forgeapi.Client) error {
		return c.RerunFailedChecks(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, "")
	},
	"./. RerunFailedRun": func(ctx context.Context, c *forgeapi.Client) error {
		return c.RerunFailedRun(ctx, forgeapi.RepoRef{}, forgeapi.RunRef{})
	},
	"./. ResolveOwner": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ResolveOwner(ctx, "")
		return err
	},
	"./. ResolveRef": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.ResolveRef(ctx, forgeapi.RepoRef{}, "")
		return err
	},
	"./. SetCommitStatus": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.SetCommitStatus(ctx, forgeapi.RepoRef{}, "", forgeapi.NewCommitStatus{})
		return err
	},
	"./. SetDraft": func(ctx context.Context, c *forgeapi.Client) error {
		return c.SetDraft(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, false)
	},
	"./. SubmitReview": func(ctx context.Context, c *forgeapi.Client) error {
		return c.SubmitReview(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, forgeapi.NewReview{})
	},
	"./. UnarchiveRepo": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.UnarchiveRepo(ctx, forgeapi.RepoRef{})
		return err
	},
	"./. UnlockIssue": func(ctx context.Context, c *forgeapi.Client) error {
		return c.UnlockIssue(ctx, forgeapi.RepoRef{}, forgeapi.IssueRef{})
	},
	"./. UpdateBranch": func(ctx context.Context, c *forgeapi.Client) error {
		return c.UpdateBranch(ctx, forgeapi.RepoRef{}, forgeapi.PRRef{}, forgeapi.BranchUpdate{})
	},
	"./. Whoami": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := c.Whoami(ctx)
		return err
	},
	"./gitea/actions ApproveRun": func(ctx context.Context, c *forgeapi.Client) error {
		return gtactions.ApproveRun(ctx, c, forgeapi.RepoRef{}, 0)
	},
	"./gitea/actions RerunRun": func(ctx context.Context, c *forgeapi.Client) error {
		return gtactions.RerunRun(ctx, c, forgeapi.RepoRef{}, 0)
	},
	"./github/actions AddRunnerGroupRunner": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.AddRunnerGroupRunner(ctx, c, "", ghactions.GroupRunner{})
	},
	"./github/actions AddRunnerLabels": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.AddRunnerLabels(ctx, c, ghactions.Scope{}, 0, nil)
		return err
	},
	"./github/actions AddSelfHostedRepo": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.AddSelfHostedRepo(ctx, c, "", 0)
	},
	"./github/actions ApproveRun": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.ApproveRun(ctx, c, forgeapi.RepoRef{}, 0)
	},
	"./github/actions CreateRunnerGroup": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.CreateRunnerGroup(ctx, c, "", &ghactions.NewRunnerGroup{})
		return err
	},
	"./github/actions DeleteRunner": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.DeleteRunner(ctx, c, ghactions.Scope{}, 0)
	},
	"./github/actions DeleteRunnerGroup": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.DeleteRunnerGroup(ctx, c, "", 0)
	},
	"./github/actions DeleteVariable": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.DeleteVariable(ctx, c, &ghactions.VariableScope{}, "")
	},
	"./github/actions DisableWorkflow": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.DisableWorkflow(ctx, c, forgeapi.RepoRef{}, "")
	},
	"./github/actions DispatchWorkflow": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.DispatchWorkflow(ctx, c, forgeapi.RepoRef{}, "", &ghactions.Dispatch{})
		return err
	},
	"./github/actions EnableWorkflow": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.EnableWorkflow(ctx, c, forgeapi.RepoRef{}, "")
	},
	"./github/actions InboundDomains": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.InboundDomains(ctx, c)
		return err
	},
	"./github/actions ListJobs": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListJobs(ctx, c, forgeapi.RepoRef{}, 0, ghactions.Attempts(0))
		return err
	},
	"./github/actions ListQueuedRuns": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListQueuedRuns(ctx, c, forgeapi.RepoRef{})
		return err
	},
	"./github/actions ListRunnerGroupRepos": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListRunnerGroupRepos(ctx, c, "", 0)
		return err
	},
	"./github/actions ListRunnerGroupRunners": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListRunnerGroupRunners(ctx, c, "", 0)
		return err
	},
	"./github/actions ListRunnerGroups": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListRunnerGroups(ctx, c, "")
		return err
	},
	"./github/actions ListRunners": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListRunners(ctx, c, ghactions.Scope{})
		return err
	},
	"./github/actions ListSelfHostedRepos": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListSelfHostedRepos(ctx, c, "")
		return err
	},
	"./github/actions ListVariableRepos": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListVariableRepos(ctx, c, &ghactions.VariableScope{}, "")
		return err
	},
	"./github/actions ListVariables": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListVariables(ctx, c, &ghactions.VariableScope{})
		return err
	},
	"./github/actions ListWorkflowRuns": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListWorkflowRuns(ctx, c, forgeapi.RepoRef{}, "")
		return err
	},
	"./github/actions ListWorkflows": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ListWorkflows(ctx, c, forgeapi.RepoRef{})
		return err
	},
	"./github/actions PendingDeployments": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.PendingDeployments(ctx, c, forgeapi.RepoRef{}, 0)
		return err
	},
	"./github/actions ReadRunner": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ReadRunner(ctx, c, ghactions.Scope{}, 0)
		return err
	},
	"./github/actions ReadRunnerGroup": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ReadRunnerGroup(ctx, c, "", 0)
		return err
	},
	"./github/actions ReadVariable": func(ctx context.Context, c *forgeapi.Client) error {
		_, _, err := ghactions.ReadVariable(ctx, c, &ghactions.VariableScope{}, "")
		return err
	},
	"./github/actions ReadWorkflow": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.ReadWorkflow(ctx, c, forgeapi.RepoRef{}, "")
		return err
	},
	"./github/actions RemoveCustomRunnerLabels": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.RemoveCustomRunnerLabels(ctx, c, ghactions.Scope{}, 0)
		return err
	},
	"./github/actions RemoveRunnerGroupRunner": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.RemoveRunnerGroupRunner(ctx, c, "", ghactions.GroupRunner{})
	},
	"./github/actions RemoveRunnerLabel": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.RemoveRunnerLabel(ctx, c, ghactions.Scope{}, 0, "")
		return err
	},
	"./github/actions RemoveSelfHostedRepo": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.RemoveSelfHostedRepo(ctx, c, "", 0)
	},
	"./github/actions RerunRun": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.RerunRun(ctx, c, forgeapi.RepoRef{}, 0, ghactions.Rerun{})
	},
	"./github/actions ReviewDeployments": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.ReviewDeployments(ctx, c, forgeapi.RepoRef{}, 0, &ghactions.DeploymentReview{})
	},
	"./github/actions SelfHostedPolicy": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.SelfHostedPolicy(ctx, c, "")
		return err
	},
	"./github/actions SetRunnerGroupRepos": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.SetRunnerGroupRepos(ctx, c, "", 0, nil)
	},
	"./github/actions SetRunnerGroupRunners": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.SetRunnerGroupRunners(ctx, c, "", 0, nil)
	},
	"./github/actions SetRunnerLabels": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.SetRunnerLabels(ctx, c, ghactions.Scope{}, 0, nil)
		return err
	},
	"./github/actions SetSelfHostedPolicy": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.SetSelfHostedPolicy(ctx, c, "", ghactions.Enabled(0))
	},
	"./github/actions SetSelfHostedRepos": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.SetSelfHostedRepos(ctx, c, "", nil)
	},
	"./github/actions SetVariable": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.SetVariable(ctx, c, &ghactions.VariableScope{}, &ghactions.VariableValue{})
	},
	"./github/actions SetVariableRepos": func(ctx context.Context, c *forgeapi.Client) error {
		return ghactions.SetVariableRepos(ctx, c, &ghactions.VariableScope{}, "", nil)
	},
	"./github/actions UpdateRunnerGroup": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.UpdateRunnerGroup(ctx, c, "", 0, &ghactions.RunnerGroupChange{})
		return err
	},
	"./github/actions WorkflowUsage": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghactions.WorkflowUsage(ctx, c, forgeapi.RepoRef{}, "")
		return err
	},
	"./github/apps AddUserInstallationRepo": func(ctx context.Context, c *forgeapi.Client) error {
		return apps.AddUserInstallationRepo(ctx, c, apps.InstallationRepo{})
	},
	"./github/apps ConvertManifest": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ConvertManifest(ctx, c, masked.Secret{})
		return err
	},
	"./github/apps DeleteInstallation": func(ctx context.Context, c *forgeapi.Client) error {
		return apps.DeleteInstallation(ctx, c, 0)
	},
	"./github/apps ListInstallationRepos": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ListInstallationRepos(ctx, c)
		return err
	},
	"./github/apps ListInstallations": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ListInstallations(ctx, c)
		return err
	},
	"./github/apps ListUserInstallationRepos": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ListUserInstallationRepos(ctx, c, 0)
		return err
	},
	"./github/apps ListUserInstallations": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ListUserInstallations(ctx, c)
		return err
	},
	"./github/apps ReadApp": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ReadApp(ctx, c)
		return err
	},
	"./github/apps ReadInstallation": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ReadInstallation(ctx, c, 0)
		return err
	},
	"./github/apps ReadInstallationRepo": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := apps.ReadInstallationRepo(ctx, c, 0)
		return err
	},
	"./github/apps RemoveUserInstallationRepo": func(ctx context.Context, c *forgeapi.Client) error {
		return apps.RemoveUserInstallationRepo(ctx, c, apps.InstallationRepo{})
	},
	"./github/apps SuspendInstallation": func(ctx context.Context, c *forgeapi.Client) error {
		return apps.SuspendInstallation(ctx, c, 0)
	},
	"./github/apps UnsuspendInstallation": func(ctx context.Context, c *forgeapi.Client) error {
		return apps.UnsuspendInstallation(ctx, c, 0)
	},
	"./github/attestations List": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := attestations.List(ctx, c, forgeapi.RepoRef{}, [sha256.Size]byte{}, "")
		return err
	},
	"./github/merge CancelAutoMerge": func(ctx context.Context, c *forgeapi.Client) error {
		return ghmerge.CancelAutoMerge(ctx, c, forgeapi.RepoRef{}, 0, ghmerge.CancelRequest{})
	},
	"./github/merge Dequeue": func(ctx context.Context, c *forgeapi.Client) error {
		return ghmerge.Dequeue(ctx, c, forgeapi.RepoRef{}, 0, ghmerge.CancelRequest{})
	},
	"./github/merge ListTargets": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghmerge.ListTargets(ctx, c, forgeapi.RepoRef{}, 0, nil)
		return err
	},
	"./github/merge Merge": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghmerge.Merge(ctx, c, forgeapi.RepoRef{}, 0, ghmerge.Request{})
		return err
	},
	"./github/merge ReadQueue": func(ctx context.Context, c *forgeapi.Client) error {
		_, _, err := ghmerge.ReadQueue(ctx, c, forgeapi.RepoRef{}, "")
		return err
	},
	"./github/merge ReadTarget": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghmerge.ReadTarget(ctx, c, forgeapi.RepoRef{}, 0)
		return err
	},
	"./github/merge Status": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghmerge.Status(ctx, c, forgeapi.RepoRef{}, 0, 0, forgeapi.MergeTicket(""))
		return err
	},
	"./github/owners ReadByID": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := owners.ReadByID(ctx, c, 0)
		return err
	},
	"./github/owners ReadPlan": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := owners.ReadPlan(ctx, c, "")
		return err
	},
	"./github/security Assign": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.Assign(ctx, c, forgeapi.RepoRef{}, ghsecurity.Class(0), "", nil)
		return err
	},
	"./github/security ClearValidity": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.ClearValidity(ctx, c, forgeapi.RepoRef{}, "")
		return err
	},
	"./github/security ConfirmFinding": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.ConfirmFinding(ctx, c, forgeapi.RepoRef{}, ghsecurity.Class(0), "")
		return err
	},
	"./github/security ListFindings": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.ListFindings(ctx, c, forgeapi.RepoRef{}, ghsecurity.Class(0), &ghsecurity.Filter{})
		return err
	},
	"./github/security ListInstances": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.ListInstances(ctx, c, forgeapi.RepoRef{}, "", ghsecurity.InstanceFilter{})
		return err
	},
	"./github/security ListLocations": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.ListLocations(ctx, c, forgeapi.RepoRef{}, "")
		return err
	},
	"./github/security SetState": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.SetState(ctx, c, forgeapi.RepoRef{}, ghsecurity.Class(0), "", ghsecurity.StateChange{})
		return err
	},
	"./github/security SetValidity": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ghsecurity.SetValidity(ctx, c, forgeapi.RepoRef{}, "", ghsecurity.Validity(0))
		return err
	},
	"./gitlab/ci PlayManualJobs": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := ci.PlayManualJobs(ctx, c, forgeapi.RepoRef{}, 0)
		return err
	},
	"./gitlab/merge ListCompleted": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glmerge.ListCompleted(ctx, c, forgeapi.RepoRef{}, 0)
		return err
	},
	"./gitlab/merge ListTargets": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glmerge.ListTargets(ctx, c, forgeapi.RepoRef{}, 0, nil)
		return err
	},
	"./gitlab/merge Merge": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glmerge.Merge(ctx, c, forgeapi.RepoRef{}, 0, glmerge.Request{})
		return err
	},
	"./gitlab/merge ReadTarget": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glmerge.ReadTarget(ctx, c, forgeapi.RepoRef{}, 0)
		return err
	},
	"./gitlab/merge Status": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glmerge.Status(ctx, c, forgeapi.RepoRef{}, 0, 0)
		return err
	},
	"./gitlab/security ConfirmFinding": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glsecurity.ConfirmFinding(ctx, c, "")
		return err
	},
	"./gitlab/security ListFindings": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glsecurity.ListFindings(ctx, c, glsecurity.Scope{}, glsecurity.Class(0), &glsecurity.Filter{})
		return err
	},
	"./gitlab/security SetState": func(ctx context.Context, c *forgeapi.Client) error {
		_, err := glsecurity.SetState(ctx, c, "", glsecurity.StateChange{})
		return err
	},
}

// operation is the key of the manifest declaration line, read as Go, where
// it declares an operation of a client, else "": a method of the root's
// Client, or a function or method taking a client among its top-level
// parameters, answering an error last.
func operation(t *testing.T, section, line string) string {
	t.Helper()
	if !strings.HasPrefix(line, "func ") {
		return ""
	}
	f, err := parser.ParseFile(token.NewFileSet(), "", "package p\n"+line, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("Setup: reading %q as Go: %v", line, err)
	}
	fd, ok := f.Decls[0].(*ast.FuncDecl)
	if !ok || fd.Type.Results == nil {
		return ""
	}
	results := fd.Type.Results.List
	if last, ok := results[len(results)-1].Type.(*ast.Ident); !ok || last.Name != "error" {
		return ""
	}
	name := fd.Name.Name
	if fd.Recv != nil {
		recv := types.ExprString(fd.Recv.List[0].Type)
		if recv == "*Client" && section == "./." {
			return section + " " + name
		}
		name = strings.TrimPrefix(recv, "*") + "." + name
	}
	for _, param := range fd.Type.Params.List {
		if typ := types.ExprString(param.Type); typ == "*forgeapi.Client" || typ == "*Client" && section == "./." {
			return section + " " + name
		}
	}
	return ""
}

// TestTheCensusReadsAnOperationByItsSignature holds [operation] to its rule
// on declarations the manifest does not hold today: a generic function and a
// client of any parameter name count, a client inside a callback's type, a
// function answering no error and a method of another root type do not.
func TestTheCensusReadsAnOperationByItsSignature(t *testing.T) {
	for _, tc := range []struct{ section, line, want string }{
		{"./x", "func ReadNext[T any](ctx context.Context, client *forgeapi.Client) (T, error)", "./x ReadNext"},
		{"./x", "func (s *Scope) Read(ctx context.Context, cl *forgeapi.Client, id int64) error", "./x Scope.Read"},
		{"./x", "func ValidateWith(f func(context.Context, *forgeapi.Client, string) error) error", ""},
		{"./x", "func Count(ctx context.Context, c *forgeapi.Client) int", ""},
		{"./.", "func (s *StaticSource) Token(ctx context.Context) (masked.Secret, error)", ""},
		{"./.", "func (c *Client) Whoami(ctx context.Context) (Account, error)", "./. Whoami"},
	} {
		if got := operation(t, tc.section, tc.line); got != tc.want {
			t.Errorf("operation(%q, %q) = %q, want %q", tc.section, tc.line, got, tc.want)
		}
	}
}

// censusOperations is every operation api/forgeapi.txt records that answers
// an error, keyed "<package path> <name>".
func censusOperations(t *testing.T) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("Setup: reading %s: %v", golden, err)
	}
	ops, section := map[string]bool{}, ""
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSuffix(line, "\n")
		if rest, ok := strings.CutPrefix(line, "## package "); ok {
			_, path, _ := strings.Cut(rest, " (")
			section = strings.TrimSuffix(path, ")")
			continue
		}
		if strings.HasSuffix(section, "test") {
			continue
		}
		if key := operation(t, section, line); key != "" {
			ops[key] = true
		}
	}
	return ops
}

// errCensus is the census hook's refusal of every attempt past Open's.
var errCensus = errors.New("the census sends nothing")

// censusClient is a client of family's fake, anonymous or with a token, whose
// every attempt after Open's is refused by the census hook.
func censusClient(t *testing.T, family string, anonymous bool) *forgeapi.Client {
	t.Helper()
	tok := "census-token"
	if anonymous {
		tok = ""
	}
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Op == "Open" {
			return nil
		}
		return errCensus
	}})
	switch family {
	case "./github/":
		return githubtest.New(t, forgeapi.ProductGitHubCom).Client(t, tok, hook)
	case "./gitlab/":
		return gitlabtest.New(t).Client(t, tok, hook)
	}
	return giteatest.New(t, forgeapi.ProductForgejo).Client(t, tok, hook)
}

// TestEveryOperationsErrorCarriesItsClientsPosture runs every operation that
// answers an error on an anonymous client and on one with a token of each
// family that serves it: each answers a *forgeapi.Error whose Anonymous is its
// client's. A root method runs on every family. An operation the manifest
// gains fails here until it has a case.
func TestEveryOperationsErrorCarriesItsClientsPosture(t *testing.T) {
	ops := censusOperations(t)
	if len(ops) < 140 {
		t.Fatalf("Setup: %s names %d operations, want the root's and the extensions' (at least 140)", golden, len(ops))
	}
	for key := range ops {
		if postureCases[key] == nil {
			t.Errorf("operation %q has no census case", key)
		}
	}
	for key := range postureCases {
		if !ops[key] {
			t.Errorf("census case %q names no operation of %s", key, golden)
		}
	}
	for _, family := range []string{"./github/", "./gitlab/", "./gitea/"} {
		for _, anonymous := range []bool{true, false} {
			client := censusClient(t, family, anonymous)
			for key, call := range postureCases {
				if !strings.HasPrefix(key, family) && !strings.HasPrefix(key, "./. ") {
					continue
				}
				err := call(t.Context(), client)
				fe, ok := errors.AsType[*forgeapi.Error](err)
				switch {
				case !ok:
					t.Errorf("%s on a %s client, anonymous %v = %v, want a *forgeapi.Error", key, family, anonymous, err)
				case fe.Anonymous != anonymous:
					t.Errorf("%s on a %s client, anonymous %v = %v with Anonymous %v, want the client's", key, family, anonymous, err, fe.Anonymous)
				}
			}
		}
	}
}
