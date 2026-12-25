// Package actions reads and changes GitHub Actions state the base does not
// carry: the runs a repository has not finished and their jobs, the
// self-hosted runners of a repository or an organization with their labels,
// an organization's runner groups and self-hosted runner policy, the
// domains a runner reaches Actions on, the variables of a repository, an
// organization or an environment, a repository's workflows and their runs,
// and the writes that let a held run go on: a whole run started again, a
// fork's run approved, a deployment reviewed.
// It answers github.com and GHES; on any other product every function
// answers [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported]
// before any request.
//
// Every write is sent once and never retried: a write whose answer was lost
// answers [forgeapi.CodeOutcomeUnknown], and the caller reads back to learn
// whether GitHub acted.
package actions

import (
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
	// FeatureRerunRun is [RerunRun].
	FeatureRerunRun
	// FeatureApproveRun is [ApproveRun], which github.com alone serves.
	FeatureApproveRun
	// FeatureDeploymentReviews is [PendingDeployments] and
	// [ReviewDeployments].
	FeatureDeploymentReviews
)

// Offered is whether c serves every function of f, and why, from what c
// holds; it sends nothing. A GHES client answers [forgeapi.SupportUnknown]
// until a read of the instance's version answered.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	x := seam.Of(c)
	switch f {
	case FeatureQueue:
		return x.SupportAll(opListQueuedRuns, opListJobs)
	case FeatureRunners:
		return x.SupportAll(
			opReadRunner, opListRunners, opDeleteRunner,
			opAddRunnerLabels, opSetRunnerLabels,
			opRemoveCustomRunnerLabels, opRemoveRunnerLabel,
		)
	case FeatureRunnerGroups:
		return x.SupportAll(
			opListRunnerGroups, opReadRunnerGroup, opCreateRunnerGroup,
			opUpdateRunnerGroup, opDeleteRunnerGroup, opListRunnerGroupRepos,
			opSetRunnerGroupRepos, opListRunnerGroupRunners,
			opSetRunnerGroupRunners, opAddRunnerGroupRunner,
			opRemoveRunnerGroupRunner,
		)
	case FeatureSelfHostedPolicy:
		return x.SupportAll(
			opSelfHostedPolicy, opSetSelfHostedPolicy, opListSelfHostedRepos,
			opSetSelfHostedRepos, opAddSelfHostedRepo, opRemoveSelfHostedRepo,
		)
	case FeatureInboundDomains:
		return x.Support(opInboundDomains)
	case FeatureVariables:
		return x.SupportAll(
			opListVariables, opReadVariable, opSetVariable,
			opDeleteVariable, opListVariableRepos, opSetVariableRepos,
		)
	case FeatureWorkflows:
		return x.SupportAll(
			opListWorkflows, opReadWorkflow, opEnableWorkflow,
			opDisableWorkflow, opDispatchWorkflow, opListWorkflowRuns,
		)
	case FeatureWorkflowUsage:
		return x.Support(opWorkflowUsage)
	case FeatureRerunRun:
		return x.Support(opRerunRun)
	case FeatureApproveRun:
		return x.Support(opApproveRun)
	case FeatureDeploymentReviews:
		return x.SupportAll(opPendingDeployments, opReviewDeployments)
	case FeatureUnknown:
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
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
