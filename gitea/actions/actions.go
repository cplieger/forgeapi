// Package actions starts Gitea and Forgejo Actions runs the base does not:
// a whole run started again, and a run held for approval let go. It answers
// Gitea and Forgejo, each by its own rows; on any other product, and below
// a route's first release, every function answers
// [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported]
// before any request.
//
// Every write is sent once and never retried: a write whose answer was lost
// answers [forgeapi.CodeOutcomeUnknown], and the caller reads back to learn
// whether the forge acted.
package actions

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names a group of this package's functions for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureRerunRun is [RerunRun]: Gitea from 1.26, Forgejo from 17.
	FeatureRerunRun
	// FeatureApproveRun is [ApproveRun]: Gitea from 28; Forgejo's API has
	// no approval, so it answers [forgeapi.SupportNo] there.
	FeatureApproveRun
)

// Offered is whether c serves every function of f, and why, from what c
// holds and its product, detected when it opened; it sends nothing. It
// answers [forgeapi.SupportUnknown] until a read of the instance's version
// answered.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	switch f {
	case FeatureRerunRun:
		return seam.Of(c).Support(opRerunRun)
	case FeatureApproveRun:
		return seam.Of(c).Support(opApproveRun)
	case FeatureUnknown:
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// runCall is the call naming run runID of repo.
func runCall(repo forgeapi.RepoRef, runID int64) (*seam.Call, error) {
	segments, err := seam.GiteaRepoSegments(repo)
	if err != nil {
		return nil, err
	}
	run, err := seam.ID(runID)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Segments: append(segments, run)}, nil
}

// RerunRun starts every job of finished run runID of repo again, its passed
// jobs included; [forgeapi.Client.RerunFailedRun] starts the failed ones
// where the forge can. Gitea refuses a run still going; Forgejo starts any
// finished run.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 1.26; a run still going answers 400 (services/actions/rerun.go:71-74 at v1.27.3); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 17, which starts any finished run again (routers/api/v1/repo/action.go:1167-1237 at v17.0.3); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.RerunRun  Gitea service, estimate 1; Forgejo service, estimate 1
func RerunRun(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runCall(repo, runID)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opRerunRun, call, nil)
	return err
}

// ApproveRun lets run runID of repo, held until a maintainer approves it,
// start: the run [forgeapi.WaitForkApproval] holds. Approving a run approved
// before answers nil. Forgejo's API has no approval, so a Forgejo client
// refuses it before any request, from the product detected when it opened.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/approve, served from 28; a run that never awaited approval answers 409, read as KindConflict (routers/api/v1/repo/actions_run.go:160-205 at v28.4.0); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ApproveRun  Gitea service, estimate 1
func ApproveRun(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runCall(repo, runID)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opApproveRun, call, nil)
	return err
}
