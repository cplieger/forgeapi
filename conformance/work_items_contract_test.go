package conformance

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The canonical issue every issue fixture carries.
const (
	issueNumber  = 1
	issueForgeID = 11
	issueTitle   = "Example issue"
	issueBody    = "Example issue body."
	issueWebURL  = "https://forge.example/example/example/issues/1"
	issueType    = "Bug"
	labelColor   = "#ededed"
	labelDesc    = "Example label."
	commentCount = 3
	// The canonical comment the comment fixtures carry.
	commentForgeID = 21
	commentBody    = "Example comment."
	labelTextColor = "#333333"
)

// The canonical work-item times.
var (
	createdAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	closedAt  = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	dueDate   = time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
)

// workItemOperations is the contract's issue, label, check, run, release and
// tag operations.
var workItemOperations = []operation{
	{
		method: "Client.ListIssues",
		zero:   forgeapi.Page[forgeapi.Issue]{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListIssues(ctx, s.repo)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Issue]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Issue])
			return append(issueChecks("Items[].", p, first(g.Items)), []check{
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:    "Client.ListMyIssues",
		zero:      forgeapi.Page[forgeapi.Issue]{},
		errorArms: []string{ownerUnresolved, "Total, under a user's owner scope"},
		invoke: func(ctx context.Context, c *forgeapi.Client, _ subject) (any, error) {
			return c.ListMyIssues(ctx)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Issue]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Issue])
			return append(issueChecks("Items[].", p, first(g.Items)), []check{
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:     "Client.ReadIssue",
		zero:       forgeapi.Issue{},
		readsIssue: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReadIssue(ctx, s.repo, s.issue)
		},
		expect: func(p spec.Product, got any) []check {
			return issueChecks("", p, got.(forgeapi.Issue))
		},
	},
	{
		method:   "Client.CreateIssue",
		zero:     forgeapi.Issue{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CreateIssue(ctx, s.repo, forgeapi.NewIssue{Title: s.prefix + issueTitle, Body: issueBody, Labels: []string{s.label}})
		},
		expect: func(p spec.Product, got any) []check {
			return issueChecks("", p, got.(forgeapi.Issue))
		},
	},
	{
		method:   "Client.CloseIssue",
		zero:     forgeapi.Issue{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CloseIssue(ctx, s.repo, s.issue, forgeapi.IssueClose{})
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Issue)
			return replaced(issueChecks("", p, g),
				eq("State", g.State, forgeapi.IssueStateClosed),
				eq("ClosedAt", g.ClosedAt, closedAt),
				eq("CloseReason", g.CloseReason, forgeapi.CloseCompleted))
		},
	},
	{
		method:   "Client.ReopenIssue",
		zero:     forgeapi.Issue{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReopenIssue(ctx, s.repo, s.issue)
		},
		expect: func(p spec.Product, got any) []check {
			return issueChecks("", p, got.(forgeapi.Issue))
		},
	},
	{
		method:   "Client.EditIssue",
		zero:     forgeapi.Issue{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.EditIssue(ctx, s.repo, s.issue, forgeapi.IssueEdit{Title: new(s.prefix + issueTitle)})
		},
		expect: func(p spec.Product, got any) []check {
			return issueChecks("", p, got.(forgeapi.Issue))
		},
	},
	{
		method:   "Client.LockIssue",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			lock := forgeapi.IssueLock{Reason: forgeapi.LockResolved}
			if s.product == spec.GitLab {
				lock = forgeapi.IssueLock{}
			}
			return nil, c.LockIssue(ctx, s.repo, s.issue, lock)
		},
		errorArms: []string{verbAbsentBefore17},
	},
	{
		method:   "Client.UnlockIssue",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.UnlockIssue(ctx, s.repo, s.issue)
		},
		errorArms: []string{verbAbsentBefore17},
	},
	{
		method:   "Client.AddComment",
		zero:     forgeapi.Comment{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.AddComment(ctx, s.repo, s.issue, forgeapi.NewComment{Body: commentBody})
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Comment)
			return []check{
				eq("ForgeID", g.ForgeID, int64(commentForgeID)),
				eq("Body", g.Body, commentBody),
				eq("Author", g.Author, author),
				eq("AuthorKind", g.AuthorKind, forgeapi.AccountKindUser),
				eq("WebURL", g.WebURL, issueWebURL+"#issuecomment-21"),
				eq("CreatedAt", g.CreatedAt, createdAt),
				eq("UpdatedAt", g.UpdatedAt, updatedAt),
			}
		},
	},
	{
		method: "Client.ListLabels",
		zero:   forgeapi.Page[forgeapi.Label]{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListLabels(ctx, s.repo)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Label]).Items) },
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Label])
			return append(labelChecks("Items[].", first(g.Items)), []check{
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:   "Client.AddLabels",
		mutation: true,
		names:    1,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.AddLabels(ctx, s.repo, forgeapi.LabelTarget{Issue: s.issue}, []string{s.label})
		},
	},
	{
		method:   "Client.RemoveLabels",
		mutation: true,
		names:    1,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.RemoveLabels(ctx, s.repo, forgeapi.LabelTarget{Issue: s.issue}, []string{s.label})
		},
	},
	{
		method:   "Client.CreateLabel",
		zero:     forgeapi.Label{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CreateLabel(ctx, s.repo, forgeapi.NewLabel{Name: s.label, Color: labelColor, Description: labelDesc})
		},
		expect: func(_ spec.Product, got any) []check { return labelChecks("", got.(forgeapi.Label)) },
	},
	{
		method:   "Client.EditLabel",
		zero:     forgeapi.Label{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.EditLabel(ctx, s.repo, s.label, forgeapi.LabelEdit{Description: new(labelDesc)})
		},
		expect: func(_ spec.Product, got any) []check { return labelChecks("", got.(forgeapi.Label)) },
	},
	{
		method:   "Client.DeleteLabel",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.DeleteLabel(ctx, s.repo, s.label)
		},
	},
	{
		method: "Client.CommitStatus",
		zero:   forgeapi.CommitChecks{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CommitStatus(ctx, s.repo, s.ref)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.CommitChecks)
			return append(checkChecks("Contexts[].", first(g.Contexts)), []check{
				eq("Ref", g.Ref, headSHA),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("State", g.State, forgeapi.CheckPassing),
				eq("Passing", g.Passing, 1),
				eq("Failing", g.Failing, 0),
				eq("Pending", g.Pending, 0),
				eq("Neutral", g.Neutral, 0),
				eq("Unknown", g.Unknown, 0),
				eq("Total", g.Total, 1),
			}...)
		},
	},
	{
		method:   "Client.SetCommitStatus",
		zero:     forgeapi.CheckContext{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.SetCommitStatus(ctx, s.repo, s.ref, forgeapi.NewCommitStatus{
				Context: statusContext, Description: statusDesc, TargetURL: statusTarget, State: forgeapi.StatusSuccess,
			})
		},
		expect: func(_ spec.Product, got any) []check { return checkChecks("", got.(forgeapi.CheckContext)) },
	},
	{
		method:    "Client.ListRuns",
		zero:      forgeapi.Page[forgeapi.Run]{},
		errorArms: []string{"Next, under a since bound"},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListRuns(ctx, s.repo)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Run]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Run])
			return append(runChecks("Items[].", p, first(g.Items)), []check{
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:  "Client.ReadRun",
		zero:    forgeapi.Run{},
		resolve: resolveRun,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReadRun(ctx, s.repo, s.run)
		},
		expect: func(p spec.Product, got any) []check { return runChecks("", p, got.(forgeapi.Run)) },
	},
	{
		method:    "Client.RerunFailedRun",
		mutation:  true,
		errorArms: []string{rerunJobs, verbAbsentBefore17},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.RerunFailedRun(ctx, s.repo, s.run)
		},
	},
	{
		method:   "Client.CancelRun",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.CancelRun(ctx, s.repo, s.run, forgeapi.RunCancel{})
		},
	},
	{
		method: "Client.ListReleases",
		zero:   forgeapi.Page[forgeapi.Release]{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListReleases(ctx, s.repo)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Release]).Items) },
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Release])
			return append(releaseChecks("Items[].", first(g.Items)), []check{
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:  "Client.LatestRelease",
		zero:    forgeapi.Release{},
		resolve: resolvePublished,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.LatestRelease(ctx, s.repo)
		},
		expect: func(_ spec.Product, got any) []check { return releaseChecks("", got.(forgeapi.Release)) },
	},
	{
		method:  "Client.ReleaseByTag",
		zero:    forgeapi.Release{},
		resolve: resolveRelease,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReleaseByTag(ctx, s.repo, s.tag)
		},
		expect: func(_ spec.Product, got any) []check { return releaseChecks("", got.(forgeapi.Release)) },
	},
	{
		method:   "Client.CreateRelease",
		zero:     forgeapi.Release{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CreateRelease(ctx, s.repo, forgeapi.NewRelease{TagName: s.tag, Name: s.prefix + releaseName, Body: releaseBody, Target: s.ref})
		},
		expect: func(_ spec.Product, got any) []check { return releaseChecks("", got.(forgeapi.Release)) },
	},
	{
		method:    "Client.ListTags",
		zero:      forgeapi.Page[forgeapi.Tag]{},
		errorArms: []string{"Items[].Commit, under WithTagPrefix", "Next, under WithTagPrefix", "Total, under WithTagPrefix"},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListTags(ctx, s.repo)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Tag]).Items) },
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Tag])
			return append(tagChecks("Items[].", first(g.Items)), []check{
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:   "Client.EditRelease",
		zero:     forgeapi.Release{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.EditRelease(ctx, s.repo, s.tag, forgeapi.ReleaseEdit{Body: new(releaseBody)})
		},
		expect: func(_ spec.Product, got any) []check { return releaseChecks("", got.(forgeapi.Release)) },
	},
	{
		method:   "Client.DeleteRelease",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.DeleteRelease(ctx, s.repo, s.tag)
		},
	},
	{
		method:   "Client.AddReleaseAsset",
		zero:     forgeapi.Asset{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			asset := forgeapi.NewAsset{Name: assetName, Content: []byte("example"), ContentType: assetType}
			if s.product == spec.GitLab {
				asset = forgeapi.NewAsset{Name: assetName, URL: assetURL, LinkType: forgeapi.AssetLinkPackage}
			}
			return c.AddReleaseAsset(ctx, s.repo, s.tag, asset)
		},
		expect: func(_ spec.Product, got any) []check { return assetChecks(got.(forgeapi.Asset)) },
	},
	{
		method:   "Client.DeleteReleaseAsset",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.DeleteReleaseAsset(ctx, s.repo, s.tag, assetName)
		},
	},
	{
		method:   "Client.CreateTag",
		zero:     forgeapi.Tag{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CreateTag(ctx, s.repo, forgeapi.NewTag{Name: s.tag, Target: s.ref, Message: tagMessage})
		},
		expect: func(_ spec.Product, got any) []check { return tagChecks("", got.(forgeapi.Tag)) },
	},
	{
		method:   "Client.DeleteTag",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.DeleteTag(ctx, s.repo, s.tag)
		},
	},
}

// tagChecks is the normalized tag every tag fixture carries, its fields
// each one product alone sends included.
func tagChecks(prefix string, t forgeapi.Tag) []check {
	return []check{
		eq(prefix+"Name", t.Name, releaseTag),
		eq(prefix+"Commit", t.Commit, headSHA),
		eq(prefix+"Message", t.Message, tagMessage),
		eq(prefix+"CreatedAt", t.CreatedAt, createdAt),
		eq(prefix+"Protected", t.Protected, true),
	}
}

// The canonical release and tag every release and tag fixture carries.
const (
	releaseTag   = "v1.0.0"
	releaseName  = "Example release"
	releaseBody  = "Example release notes."
	releaseWeb   = "https://forge.example/example/example/releases/tag/v1.0.0"
	assetName    = "example.tar.gz"
	assetURL     = "https://forge.example/example/example/releases/download/v1.0.0/example.tar.gz"
	assetType    = "application/gzip"
	assetDigest  = "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
	assetSize    = 1024
	assetCount   = 5
	tagMessage   = "Example tag."
	zipDownloads = 3
	tarDownloads = 2
)

// releaseChecks is the normalized release every release fixture carries,
// its fields each one product alone sends included.
func releaseChecks(prefix string, g forgeapi.Release) []check {
	a := first(g.Assets)
	return []check{
		eq(prefix+"TagName", g.TagName, releaseTag),
		eq(prefix+"Name", g.Name, releaseName),
		eq(prefix+"Body", g.Body, releaseBody),
		eq(prefix+"WebURL", g.WebURL, releaseWeb),
		eq(prefix+"Target", g.Target, headSHA),
		eq(prefix+"Author", g.Author, author),
		eq(prefix+"AuthorKind", g.AuthorKind, forgeapi.AccountKindUser),
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"PublishedAt", g.PublishedAt, createdAt),
		eq(prefix+"UpdatedAt", g.UpdatedAt, updatedAt),
		eq(prefix+"Draft", g.Draft, false),
		eq(prefix+"Prerelease", g.Prerelease, false),
		eq(prefix+"Kind", g.Kind, forgeapi.ReleaseKindCurrent),
		eq(prefix+"Immutable", g.Immutable, true),
		eq(prefix+"HideArchiveLinks", g.HideArchiveLinks, true),
		absent(prefix+"ZipDownloads", g.ZipDownloads, zipDownloads, forgeapi.CountUnknown),
		absent(prefix+"TarDownloads", g.TarDownloads, tarDownloads, forgeapi.CountUnknown),
		eq(prefix+"Assets[].Name", a.Name, assetName),
		eq(prefix+"Assets[].DownloadURL", a.DownloadURL, assetURL),
		eq(prefix+"Assets[].ContentType", a.ContentType, assetType),
		eq(prefix+"Assets[].Digest", a.Digest, assetDigest),
		eq(prefix+"Assets[].Size", a.Size, int64(assetSize)),
		absent(prefix+"Assets[].Downloads", a.Downloads, assetCount, forgeapi.CountUnknown),
		eq(prefix+"Assets[].CreatedAt", a.CreatedAt, createdAt),
		eq(prefix+"Assets[].UpdatedAt", a.UpdatedAt, updatedAt),
		eq(prefix+"Assets[].LinkType", a.LinkType, forgeapi.AssetLinkPackage),
		eq(prefix+"Assets[].External", a.External, true),
	}
}

// assetChecks is the asset an asset fixture answers as just added: the
// release fixtures' asset, downloaded no time yet.
func assetChecks(g forgeapi.Asset) []check {
	return []check{
		eq("Name", g.Name, assetName),
		eq("DownloadURL", g.DownloadURL, assetURL),
		eq("ContentType", g.ContentType, assetType),
		eq("Digest", g.Digest, assetDigest),
		eq("Size", g.Size, int64(assetSize)),
		absent("Downloads", g.Downloads, 0, forgeapi.CountUnknown),
		eq("CreatedAt", g.CreatedAt, createdAt),
		eq("UpdatedAt", g.UpdatedAt, updatedAt),
		eq("LinkType", g.LinkType, forgeapi.AssetLinkPackage),
		eq("External", g.External, false),
	}
}

// The canonical run the run fixtures carry: the first run of workflow file
// build.yml, pushed to main, which passed.
const (
	runID     = 31
	runNumber = 4
	runName   = "build"
	runTitle  = "Example run"
	runWebURL = "https://forge.example/example/example/actions/runs/31"
	runFile   = "build.yml"
)

// runWorkflowPath is the definition each product names: GitHub its path in
// the repository, Gitea and Forgejo the file's name alone.
func runWorkflowPath(p spec.Product) string {
	if p == spec.GitHub {
		return ".github/workflows/" + runFile
	}
	return runFile
}

// runChecks is the normalized run every run fixture carries, its times and
// figures each product alone sends included.
func runChecks(prefix string, p spec.Product, g forgeapi.Run) []check {
	return []check{
		eq(prefix+"Ref.ID", g.Ref.ID, int64(runID)),
		eq(prefix+"Ref.Number", g.Ref.Number, int64(runNumber)),
		eq(prefix+"Repo", g.Repo, repoRef(p)),
		eq(prefix+"Name", g.Name, runName),
		eq(prefix+"Title", g.Title, runTitle),
		eq(prefix+"WorkflowPath", g.WorkflowPath, runWorkflowPath(p)),
		eq(prefix+"Branch", g.Branch, "main"),
		eq(prefix+"HeadSHA", g.HeadSHA, headSHA),
		eq(prefix+"WebURL", g.WebURL, runWebURL),
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"StartedAt", g.StartedAt, startedAt),
		eq(prefix+"UpdatedAt", g.UpdatedAt, updatedAt),
		eq(prefix+"FinishedAt", g.FinishedAt, finishedAt),
		eq(prefix+"CommittedAt", g.CommittedAt, createdAt),
		eq(prefix+"Duration", g.Duration, time.Minute),
		eq(prefix+"QueuedDuration", g.QueuedDuration, time.Minute),
		eq(prefix+"State", g.State, forgeapi.RunCompleted),
		eq(prefix+"Conclusion", g.Conclusion, forgeapi.CheckPassing),
		eq(prefix+"WaitingOn", g.WaitingOn, forgeapi.WaitUnknown),
		eq(prefix+"Trigger", g.Trigger, forgeapi.TriggerPush),
	}
}

// The canonical commit status the status fixtures carry.
const (
	statusContext = "example/build"
	statusDesc    = "Example build."
	statusTarget  = "https://ci.example/build/1"
)

// The canonical check times: started a minute and finished two after
// createdAt.
var (
	startedAt  = createdAt.Add(time.Minute)
	finishedAt = createdAt.Add(2 * time.Minute)
)

// checkChecks is the normalized check every status fixture carries, its
// times each one product alone sends included.
func checkChecks(prefix string, g forgeapi.CheckContext) []check {
	return []check{
		eq(prefix+"Name", g.Name, statusContext),
		eq(prefix+"Description", g.Description, statusDesc),
		eq(prefix+"TargetURL", g.TargetURL, statusTarget),
		eq(prefix+"State", g.State, forgeapi.CheckPassing),
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"UpdatedAt", g.UpdatedAt, updatedAt),
		eq(prefix+"StartedAt", g.StartedAt, startedAt),
		eq(prefix+"FinishedAt", g.FinishedAt, finishedAt),
	}
}

// labelChecks is the normalized label every label fixture carries, its
// fields each one product alone sends included.
func labelChecks(prefix string, g forgeapi.Label) []check {
	return []check{
		eq(prefix+"Name", g.Name, labelName),
		eq(prefix+"Color", g.Color, labelColor),
		eq(prefix+"Description", g.Description, labelDesc),
		eq(prefix+"TextColor", g.TextColor, labelTextColor),
		eq(prefix+"IsDefault", g.IsDefault, true),
		eq(prefix+"Exclusive", g.Exclusive, true),
		eq(prefix+"Archived", g.Archived, false),
		absent(prefix+"OpenIssues", g.OpenIssues, 1, forgeapi.CountUnknown),
		absent(prefix+"ClosedIssues", g.ClosedIssues, 0, forgeapi.CountUnknown),
		absent(prefix+"OpenPullRequests", g.OpenPullRequests, 1, forgeapi.CountUnknown),
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"UpdatedAt", g.UpdatedAt, updatedAt),
	}
}

// replaced is checks with each of over in place of the check of its path.
func replaced(checks []check, over ...check) []check {
	out := slices.Clone(checks)
	for _, o := range over {
		for i := range out {
			if out[i].path == o.path {
				out[i] = o
			}
		}
	}
	return out
}

// issueChecks is the normalized open issue every issue fixture carries, its
// fields each one product alone sends included.
func issueChecks(prefix string, p spec.Product, g forgeapi.Issue) []check {
	label := first(g.Labels)
	return []check{
		eq(prefix+"Ref", g.Ref, forgeapi.IssueRef{Number: issueNumber}),
		eq(prefix+"Repo", g.Repo, repoRef(p)),
		eq(prefix+"RepoForgeID", g.RepoForgeID, int64(repoForgeID)),
		eq(prefix+"ForgeID", g.ForgeID, int64(issueForgeID)),
		eq(prefix+"Title", g.Title, issueTitle),
		eq(prefix+"Body", g.Body, issueBody),
		eq(prefix+"Author", g.Author, author),
		eq(prefix+"AuthorKind", g.AuthorKind, forgeapi.AccountKindUser),
		eq(prefix+"WebURL", g.WebURL, issueWebURL),
		eq(prefix+"Labels[].Name", label.Name, labelName),
		eq(prefix+"Labels[].Color", label.Color, labelColor),
		eq(prefix+"Labels[].Description", label.Description, labelDesc),
		eq(prefix+"Assignees", g.Assignees, []string{author}),
		eq(prefix+"AssigneesCut", g.AssigneesCut, false),
		eq(prefix+"Comments", g.Comments, commentCount),
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"UpdatedAt", g.UpdatedAt, updatedAt),
		eq(prefix+"ClosedAt", g.ClosedAt, time.Time{}),
		eq(prefix+"BodyEditedAt", g.BodyEditedAt, time.Time{}),
		eq(prefix+"PublishedAt", g.PublishedAt, time.Time{}),
		eq(prefix+"DueDate", g.DueDate, dueDate),
		eq(prefix+"State", g.State, forgeapi.IssueStateOpen),
		eq(prefix+"CloseReason", g.CloseReason, forgeapi.CloseReopened),
		eq(prefix+"DuplicateOf", g.DuplicateOf, forgeapi.IssueLink{}),
		eq(prefix+"MovedTo", g.MovedTo, int64(0)),
		eq(prefix+"Type", g.Type, forgeapi.IssueTypeIssue),
		eq(prefix+"TypeName", g.TypeName, issueType),
		eq(prefix+"Locked", g.Locked, true),
		eq(prefix+"LockReason", g.LockReason, forgeapi.LockResolved),
		eq(prefix+"Partial", g.Partial, (*forgeapi.Partial)(nil)),
	}
}

// resolveRun points the subject at the newest run the live repository holds.
func resolveRun(t *testing.T, c *forgeapi.Client, s *subject) {
	t.Helper()
	page, err := c.ListRuns(t.Context(), s.repo, forgeapi.WithPageBound(1))
	if err != nil {
		t.Fatalf("Setup: listing %s's runs to name one: %v%s", s.repo.Selector, err, deferral(err, c))
	}
	if len(page.Items) == 0 {
		t.Skipf("%s holds no run, so there is none to read", s.repo.Selector)
	}
	s.run = page.Items[0].Ref
}

// resolveRelease points the subject at a published release of the live
// repository's first page.
func resolveRelease(t *testing.T, c *forgeapi.Client, s *subject) {
	t.Helper()
	r, ok := firstRelease(t, c, s, func(r *forgeapi.Release) bool { return !r.Draft })
	if !ok {
		t.Skipf("%s's first page of releases holds no published release, so there is none to read by its tag", s.repo.Selector)
	}
	s.tag = r.TagName
}

// resolvePublished skips the latest-release read on a repository whose first
// page of releases holds no published full release, which every forge then
// answers as missing.
func resolvePublished(t *testing.T, c *forgeapi.Client, s *subject) {
	t.Helper()
	if _, ok := firstRelease(t, c, s, func(r *forgeapi.Release) bool { return !r.Draft && !r.Prerelease }); !ok {
		t.Skipf("%s's first page of releases holds no published full release, so none is the latest", s.repo.Selector)
	}
}

// firstRelease is the first release of the live repository's first page that
// keep holds.
func firstRelease(t *testing.T, c *forgeapi.Client, s *subject, keep func(*forgeapi.Release) bool) (forgeapi.Release, bool) {
	t.Helper()
	page, err := c.ListReleases(t.Context(), s.repo)
	if err != nil {
		t.Fatalf("Setup: listing %s's releases to name one: %v%s", s.repo.Selector, err, deferral(err, c))
	}
	for i := range page.Items {
		if keep(&page.Items[i]) {
			return page.Items[i], true
		}
	}
	return forgeapi.Release{}, false
}
