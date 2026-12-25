package forgeapi

import "github.com/cplieger/forgeapi/v3/internal/transport"

// optionFunc adapts a mutator to [Option]. One adapter serves every With*
// function in this package, which is what keeps each option's whole content the
// clause it sets.
type optionFunc func(*transport.Settings)

func (f optionFunc) applyOption(s *transport.Settings) { f(s) }

// listOptionFunc adapts a mutator to [ListOption].
type listOptionFunc func(*transport.ListSettings)

func (f listOptionFunc) applyListOption(s *transport.ListSettings) { f(s) }

// readOptionFunc adapts a mutator to [ReadOption].
type readOptionFunc func(*readSettings)

func (f readOptionFunc) applyReadOption(s *readSettings) { f(s) }

// nameUnknown is the spelling every enumeration's zero member renders as, which is
// the honest answer for an unpopulated field rather than a wrong one.
const nameUnknown = "unknown"

// memberPublic is the wire word GitHub and GitLab give a public repository's
// visibility, and GitHub the event of a repository made public.
const memberPublic = "public"

// memberInternal is the wire word GitHub and GitLab give an internal
// repository's visibility.
const memberInternal = "internal"

// paramName is the name parameter several routes' queries and documents'
// variables take.
const paramName = "name"

// The spellings several forges' members and several enumerations share.
const (
	memberAll        = "all"
	memberCompleted  = "completed"
	memberNotPlan    = "not_planned"
	memberDuplicate  = "duplicate"
	memberResolved   = "resolved"
	memberSpam       = "spam"
	memberUser       = "user"
	memberIssues     = "issues"
	memberIssue      = "issue"
	keyState         = "state"
	memberSuccess    = "success"
	memberFailure    = "failure"
	memberFailed     = "failed"
	memberError      = "error"
	memberPending    = "pending"
	memberRunning    = "running"
	memberWarning    = "warning"
	memberSkipped    = "skipped"
	memberCanceled   = "canceled"
	memberCancelled  = "cancelled"
	memberNeutral    = "neutral"
	memberQueued     = "queued"
	memberWaiting    = "waiting"
	memberInProgress = "in_progress"
	memberCreated    = "created"
	memberPreparing  = "preparing"
	memberManual     = "manual"
	memberPush       = "push"
	memberOther      = "other"
	memberPackage    = "package"
	memberTrue       = "true"
	keyType          = "type"
	memberFalse      = "false"
	memberPull       = "pull_request"
	memberSchedule   = "schedule"
	memberRequested  = "requested"
	memberBlocked    = "blocked"
	memberBehind     = "behind"
	memberDefault    = "default"
	keyStatus        = "status"
)

// nameGitHubDotCom is github.com's spelling as a product, an instance and a
// pacing row's host.
const nameGitHubDotCom = "github.com"

// nameOf returns the member's spelling from a table, and the table's first entry
// for a value outside it, which is every enumeration's unknown member: a value
// nothing mapped renders as the honest unknown rather than as a number.
func nameOf[T ~int](names []string, v T) string {
	if int(v) < 0 || int(v) >= len(names) {
		return names[0]
	}
	return names[int(v)]
}
