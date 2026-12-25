// Package actions reads GitHub Actions state the base does not carry: the
// runs a repository has not finished and their jobs, the self-hosted runners
// of a repository or an organization, an organization's runner groups, and a
// repository's workflows.
// It answers github.com and GHES; on any other product every function
// answers [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported]
// before any request.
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
	// FeatureRunners is [ReadRunner] and [ListRunners].
	FeatureRunners
	// FeatureRunnerGroups is an organization's runner groups and their
	// repositories.
	FeatureRunnerGroups
	// FeatureWorkflows is a repository's workflows.
	FeatureWorkflows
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
		return x.SupportAll(opReadRunner, opListRunners)
	case FeatureRunnerGroups:
		return x.SupportAll(opListRunnerGroups, opListRunnerGroupRepos)
	case FeatureWorkflows:
		return x.SupportAll(opListWorkflows, opReadWorkflow)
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
