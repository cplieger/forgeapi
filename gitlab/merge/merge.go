// Package merge reads and joins GitLab's merge trains, the path the base's
// [forgeapi.Client.MergePR] refuses to go around: where a merge request
// stands on its project's train, the train's finished cars, and the add to
// the train, now or once its checks pass. It answers gitlab.com and
// self-managed GitLab from 15.10, the first release whose merge trains API
// adds a merge request; on any other product every function answers
// [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported]
// before any request.
//
// Every read but [ReadTarget]'s first addresses the project by its forge
// id, so a project created later at the path is never read, and compares
// the id each answer names with it: another is a replacement, refused
// [forgeapi.KindMoved] with [forgeapi.CodeRepoRefStale]. There is no cancel:
// GitLab's cancel also removes a car from the train, so an arm on a project
// that can run a train is cancelled on GitLab's page.
package merge

import (
	"fmt"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names a part of this package for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureTrain is every function of this package.
	FeatureTrain
)

// Offered is whether c serves f, and why, from what c holds; it sends
// nothing. Self-managed GitLab answers [forgeapi.SupportUnknown] until a
// read of its version answered, then [forgeapi.SupportNo] below 15.10 with
// that floor in the evidence. Whether a project runs a train is the
// project's: [Target.Queue], and the base row's DirectMergeRefusal; a
// project below Premium reads as running none.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	if f == FeatureTrain {
		return seam.Of(c).SupportAll(opListTargets, opReadTarget, opMerge, opStatus, opListCompleted)
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// PositionUnknown is an [Entry]'s Position where the answer names none.
const PositionUnknown = -1

// DurationUnknown is a duration GitLab did not send.
const DurationUnknown time.Duration = -1

// EntryState is where a merge request stands on its train, read from its
// car's status, the car's pipeline and its place
// (ee/app/models/merge_trains/car.rb at v19.6.3-ee).
type EntryState int

// The EntryState members.
const (
	// EntryUnknown is the zero value: a car status or pipeline status
	// outside this table, which is counted and logged, or a car with no
	// pipeline where one is due.
	EntryUnknown EntryState = iota
	// EntryNone is a merge request on no train, or one whose car merged.
	EntryNone
	// EntryWaiting is a car before its first pipeline, one whose pipeline
	// is recreated, or one whose pipeline passed behind another car.
	EntryWaiting
	// EntryChecking is a car whose pipeline runs.
	EntryChecking
	// EntryMergeable is the first car of its branch, its pipeline passed:
	// GitLab merges it next.
	EntryMergeable
	// EntryUnmergeable is a car whose pipeline failed, was cancelled or
	// was skipped, until GitLab drops it from the train.
	EntryUnmergeable
	// EntryMerging is a car GitLab is merging; it has left the active list.
	EntryMerging
)

// String returns the member's spelling: "unknown", "none", "waiting", "checking", "mergeable", "unmergeable" or
// "merging".
func (s EntryState) String() string {
	return seam.NameOf([]string{"unknown", "none", "waiting", "checking", "mergeable", "unmergeable", "merging"}, s)
}

var _ fmt.Stringer = EntryState(0)

// Entry is a merge request's car on its project's merge train. A row read
// from no car carries EntryNone and every other field empty.
type Entry struct {
	// EnqueuedAt is when the car joined the train, UpdatedAt when it last
	// changed, and MergedAt when it merged, zero before.
	EnqueuedAt time.Time
	UpdatedAt  time.Time
	MergedAt   time.Time
	// Branch is the branch the train merges into.
	Branch string
	// AddedBy is the login of the account that added the merge request.
	AddedBy string
	// PipelineURL is the car's train pipeline's page, empty where it has
	// none.
	PipelineURL string
	State       EntryState
	// Position is 1 for the next to merge on its branch, [PositionUnknown]
	// on a car no longer active and on EntryNone.
	Position int
	// PipelineID is the car's train pipeline, 0 where it has none.
	PipelineID int64
	// Duration is how long the car took from joining to merging,
	// [DurationUnknown] before it merged.
	Duration time.Duration
}

// Target is one merge request's place on its train.
type Target struct {
	// HeadSHA is the merge request's head, empty on a row read from a car,
	// which names the train pipeline's commit and not the merge request's;
	// take the head from the base's [forgeapi.PullRequest] row.
	HeadSHA string
	// WebURL is the merge request's page.
	WebURL string
	Entry  Entry
	PR     int
	State  forgeapi.PRState
	// Queue is whether the project runs a merge train.
	Queue bool
}
