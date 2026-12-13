package forgeapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabPRListStates is the document's state argument for each filter,
// absent for every state (app/graphql/types/merge_request_state_enum.rb and
// issuable_state_enum.rb at v19.6.3-ee).
var gitlabPRListStates = map[transport.ListState]string{
	transport.ListStateOpen: gitlabStateOpened, transport.ListStateClosed: stateClosedName, transport.ListStateMerged: memberMerged,
}

// gitlabStateOpened is GitLab's spelling of an open item.
const gitlabStateOpened = "opened"

// gitlabPRStates maps a merge request's state, totally over
// MergeRequestStateEnum's record states; locked is a merge in progress, so
// still open.
var gitlabPRStates = map[string]PRState{
	gitlabStateOpened: PRStateOpen, "locked": PRStateOpen, stateClosedName: PRStateClosed, memberMerged: PRStateMerged,
}

// gitlabMergeStatuses maps a merge request's detailedMergeStatus
// (app/graphql/types/merge_requests/detailed_merge_status_enum.rb at
// v19.6.3-ee, and its ee/ prepend).
var gitlabMergeStatuses = map[string]MergeBlockReason{
	"mergeable": MergeBlockNone, "unchecked": MergeBlockUnknown, "checking": MergeBlockUnknown,
	memberPreparing: MergeBlockUnknown, "approvals_syncing": MergeBlockUnknown,
	"draft_status": MergeBlockDraft, "conflict": MergeBlockConflicts, "need_rebase": MergeBlockBehind,
	"ci_must_pass": MergeBlockChecksFailing, "external_status_checks": MergeBlockChecksFailing,
	"ci_still_running": MergeBlockChecksRunning, "security_policy_pipeline_check": MergeBlockChecksRunning,
	"commits_status": MergeBlockBlocked, "discussions_not_resolved": MergeBlockBlocked, "not_open": MergeBlockBlocked,
	"not_approved": MergeBlockBlocked, "blocked_status": MergeBlockBlocked, "jira_association": MergeBlockBlocked,
	"locked_paths": MergeBlockBlocked, "locked_lfs_files": MergeBlockBlocked, "merge_time": MergeBlockBlocked,
	"security_policies_violations": MergeBlockBlocked, "title_not_matching": MergeBlockBlocked,
	"requested_changes": MergeBlockBlocked,
}

func (c *gitlabClient) listPRs(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[PullRequest], error) {
	const op = "ListPRs"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[PullRequest]{}, err
	}
	set, err := gitlabListing(opts)
	if err == nil {
		err = prListing(&set, op)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	pc := c.core.PageCall(op, repo.Encode(), &set)
	after, err := gitlabDecodeAfter(pc, Cursor(set.After))
	if err != nil {
		return Page[PullRequest]{}, err
	}
	if bounded, ok := c.unpagedList[PullRequest](Cursor(set.After)); ok {
		return bounded, nil
	}
	var payload gitlabwire.ProjectPullsPayload
	result, err := c.execute(ctx, op, gitlabwire.PRList, gitlabPullsVars(repo, &set, after), &payload)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	p := payload.Project
	if p == nil {
		return Page[PullRequest]{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeRepoOrPRNotVisible,
			codes.KindNotFound, "the document resolved no project of this path the credential can read")
	}
	forgeID, err := c.pullsProject(ctx, op, &result, p.ID, p.FullPath, repo, p.Pulls == nil)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	home := gitlabRepoRef(p.FullPath)
	page := Page[PullRequest]{RepoForgeID: forgeID, Items: make([]PullRequest, 0, len(p.Pulls.Nodes))}
	for i := range p.Pulls.Nodes {
		item, err := c.normalizePull(ctx, op, &result, &p.Pulls.Nodes[i], home, forgeID)
		if err != nil {
			return Page[PullRequest]{}, err
		}
		unread(&item, &set)
		page.Items = append(page.Items, item)
	}
	if p.Pulls.PageInfo.HasNextPage && p.Pulls.PageInfo.EndCursor != "" {
		page.Next = Cursor(pc.MintPosition(gitlabDocumentPrefix, base64.RawURLEncoding.EncodeToString([]byte(p.Pulls.PageInfo.EndCursor))))
	}
	if result.Partial {
		page.Partial = c.partial(PartialGraphQLPartial, len(page.Items))
	}
	return page, nil
}

// gitlabPullsVars is the list document's variables: the state where one is
// filtered, null for every state, and null for the first page.
func gitlabPullsVars(repo RepoRef, set *transport.ListSettings, after string) map[string]any {
	vars := map[string]any{
		gitlabwire.VarFullPath: repo.Selector, keyState: nil, "first": min(set.PageBound, gitlabPullPageMax), "after": nil,
		varMergeState: !set.SkipMergeState, varReviews: !set.SkipReviews,
	}
	if s, ok := gitlabPRListStates[set.State]; ok {
		vars[keyState] = s
	}
	if after != "" {
		vars["after"] = after
	}
	return vars
}

// gitlabPullPageMax is the most rows one document page asks for, GitLab's
// default_max_page_size (app/graphql/gitlab_schema.rb:33 at v19.6.3-ee).
const gitlabPullPageMax = 100

// pullsProject is the forge id of the project a document answered, from its
// global id, or the refusal of an id of another form, a path other than the
// one asked for, or, where empty is set, no rows connection.
func (c *gitlabClient) pullsProject(ctx context.Context, op string, result *gitlabDocResult, gid, path string, repo RepoRef, empty bool) (int64, error) {
	ex := transport.Document(http.MethodPost)
	id, ok := gitlabGidNumber(gid)
	switch {
	case !ok || !strings.HasPrefix(gid, "gid://gitlab/Project/"):
		return 0, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the document answered a project id that is not a gid://gitlab/Project/ id")
	case !strings.EqualFold(path, repo.Selector):
		return 0, c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"the document answered another project than the path it was sent")
	case empty:
		return 0, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the document answered a project without its merge requests")
	}
	return id, nil
}

func (c *gitlabClient) readPR(ctx context.Context, repo RepoRef, pr PRRef, opts ...ReadOption) (PullRequest, error) {
	const op = "ReadPR"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkPRRef(pr); err != nil {
		return PullRequest{}, err
	}
	set := resolveRead(opts)
	var payload gitlabwire.ProjectPullPayload
	result, err := c.execute(ctx, op, gitlabwire.PRRead, map[string]any{
		gitlabwire.VarFullPath: repo.Selector, "iid": strconv.Itoa(pr.Number), varReviews: !set.skipReviews,
	}, &payload)
	if err != nil {
		return PullRequest{}, err
	}
	p, ex := payload.Project, transport.Document(http.MethodPost)
	if p == nil {
		return PullRequest{}, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the document resolved no project of this path the credential can read")
	}
	forgeID, err := c.pullsProject(ctx, op, &result, p.ID, p.FullPath, repo, false)
	if err != nil {
		return PullRequest{}, err
	}
	if p.Pull == nil {
		return PullRequest{}, c.core.Fail(ctx, op, ex, result.Answer, CodePRNotFound, codes.KindNotFound,
			"the project resolved and holds no merge request of that iid")
	}
	item, err := c.normalizePull(ctx, op, &result, p.Pull, gitlabRepoRef(p.FullPath), forgeID)
	if err != nil {
		return PullRequest{}, err
	}
	if result.Partial {
		item.Partial = c.partial(PartialGraphQLPartial, 0)
	}
	if set.skipReviews {
		item.Action.Approvals, item.Action.ChangesRequested = CountUnknown, CountUnknown
	}
	return item, nil
}

// normalizePull is the document merge request normalizer, or the refusal of
// a row naming another project than forgeID or an iid that is not a number.
// The head pipeline's status is one value with no checks under it, so the
// fold carries the verdict and no count.
func (c *gitlabClient) normalizePull(ctx context.Context, op string, result *gitlabDocResult, n *gitlabwire.DocPull, repo RepoRef, forgeID int64) (PullRequest, error) {
	number, err := strconv.Atoi(n.IID)
	ex := transport.Document(http.MethodPost)
	switch {
	case err != nil || number <= 0:
		return PullRequest{}, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the document answered a merge request iid that is not a positive number")
	case n.ProjectID != forgeID:
		return PullRequest{}, c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"the document answered a merge request of another project than the one it read")
	}
	out := PullRequest{
		Ref: PRRef{Number: number}, Repo: repo, RepoForgeID: n.ProjectID, Title: n.Title, Body: n.Description,
		SourceBranch: n.SourceBranch, TargetBranch: n.TargetBranch, WebURL: n.WebURL, HeadSHA: n.DiffHeadSHA,
		Comments: countOf(n.UserNotesCount), CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, Draft: n.Draft,
		State: memberOf(c.core, "merge request state (document)", strings.ToLower(n.State), gitlabPRStates),
		Action: ActionState{
			Mergeable:        gitlabSupport(n.Mergeable),
			AutoMergeArmed:   gitlabSupportOf(n.AutoMergeEnabled),
			MergeBlocked:     memberOf(c.core, "detailed merge status (document)", strings.ToLower(n.DetailedMergeStatus), gitlabMergeStatuses),
			Approvals:        CountUnknown,
			ChangesRequested: gitlabChangesRequested(n.Reviewers),
		},
	}
	if n.Author != nil {
		out.Author, out.AuthorKind = n.Author.Username, AccountKindUser
		if n.Author.Bot {
			out.AuthorKind = AccountKindBot
		}
	}
	if n.SourceProject != nil && n.SourceProject.FullPath != "" {
		out.SourceRepo = gitlabRepoRef(n.SourceProject.FullPath)
	}
	if n.ApprovedBy != nil {
		out.Action.Approvals = n.ApprovedBy.Count
	}
	if n.HeadPipeline != nil {
		out.Action.Checks = stateOn(c.core, gitlabCheckStates, "pipeline status (document)", n.HeadPipeline.Status)
	}
	c.pullLabels(&out, n)
	return out, nil
}

// pullLabels puts n's labels on out, marking out [PartialPaginationCap]
// where its labels or its reviewers continue past the page read.
func (c *gitlabClient) pullLabels(out *PullRequest, n *gitlabwire.DocPull) {
	if n.Labels != nil {
		out.Labels = make([]Label, 0, len(n.Labels.Nodes))
		for _, l := range n.Labels.Nodes {
			out.Labels = append(out.Labels, uncounted(&Label{Name: l.Title, Color: labelColor(l.Color), Description: l.Description}))
		}
		if n.Labels.PageInfo.HasNextPage {
			out.Partial = c.partial(PartialPaginationCap, len(n.Labels.Nodes))
			out.Partial.OmittedAtLeast = max(n.Labels.Count-len(n.Labels.Nodes), 1)
		}
	}
	if out.Partial == nil && n.Reviewers != nil && n.Reviewers.PageInfo.HasNextPage {
		out.Partial = c.partial(PartialPaginationCap, len(n.Reviewers.Nodes))
	}
}

// gitlabChangesRequested is how many reviewers' review state requests
// changes, [CountUnknown] where the row carries no reviewers or a further
// page of them.
func gitlabChangesRequested(in *gitlabwire.DocReviewers) int {
	if in == nil || in.PageInfo.HasNextPage {
		return CountUnknown
	}
	n := 0
	for _, r := range in.Nodes {
		if r.Interaction != nil && r.Interaction.ReviewState == "REQUESTED_CHANGES" {
			n++
		}
	}
	return n
}

// gitlabSupport is a boolean a field may answer null, unknown where it does.
func gitlabSupport(b *bool) Support {
	if b == nil {
		return SupportUnknown
	}
	return gitlabSupportOf(*b)
}

// gitlabDecodeAfter recovers the upstream cursor from a continuation a list
// document minted, refusing a REST list's and another call's.
func gitlabDecodeAfter(call transport.PageCall, c Cursor) (string, error) {
	if c == "" {
		return "", nil
	}
	if err := ValidateCursor(c); err != nil {
		return "", err
	}
	if !strings.HasPrefix(string(c), gitlabDocumentPrefix) {
		return "", transport.Local(CodeCursorInvalid,
			"continuation was minted by one of this family's REST lists and this call reads a document, so it names no position here")
	}
	position, err := call.ResumePosition(transport.Cursor(c), gitlabDocumentPrefix, 1)
	if err != nil {
		return "", err
	}
	raw, err := base64.RawURLEncoding.DecodeString(position[0])
	if err != nil || len(raw) == 0 {
		return "", transport.Local(CodeCursorInvalid, "continuation is not one of this library's own")
	}
	return string(raw), nil
}
