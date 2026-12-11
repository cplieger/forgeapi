// Package actions reads and changes GitHub Actions state the base does not
// carry: the runs a repository has not finished and their jobs, the
// self-hosted runners of a repository or an organization with their labels,
// an organization's runner groups and self-hosted runner policy, the
// domains a runner reaches Actions on, the variables of a repository, an
// organization or an environment, and a repository's workflows and their
// runs.
// It answers github.com and GHES; on any other product every function
// answers [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported]
// before any request.
//
// Every write is sent once and never retried: a write whose answer was lost
// answers [forgeapi.CodeOutcomeUnknown], and the caller reads back to learn
// whether GitHub acted.
package actions

import (
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names a group of this package's functions for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureQueue is [ListQueuedRuns] and [ListJobs].
	FeatureQueue
	// FeatureRunners is [ReadRunner], [ListRunners], [DeleteRunner] and the
	// runner label writes.
	FeatureRunners
	// FeatureRunnerGroups is an organization's runner groups, their
	// repositories and their runners.
	FeatureRunnerGroups
	// FeatureSelfHostedPolicy is [SelfHostedPolicy], its repositories and
	// their writes.
	FeatureSelfHostedPolicy
	// FeatureInboundDomains is [InboundDomains].
	FeatureInboundDomains
	// FeatureVariables is the variables of every [VariableScope] and an
	// organization variable's repositories.
	FeatureVariables
	// FeatureWorkflows is a repository's workflows, their writes and
	// [ListWorkflowRuns].
	FeatureWorkflows
	// FeatureWorkflowUsage is [WorkflowUsage], which github.com alone
	// serves.
	FeatureWorkflowUsage
)

// Offered is whether c serves every function of f, and why, from what c
// holds; it sends nothing. A GHES client answers [forgeapi.SupportUnknown]
// until a read of the instance's version answered.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	x := seam.Of(c)
	v := func(s forgeapi.Support, ev forgeapi.Evidence) support { return support{s: s, ev: ev} }
	switch f {
	case FeatureQueue:
		return every(v(x.Support(opListQueuedRuns)), v(x.Support(opListJobs)))
	case FeatureRunners:
		return every(
			v(x.Support(opReadRunner)), v(x.Support(opListRunners)), v(x.Support(opDeleteRunner)),
			v(x.Support(opAddRunnerLabels)), v(x.Support(opSetRunnerLabels)),
			v(x.Support(opRemoveCustomRunnerLabels)), v(x.Support(opRemoveRunnerLabel)),
		)
	case FeatureRunnerGroups:
		return every(
			v(x.Support(opListRunnerGroups)), v(x.Support(opReadRunnerGroup)), v(x.Support(opCreateRunnerGroup)),
			v(x.Support(opUpdateRunnerGroup)), v(x.Support(opDeleteRunnerGroup)), v(x.Support(opListRunnerGroupRepos)),
			v(x.Support(opSetRunnerGroupRepos)), v(x.Support(opListRunnerGroupRunners)),
			v(x.Support(opSetRunnerGroupRunners)), v(x.Support(opAddRunnerGroupRunner)),
			v(x.Support(opRemoveRunnerGroupRunner)),
		)
	case FeatureSelfHostedPolicy:
		return every(
			v(x.Support(opSelfHostedPolicy)), v(x.Support(opSetSelfHostedPolicy)), v(x.Support(opListSelfHostedRepos)),
			v(x.Support(opSetSelfHostedRepos)), v(x.Support(opAddSelfHostedRepo)), v(x.Support(opRemoveSelfHostedRepo)),
		)
	case FeatureInboundDomains:
		return x.Support(opInboundDomains)
	case FeatureVariables:
		return every(
			v(x.Support(opListVariables)), v(x.Support(opReadVariable)), v(x.Support(opSetVariable)),
			v(x.Support(opDeleteVariable)), v(x.Support(opListVariableRepos)), v(x.Support(opSetVariableRepos)),
		)
	case FeatureWorkflows:
		return every(
			v(x.Support(opListWorkflows)), v(x.Support(opReadWorkflow)), v(x.Support(opEnableWorkflow)),
			v(x.Support(opDisableWorkflow)), v(x.Support(opDispatchWorkflow)), v(x.Support(opListWorkflowRuns)),
		)
	case FeatureWorkflowUsage:
		return x.Support(opWorkflowUsage)
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// support is one operation's verdict.
type support struct {
	ev forgeapi.Evidence
	s  forgeapi.Support
}

// every is the first verdict that is not yes, or the last.
func every(verdicts ...support) (forgeapi.Support, forgeapi.Evidence) {
	for _, v := range verdicts {
		if v.s != forgeapi.SupportYes {
			return v.s, v.ev
		}
	}
	last := verdicts[len(verdicts)-1]
	return last.s, last.ev
}

// Scope is where a runner is registered: a repository or an organization.
// The zero Scope names neither and is refused [forgeapi.CodeRequestInvalid]
// before any request.
type Scope struct {
	repo forgeapi.RepoRef
	org  string
}

// RepoScope is repository repo's runners.
func RepoScope(repo forgeapi.RepoRef) Scope { return Scope{repo: repo} }

// OrgScope is organization org's runners.
func OrgScope(org string) Scope { return Scope{org: org} }

// call is the variant s takes and its route segments, then rest, or the
// refusal of a scope naming no repository or organization.
func (s Scope) call(rest ...string) (*seam.Call, error) {
	switch {
	case s.org != "":
		return &seam.Call{Variant: variantOrg, Segments: append([]string{s.org}, rest...)}, nil
	case s.repo.Selector == "":
		return nil, seam.Invalid(seam.Say("the scope names no repository or organization"))
	}
	segments, err := seam.RepoSegments(s.repo)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Variant: variantRepo, Segments: append(segments, rest...)}, nil
}

// The spec variants of a repository's and an organization's scope.
const (
	variantRepo = "repo"
	variantOrg  = "org"
)

// id is a positive id as a route segment, or the refusal of one that is
// not positive, which names no record GitHub holds.
func id(n int64) (string, error) {
	if n < 1 {
		return "", seam.Invalid(seam.Say("the id is not positive"))
	}
	return strconv.FormatInt(n, 10), nil
}
