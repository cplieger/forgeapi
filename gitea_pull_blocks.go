package forgeapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaOfficial is what a pull request's reviews tell its target branch's
// protection (models/issues/pull.go:757-817 at v1.27.3): the official
// approvals not dismissed, those of them not stale, and whether an official
// request for changes not dismissed or an official review request stands.
type giteaOfficial struct {
	approvals, fresh    int64
	rejected, requested bool
}

// giteaRowRead is what one row's admitted reads answered: its head's
// statuses and its reviews' official tally, each nil where it was not read
// whole.
type giteaRowRead struct {
	checks   *CommitChecks
	official *giteaOfficial
}

// giteaReviewRequest is the state of a review request in the reviews list
// (services/convert/pull_review.go:59-60 at v1.27.3).
const giteaReviewRequest = "REQUEST_REVIEW"

// giteaOfficialOf tallies reviews as the protection counts them.
func giteaOfficialOf(reviews []giteawire.Review) *giteaOfficial {
	var out giteaOfficial
	for i := range reviews {
		r := &reviews[i]
		if !r.Official {
			continue
		}
		switch {
		case r.State == giteaReviewRequest:
			out.requested = true
		case r.Dismissed:
		case r.State == giteaReviewApproved:
			out.approvals++
			if !r.Stale {
				out.fresh++
			}
		case r.State == giteaReviewChanges:
			out.rejected = true
		}
	}
	return &out
}

// mergeBlocks sets each open row's [ActionState.MergeBlocked] from its
// record, its folded statuses, its official reviews and its target
// branch's protection, the branch read once per distinct target branch.
func (c *giteaClient) mergeBlocks(ctx context.Context, op string, addr *giteaAddress, items []PullRequest, rows []*giteawire.Pull, reads []giteaRowRead) error {
	rules := map[string]*giteawire.Branch{}
	for i := range items {
		r := rows[i]
		switch {
		case r.Merged || r.State != stateOpenName:
			items[i].Action.MergeBlocked = MergeBlockNotOpen
			continue
		case r.Draft:
			items[i].Action.MergeBlocked = MergeBlockDraft
			continue
		case r.Mergeable == nil || !*r.Mergeable || r.Base == nil:
			continue
		}
		branch, read := rules[r.Base.Ref]
		if !read {
			var err error
			if branch, err = c.branchRule(ctx, op, addr, r.Base.Ref); err != nil {
				return err
			}
			rules[r.Base.Ref] = branch
		}
		items[i].Action.MergeBlocked = giteaMergeBlock(r, branch, &reads[i])
	}
	return nil
}

// branchRule reads the target branch's protection, nil where the forge
// refuses it to the credential or the read is held, which leaves the block
// unknown.
func (c *giteaClient) branchRule(ctx context.Context, op string, addr *giteaAddress, branch string) (*giteawire.Branch, error) {
	var out giteawire.Branch
	err := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/branches/{branch}", addr, "/branches/", branch, "", nil, &out)
	var fe *transport.Failure
	switch {
	case err == nil:
		return &out, nil
	case transport.IsThrottled(err), transport.OperationExpired(ctx, err):
		return nil, nil
	case giteaAsFailure(err, &fe) && (fe.Kind == codes.KindNotFound || fe.Kind == codes.KindForbidden || fe.Kind == codes.KindDeferred):
		return nil, nil
	}
	return nil, err
}

// giteaMergeBlock is why the protection of branch refuses r, in the order
// CheckPullBranchProtections tests (services/pull/merge.go:580-624 at
// v1.27.3), or [MergeBlockUnknown] where a rule the branch record does not
// carry could decide it: whether an official request for changes, an
// official review request or a head behind its base blocks.
func giteaMergeBlock(r *giteawire.Pull, branch *giteawire.Branch, read *giteaRowRead) MergeBlockReason {
	switch {
	case branch == nil:
		return MergeBlockUnknown
	case !branch.Protected:
		return MergeBlockNone
	}
	if branch.EnableStatusCheck {
		if block := giteaRequiredChecks(read.checks, branch.StatusCheckContexts); block != MergeBlockNone {
			return block
		}
	}
	official := read.official
	switch {
	case official == nil:
		return MergeBlockUnknown
	case official.approvals < branch.RequiredApprovals:
		return MergeBlockApprovals
	case official.fresh < branch.RequiredApprovals,
		official.rejected, official.requested,
		r.MergeBase == "" || r.Base.SHA != r.MergeBase:
		return MergeBlockUnknown
	}
	return MergeBlockNone
}

// giteaRequiredChecks is the block the required contexts read on the
// head's folded statuses, as MergeRequiredContextsCommitStatus reads them
// (services/pull/commit_status.go:26-70 at v1.27.3): none required counts
// every status, a required context no status matches is pending, and a
// context naming a glob pattern, or a fold not read whole, is unknown.
func giteaRequiredChecks(cc *CommitChecks, required []string) MergeBlockReason {
	if cc == nil || cc.Partial != nil {
		return MergeBlockUnknown
	}
	contexts := cc.Contexts
	if len(contexts) == 0 {
		return MergeBlockChecksRunning
	}
	matched, all := contexts, true
	if len(required) > 0 {
		matched = nil
		for _, name := range required {
			if strings.ContainsAny(name, `*?[]{}\`) {
				return MergeBlockUnknown
			}
			i := slices.IndexFunc(contexts, func(x CheckContext) bool { return x.Name == name })
			if i < 0 {
				all = false
				continue
			}
			matched = append(matched, contexts[i])
		}
	}
	verdict := giteaCombine(matched)
	switch {
	case verdict == MergeBlockChecksFailing, verdict == MergeBlockUnknown:
		return verdict
	case len(matched) == 0, !all:
		return MergeBlockChecksRunning
	}
	return verdict
}

// giteaCombine folds statuses as CommitStatusStates.Combine does
// (modules/commitstatus/commit_status.go:67-82 at v1.27.3): any error,
// failure or warning fails, every one passed or skipped passes, else
// pending.
func giteaCombine(contexts []CheckContext) MergeBlockReason {
	passed := 0
	for i := range contexts {
		switch contexts[i].State {
		case CheckFailing, CheckNeutral:
			return MergeBlockChecksFailing
		case CheckPassing, CheckSkipped:
			passed++
		case CheckPending:
		default:
			return MergeBlockUnknown
		}
	}
	if passed > 0 && passed == len(contexts) {
		return MergeBlockNone
	}
	return MergeBlockChecksRunning
}

// reviewRequested sets each row's [PullRequest.ReviewRequested] from its
// requested reviewers, reading the credential's own id once where a row
// names any and the connection holds none.
func (c *giteaClient) reviewRequested(ctx context.Context, op string, items []PullRequest, rows []*giteawire.Pull) error {
	if c.core.Anonymous() || !slices.ContainsFunc(rows, func(r *giteawire.Pull) bool { return len(r.RequestedReviewers) > 0 }) {
		return nil
	}
	account, err := c.accountID(ctx, op)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].ReviewRequested = slices.ContainsFunc(rows[i].RequestedReviewers, func(u giteawire.User) bool { return u.ID == account })
	}
	return nil
}

// accountID is the credential's own user id, read with GET /user once per
// connection.
func (c *giteaClient) accountID(ctx context.Context, op string) (int64, error) {
	c.mu.Lock()
	held := c.account
	c.mu.Unlock()
	if held > 0 {
		return held, nil
	}
	var user giteawire.User
	resp, err := c.get(ctx, op, "GET /user", "/user", nil, 0, &user)
	if err != nil {
		return 0, err
	}
	if user.ID <= 0 {
		return 0, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	c.holdAccount(user.ID)
	return user.ID, nil
}

// holdAccount records id as the credential's own user id.
func (c *giteaClient) holdAccount(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.account = id
}
