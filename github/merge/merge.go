// Package merge reads and merges through GitHub's merge queues and pull
// request stacks, the paths the base's [forgeapi.Client.MergePR] refuses to
// go around: a pull request's place on its branch's queue, the stack a
// merge would take with it, a queue's own configuration, and the merge,
// enqueue, auto-merge, cancel and dequeue through them.
// It answers github.com and GHES (the queue from 3.19, the oldest
// Enterprise Server schema defining it; stacks on github.com alone); on any
// other product every function answers [forgeapi.KindUnsupported] with
// [forgeapi.CodeCapabilityUnsupported] before any request.
//
// Every read compares the repository it answered with the one addressed:
// another id at the address is a replacement, refused [forgeapi.KindMoved]
// with [forgeapi.CodeRepoRefStale], and a rename answers as each function
// says.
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
	// FeatureQueue is the merge queue: [ListTargets], [ReadTarget],
	// [ReadQueue], [Merge], [Status], [CancelAutoMerge] and [Dequeue].
	FeatureQueue
	// FeatureStack is a target's [Stack], which only github.com answers.
	FeatureStack
)

// Offered is whether c serves f, and why, from what c holds; it sends
// nothing. A GHES client answers FeatureQueue [forgeapi.SupportUnknown]
// until a read of the instance's version answered, and FeatureStack
// [forgeapi.SupportNo], since no GHES schema defines a stack.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	x := seam.Of(c)
	switch f {
	case FeatureQueue:
		return x.SupportAll(opListTargets, opReadTarget, opReadQueue, opMerge, opStatus, opCancelAutoMerge, opDequeue)
	case FeatureStack:
		return x.SupportRow(opReadTarget, rowTarget)
	case FeatureUnknown:
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// PositionUnknown is an [Entry]'s Position where the answer names none.
const PositionUnknown = -1

// DurationUnknown is a duration GitHub did not send.
const DurationUnknown time.Duration = -1

// EntryState is where a pull request stands on its merge queue
// (https://docs.github.com/en/graphql/reference/enums#mergequeueentrystate).
type EntryState int

// The EntryState members.
const (
	// EntryUnknown is the zero value: GitHub sent a state outside this
	// table, which is counted and logged.
	EntryUnknown EntryState = iota
	// EntryNone is a pull request on no queue.
	EntryNone
	// EntryWaiting is QUEUED: waiting its turn.
	EntryWaiting
	// EntryChecking is AWAITING_CHECKS: its checks run.
	EntryChecking
	// EntryMergeable is MERGEABLE.
	EntryMergeable
	// EntryUnmergeable is UNMERGEABLE.
	EntryUnmergeable
	// EntryLocked is LOCKED, which GitHub defines no further.
	EntryLocked
)

// String returns the member's spelling: "unknown", "none", "waiting", "checking", "mergeable", "unmergeable" or
// "locked".
func (s EntryState) String() string {
	return seam.NameOf([]string{"unknown", "none", "waiting", "checking", "mergeable", "unmergeable", "locked"}, s)
}

var _ fmt.Stringer = EntryState(0)

// Entry is a pull request's merge queue entry.
type Entry struct {
	// EnqueuedAt is when it joined the queue, zero on EntryNone.
	EnqueuedAt time.Time
	// Branch is the branch the queue merges into: for a stacked pull
	// request, the stack's trunk.
	Branch string
	// Enqueuer is the login of the account that queued it.
	Enqueuer string
	// HeadCommit and BaseCommit are the commits its checks run on, empty
	// where GitHub names none.
	HeadCommit string
	BaseCommit string
	// EnqueuerKind is the kind of account Enqueuer is.
	EnqueuerKind forgeapi.AccountKind
	State        EntryState
	// Position is 1 for the next to merge, [PositionUnknown] on EntryNone.
	Position int
	// EstimatedTimeToMerge is GitHub's estimate of how long until it
	// merges, [DurationUnknown] where GitHub sends none.
	EstimatedTimeToMerge time.Duration
	// Jump is whether it jumps the line, and Solo whether it is built
	// alone.
	Jump bool
	Solo bool
}

// Target is one pull request's merge path, read in one answer.
type Target struct {
	// Stack is the stack it is in, nil when it is in none, and always on
	// GHES.
	Stack *Stack
	// HeadSHA is its head commit.
	HeadSHA string
	// BaseRef is the branch it merges into; for a stacked pull request
	// this is the trunk only on the bottom one.
	BaseRef string
	Entry   Entry
	PR      int
	State   forgeapi.PRState
	// Queue is whether it merges through a merge queue: for a stacked one,
	// its trunk's queue.
	Queue bool
}

// Stack is the pull request stack a target is in
// (https://docs.github.com/en/graphql/reference/objects#pullrequeststack).
type Stack struct {
	// Trunk is the branch the stack merges into.
	Trunk string
	// MergesWith are the open pull requests below this one, bottom first,
	// which merging it takes along; empty, never nil.
	MergesWith []int
	// Heads are each one's head commit, in MergesWith's order.
	Heads []string
	// ArmedBy is the pull request whose auto-merge request covers this
	// one, 0 where Armed is false.
	ArmedBy int
	// Armed is whether an auto-merge request covers the stack.
	Armed bool
	// Readable is whether every position from the bottom through this one
	// answered one pull request with its number, state and head, and the
	// bottom one its queue; false makes MergesWith hold only what was read,
	// so the row is for display only.
	Readable bool
}
