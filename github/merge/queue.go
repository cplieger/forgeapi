package merge

import (
	"context"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// MergingStrategy is which commits of a merge group must pass their checks
// (https://docs.github.com/en/graphql/reference/enums#mergequeuemergingstrategy).
type MergingStrategy int

// The MergingStrategy members.
const (
	// MergingUnknown is the zero value: GitHub sent none, or a strategy
	// outside this table, which is counted and logged.
	MergingUnknown MergingStrategy = iota
	// MergingAllGreen is ALLGREEN: an entry merges only where it passes.
	MergingAllGreen
	// MergingHeadGreen is HEADGREEN: a failing entry may merge with a
	// passing one after it.
	MergingHeadGreen
)

// Queue is a branch's merge queue
// (https://docs.github.com/en/graphql/reference/objects#mergequeue).
type Queue struct {
	// Config is the queue's configuration, nil where GitHub sends none.
	Config *QueueConfig
	// URL is the queue's page.
	URL string
	// NextEntryEstimatedTimeToMerge is GitHub's estimate of how long a
	// pull request added now would take to merge, [DurationUnknown] where
	// it sends none.
	NextEntryEstimatedTimeToMerge time.Duration
}

// QueueConfig is a merge queue's configuration
// (https://docs.github.com/en/graphql/reference/objects#mergequeueconfiguration).
// A count GitHub does not send is [forgeapi.CountUnknown], a duration
// [DurationUnknown].
type QueueConfig struct {
	// MergeMethod is the method the queue merges with, in the spelling of
	// [forgeapi.RepoAffordances.MergeStrategies]: "merge", "squash" or
	// "rebase", empty where GitHub sends none or another.
	MergeMethod string
	// CheckResponseTimeout is how long a check may take to report before
	// it counts as failed.
	CheckResponseTimeout time.Duration
	// MinimumEntriesToMergeWaitTime is how long the queue waits for
	// MinimumEntriesToMerge before it merges fewer.
	MinimumEntriesToMergeWaitTime time.Duration
	MaximumEntriesToBuild         int
	MaximumEntriesToMerge         int
	MinimumEntriesToMerge         int
	MergingStrategy               MergingStrategy
}

type wireQueue struct {
	Config *struct {
		MergeMethod     *string `json:"mergeMethod"`
		MergingStrategy *string `json:"mergingStrategy"`
		CheckTimeout    *int64  `json:"checkResponseTimeout"`
		WaitTime        *int64  `json:"minimumEntriesToMergeWaitTime"`
		MaximumToBuild  *int    `json:"maximumEntriesToBuild"`
		MaximumToMerge  *int    `json:"maximumEntriesToMerge"`
		MinimumToMerge  *int    `json:"minimumEntriesToMerge"`
	} `json:"configuration"`
	NextEstimate *int64 `json:"nextEntryEstimatedTimeToMerge"`
	URL          string `json:"url"`
}

// mergeMethods maps GitHub's PullRequestMergeMethod.
var mergeMethods = map[string]string{"MERGE": methodMerge, "SQUASH": methodSquash, "REBASE": methodRebase}

// mergingStrategies maps GitHub's MergeQueueMergingStrategy.
var mergingStrategies = map[string]MergingStrategy{"ALLGREEN": MergingAllGreen, "HEADGREEN": MergingHeadGreen}

// ReadQueue is the merge queue of branch in repo, the default branch's
// where branch is empty, and false where the branch has none. A repository
// answering under another name is refused [forgeapi.KindMoved] with
// [forgeapi.CodeRepoRefStale] and its new home.
//
// Per forge:
//
//	GitHub   the QueueConfig document: the branch's merge queue, the default branch's where none is named, with its configuration and the estimated time to merge a newly added entry; a branch without a queue answers none; another nameWithOwner refused moved, repo_ref_stale, 1 request
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	merge.ReadQueue  GitHub graphql, estimate 1, 1 point
func ReadQueue(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, branch string) (_ Queue, _ bool, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	vars := map[string]any{}
	if branch != "" {
		vars["branch"] = branch
	}
	var out struct {
		Repository struct {
			MergeQueue *wireQueue `json:"mergeQueue"`
		} `json:"repository"`
	}
	if _, err := x.Document(ctx, opReadQueue, &seam.Doc{Repo: repo, Vars: vars}, &out); err != nil {
		return Queue{}, false, err
	}
	w := out.Repository.MergeQueue
	if w == nil {
		return Queue{}, false, nil
	}
	q := Queue{URL: w.URL, NextEntryEstimatedTimeToMerge: seconds(w.NextEstimate)}
	if cfg := w.Config; cfg != nil {
		q.Config = &QueueConfig{
			MergeMethod: mapped(x, seam.Say("merge queue method"), cfg.MergeMethod, mergeMethods), MergingStrategy: mapped(x, seam.Say("merge queue strategy"), cfg.MergingStrategy, mergingStrategies),
			CheckResponseTimeout: minutes(cfg.CheckTimeout), MinimumEntriesToMergeWaitTime: minutes(cfg.WaitTime),
			MaximumEntriesToBuild: count(cfg.MaximumToBuild), MaximumEntriesToMerge: count(cfg.MaximumToMerge), MinimumEntriesToMerge: count(cfg.MinimumToMerge),
		}
	}
	return q, true, nil
}

// mapped is raw's member of table, the zero value where raw is nil, and
// counted where table holds no such member.
func mapped[T comparable](x *seam.Conn, field seam.Words, raw *string, table map[string]T) T {
	var zero T
	if raw == nil {
		return zero
	}
	v, ok := table[*raw]
	if !ok {
		x.Unmapped(field, *raw)
	}
	return v
}

// minutes is n minutes, [DurationUnknown] where n is nil.
func minutes(n *int64) time.Duration {
	if n == nil {
		return DurationUnknown
	}
	return time.Duration(*n) * time.Minute
}

// count is n, [forgeapi.CountUnknown] where n is nil.
func count(n *int) int {
	if n == nil {
		return forgeapi.CountUnknown
	}
	return *n
}
