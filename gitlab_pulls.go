package forgeapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/relay"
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

// gitlabMergeStatuses maps a merge request's detailed merge status, totally
// over the GraphQL DetailedMergeStatus names, lowered, and the REST values
// where the two differ (app/graphql/types/merge_requests/
// detailed_merge_status_enum.rb:9-74 and its ee/ prepend at v19.6.3-ee, whose
// value: is the REST spelling, doc/api/merge_requests.md:1331-1356). A status
// still being computed reads unknown.
var gitlabMergeStatuses = map[string]MergeBlockReason{
	"mergeable": MergeBlockNone, "unchecked": MergeBlockUnknown, "checking": MergeBlockUnknown,
	memberPreparing: MergeBlockUnknown, "approvals_syncing": MergeBlockUnknown,
	"draft_status": MergeBlockDraft, "conflict": MergeBlockConflicts, "need_rebase": MergeBlockBehind,
	"ci_must_pass": MergeBlockChecksFailing, "ci_still_running": MergeBlockChecksRunning,
	"commits_status": MergeBlockSourceBranch, "discussions_not_resolved": MergeBlockDiscussions, "not_open": MergeBlockNotOpen,
	"not_approved": MergeBlockApprovals, "requested_changes": MergeBlockChangesRequested,
	"locked_paths": MergeBlockLockedPaths, "locked_lfs_files": MergeBlockLockedFiles, "merge_time": MergeBlockMergeTime,
	"security_policy_pipeline_check": MergeBlockPolicyPipelines,
	"blocked_status":                 MergeBlockDependencies, "merge_request_blocked": MergeBlockDependencies,
	"external_status_checks": MergeBlockExternalChecks, "status_checks_must_pass": MergeBlockExternalChecks,
	"jira_association": MergeBlockJiraIssue, "jira_association_missing": MergeBlockJiraIssue,
	"security_policies_violations": MergeBlockPolicyViolations, "security_policy_violations": MergeBlockPolicyViolations,
	"title_not_matching": MergeBlockTitle, "title_regex": MergeBlockTitle,
}

// gitlabAwaiting is the review states of a reviewer whose review is still
// asked for: not yet reviewed, or a review started and not submitted
// (app/graphql/types/merge_request_review_state_enum.rb:8-19 at v19.6.3-ee).
var gitlabAwaiting = map[string]bool{"UNREVIEWED": true, "REVIEW_STARTED": true}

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
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set)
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
		return Page[PullRequest]{}, c.absent(ctx, op, &result, CodeRepoOrPRNotVisible, "the document resolved no project of this path the credential can read")
	}
	forgeID, err := c.pullsProject(ctx, op, &result, p.ID, p.FullPath, repo, p.Pulls == nil)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	home := gitlabRepoRef(p.FullPath)
	items, err := c.listedPulls(ctx, op, &result, p.Pulls.Nodes, home, forgeID, payload.CurrentUser, &set)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	page := Page[PullRequest]{RepoForgeID: forgeID, Items: items}
	next, refused := c.documentNext(ctx, op, pc, result.Answer, p.Pulls.PageInfo, after)
	if refused != nil {
		return Page[PullRequest]{}, refused
	}
	page.Next = next
	if result.Partial {
		page.Partial = c.partial(PartialGraphQLPartial, len(page.Items))
	}
	if len(page.Items) > 0 {
		c.directOn(ctx, op, forgeID, page.Items)
	}
	return worded(page, set.LastWords, c.pullWords(ctx, op))
}

// documentNext is the continuation a list document's page mints from
// info, its connection's position after the cursor after ([readPageInfo]).
func (c *gitlabClient) documentNext(ctx context.Context, op string, call transport.PageCall, answer *transport.Response, info relay.PageInfo, after string) (Cursor, error) {
	position, err := readPageInfo(ctx, c.core, op, answer, info, after)
	if err != nil || position == "" {
		return "", err
	}
	next, err := call.MintUpstream(ctx, transport.Document(http.MethodPost), answer, transport.UpstreamPosition{Prefix: gitlabDocumentPrefix, Token: position})
	return Cursor(next), err
}

// directOn sets whether the base merges and cancels each of items, rows of
// project forgeID, directly, from one project read: a train refuses the
// merge, and a project that can run one, trains on or off, or any gitlab.com
// project, refuses the cancel. A read that fails leaves each row unknown.
func (c *gitlabClient) directOn(ctx context.Context, op string, forgeID int64, items []PullRequest) {
	var p gitlabwire.RestProject
	if _, err := c.readJSON(ctx, op, gitlabProjectRow, []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(forgeID, 10))}, &p); err != nil {
		return
	}
	merge, mergeCode := SupportYes, ""
	if p.MergeTrains != nil && *p.MergeTrains {
		merge, mergeCode = SupportNo, CodeQueueRequired
	}
	cancel, cancelCode := SupportUnknown, ""
	if p.MergeTrains != nil || c.dotcom {
		cancel, cancelCode = SupportNo, CodeRequestInvalid
	}
	for i := range items {
		a := &items[i].Action
		a.DirectMerge, a.DirectMergeRefusal, a.DirectCancel, a.DirectCancelRefusal = merge, mergeCode, cancel, cancelCode
	}
}

// gitlabPullsVars is the list document's variables: the state where one is
// filtered, null for every state, and null for the first page.
func gitlabPullsVars(repo RepoRef, set *transport.ListSettings, after string) map[string]any {
	vars := map[string]any{
		gitlabwire.VarFullPath: repo.Selector, keyState: nil, "first": min(set.PageBound, gitlabPullPageMax), "after": nil,
		varMergeState: !set.SkipMergeState, varReviews: !set.SkipReviews, "updatedAfter": nil,
	}
	if set.UpdatedSinceSet {
		vars["updatedAfter"] = set.UpdatedSince.Format(time.RFC3339)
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
	model, id, ok := gitlabwire.GlobalID(gid)
	switch {
	case !ok || model != "Project":
		return 0, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the document answered a project id that is not a gid://gitlab/Project/ id")
	case !transport.EqualASCIIFold(path, repo.Selector):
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
	set, err := prReadOptions(opts)
	if err != nil {
		return PullRequest{}, err
	}
	var payload gitlabwire.ProjectPullPayload
	result, err := c.execute(ctx, op, gitlabwire.PRRead, map[string]any{
		gitlabwire.VarFullPath: repo.Selector, varIID: strconv.Itoa(pr.Number), varReviews: !set.skipReviews,
	}, &payload)
	if err != nil {
		return PullRequest{}, err
	}
	p := payload.Project
	if p == nil {
		return PullRequest{}, c.absent(ctx, op, &result, CodeRepoOrPRNotVisible, "the document resolved no project of this path the credential can read")
	}
	forgeID, err := c.pullsProject(ctx, op, &result, p.ID, p.FullPath, repo, false)
	if err != nil {
		return PullRequest{}, err
	}
	if p.Pull == nil {
		return PullRequest{}, c.absent(ctx, op, &result, CodePRNotFound, "the project resolved and holds no merge request of that iid")
	}
	item, err := c.normalizePull(ctx, op, &result, p.Pull, gitlabRepoRef(p.FullPath), forgeID, payload.CurrentUser)
	if err != nil {
		return PullRequest{}, err
	}
	if err := c.pullTimes(ctx, op, &item); err != nil {
		return PullRequest{}, err
	}
	if result.Partial {
		item.Partial = c.partial(PartialGraphQLPartial, 0)
	}
	if set.skipReviews {
		item.Action.noReviews()
	}
	one := []PullRequest{item}
	c.directOn(ctx, op, forgeID, one)
	return wordedOne(one[0], set.lastWords, c.pullWords(ctx, op))
}

// listedPulls is nodes as merge requests of home. One GitLab could not read is
// left out, which the page's marker says.
func (c *gitlabClient) listedPulls(ctx context.Context, op string, result *gitlabDocResult, nodes []gitlabwire.DocPull, home RepoRef, forgeID int64, viewer *gitlabwire.DocID, set *transport.ListSettings) ([]PullRequest, error) {
	items := make([]PullRequest, 0, len(nodes))
	for i := range nodes {
		if nodes[i].IID == "" && result.Partial {
			continue
		}
		item, err := c.normalizePull(ctx, op, result, &nodes[i], home, forgeID, viewer)
		if err != nil {
			return nil, err
		}
		unread(&item, set)
		items = append(items, item)
	}
	return items, nil
}

// absent is the refusal of a document that answered null where its project or
// its merge request stands: not found, as code and why name it, or an upstream
// failure where an error beside the null says GitLab could not read it.
func (c *gitlabClient) absent(ctx context.Context, op string, result *gitlabDocResult, code, why string) error {
	kind := codes.KindNotFound
	if result.Partial {
		code, kind, why = "", codes.KindUpstream, "the document answered an error in place of what it was asked for"
	}
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, code, kind, why)
}

// normalizePull is the document merge request normalizer, or the refusal of
// a row naming another project than forgeID or an iid that is not a number.
// The head pipeline's status is one value with no checks under it, so the
// fold carries the verdict and no count.
func (c *gitlabClient) normalizePull(ctx context.Context, op string, result *gitlabDocResult, n *gitlabwire.DocPull, repo RepoRef, forgeID int64, viewer *gitlabwire.DocID) (PullRequest, error) {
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
		MergedAt: timeOf(n.MergedAt), ClosedAt: timeOf(n.ClosedAt), PreparedAt: timeOf(n.PreparedAt), MergeAfter: timeOf(n.MergeAfter),
		ReviewRequested: gitlabReviewRequested(n.Reviewers, viewer),
		State:           memberOf(c.core, "merge request state (document)", transport.FoldASCII(n.State), gitlabPRStates),
		Action: ActionState{
			Mergeable:        gitlabSupport(n.Mergeable),
			AutoMergeArmed:   gitlabSupportOf(n.AutoMergeEnabled),
			MergeBlocked:     memberOf(c.core, "detailed merge status (document)", transport.FoldASCII(n.DetailedMergeStatus), gitlabMergeStatuses),
			Approvals:        CountUnknown,
			ChangesRequested: gitlabChangesRequested(n.Reviewers),
		},
	}
	if out.Action.ChangesRequested == 0 {
		out.Action.ChangesAtHead = SupportNo
	}
	if a := n.Assignees; a != nil {
		out.Assignees, out.AssigneesCut = loginsOf(a.Nodes, func(u *gitlabwire.DocAuthor) string { return u.Username }), !a.PageInfo.Ends()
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
// where its labels or its reviewers do not end at the page read
// ([relay.PageInfo.Ends]).
func (c *gitlabClient) pullLabels(out *PullRequest, n *gitlabwire.DocPull) {
	if n.Labels != nil {
		out.Labels = make([]Label, 0, len(n.Labels.Nodes))
		for _, l := range n.Labels.Nodes {
			out.Labels = append(out.Labels, uncounted(&Label{Name: l.Title, Color: labelColor(l.Color), Description: l.Description}))
		}
		if !n.Labels.PageInfo.Ends() {
			out.Partial = c.partial(PartialPaginationCap, len(n.Labels.Nodes))
			out.Partial.OmittedAtLeast = gitlabOmitted(n.Labels.Count, len(n.Labels.Nodes), n.Labels.PageInfo)
		}
	}
	if out.Partial == nil && n.Reviewers != nil && !n.Reviewers.PageInfo.Ends() {
		out.Partial = c.partial(PartialPaginationCap, len(n.Reviewers.Nodes))
		out.Partial.OmittedAtLeast = gitlabOmitted(0, len(n.Reviewers.Nodes), n.Reviewers.PageInfo)
	}
}

// gitlabOmitted is the lower bound on the rows a connection read for its
// first page alone left out: its count past the rows read, else one where
// it says more follow, else zero, since an end it did not state proves no
// row left out.
func gitlabOmitted(count, read int, info relay.PageInfo) int {
	switch {
	case count > read:
		return count - read
	case info.Continues():
		return 1
	}
	return 0
}

// gitlabReviewRequested reports whether viewer is among in's reviewers whose
// review is still asked for.
func gitlabReviewRequested(in *gitlabwire.DocReviewers, viewer *gitlabwire.DocID) bool {
	if in == nil || viewer == nil || viewer.ID == "" {
		return false
	}
	for _, r := range in.Nodes {
		if r.ID == viewer.ID && r.Interaction != nil && gitlabAwaiting[r.Interaction.ReviewState] {
			return true
		}
	}
	return false
}

// pullTimes puts on item the times only the merge requests API's single
// answer carries, read by the project id the document answered, or refuses
// an answer of another merge request.
func (c *gitlabClient) pullTimes(ctx context.Context, op string, item *PullRequest) error {
	var record gitlabwire.RestPull
	route := []transport.Part{
		transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(item.RepoForgeID, 10)),
		transport.Literal("/merge_requests/"), transport.Segment(strconv.Itoa(item.Ref.Number)),
	}
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}/merge_requests/{iid}", route, &record)
	if err != nil {
		return err
	}
	if record.ProjectID != item.RepoForgeID || record.IID != item.Ref.Number {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the merge request read by id answered another merge request than the document")
	}
	item.LatestBuildStartedAt, item.LatestBuildFinishedAt = timeOf(record.LatestBuildStartedAt), timeOf(record.LatestBuildFinishedAt)
	item.FirstDeployedToProductionAt = timeOf(record.FirstDeployedToProductionAt)
	return nil
}

// gitlabChangesRequested is how many reviewers' review state requests
// changes, [CountUnknown] where the row carries no reviewers or they do not
// end at the page read.
func gitlabChangesRequested(in *gitlabwire.DocReviewers) int {
	if in == nil || in.Nodes == nil || !in.PageInfo.Ends() {
		return CountUnknown
	}
	n := 0
	for _, r := range in.Nodes {
		if r.Interaction == nil || r.Interaction.ReviewState == "" {
			return CountUnknown
		}
		if r.Interaction.ReviewState == "REQUESTED_CHANGES" {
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

func gitlabDecodeAfter(call transport.PageCall, c Cursor) (string, error) {
	if c == "" {
		return "", nil
	}
	if err := ValidateCursor(c); err != nil {
		return "", err
	}
	if !strings.HasPrefix(string(c), gitlabDocumentPrefix) {
		return "", transport.Local(CodeCursorInvalid,
			"continuation is not in the encoding of this family's list documents")
	}
	position, err := call.ResumePosition(transport.Cursor(c), gitlabDocumentPrefix, 1)
	if err != nil {
		return "", err
	}
	raw, err := base64.RawURLEncoding.DecodeString(position[0])
	if err != nil || len(raw) == 0 {
		return "", transport.Local(CodeCursorInvalid, "continuation's forge cursor field is empty or not base64url")
	}
	return string(raw), nil
}
