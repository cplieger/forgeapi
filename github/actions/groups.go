package actions

import (
	"context"
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Visibility is which repositories of an organization may use one of its
// runner groups.
type Visibility int

// The Visibility members, the visibility enumeration of GitHub's runner
// group bodies
// (https://docs.github.com/en/rest/actions/self-hosted-runner-groups#create-a-self-hosted-runner-group-for-an-organization).
const (
	// VisibilityUnknown is the zero value: GitHub sent no visibility, or one
	// outside this table, which is counted and logged. A write naming it is
	// refused [forgeapi.CodeRequestInvalid] before any request.
	VisibilityUnknown Visibility = iota
	// VisibilityAll is every repository of the organization.
	VisibilityAll
	// VisibilitySelected is the repositories [SetRunnerGroupRepos] names.
	VisibilitySelected
	// VisibilityPrivate is the organization's private repositories.
	VisibilityPrivate
)

// String returns the member's spelling: "unknown", or GitHub's "all",
// "selected" or "private".
func (v Visibility) String() string {
	switch v {
	case VisibilityAll:
		return spellAll
	case VisibilitySelected:
		return spellSelected
	case VisibilityPrivate:
		return "private"
	case VisibilityUnknown:
	}
	return nameUnknown
}

// GitHub's spellings the visibility, policy and attempts sets share.
const (
	spellAll      = "all"
	spellSelected = "selected"
)

var _ fmt.Stringer = Visibility(0)

// visibility is raw as a Visibility, an unlisted value counted under field.
func visibility(x *seam.Conn, field seam.Words, raw string) Visibility {
	switch member(raw) {
	case spellAll:
		return VisibilityAll
	case spellSelected:
		return VisibilitySelected
	case VisibilityPrivate.String():
		return VisibilityPrivate
	case "":
	default:
		x.Unmapped(field, raw)
	}
	return VisibilityUnknown
}

// RunnerGroup is one runner group of an organization.
type RunnerGroup struct {
	// Name is the group's name.
	Name string
	// NetworkConfigurationID is the hosted compute network configuration the
	// group's GitHub-hosted runners use, empty where it names none; GHES
	// sends none.
	NetworkConfigurationID string
	// HostedRunnersURL is the API address of the group's GitHub-hosted
	// runners, empty where GitHub sends none, as GHES does.
	HostedRunnersURL string
	// SelectedWorkflows are the workflows the group runs where
	// RestrictedToWorkflows is set, each "owner/repo/path@ref".
	SelectedWorkflows []string
	// ID is the group's id.
	ID int64
	// Visibility is which repositories may use the group.
	Visibility Visibility
	// Default is whether this is the organization's default group, which
	// takes every runner no other group holds.
	Default bool
	// Inherited is whether the group is the enterprise's, shared with the
	// organization, which the organization cannot change.
	Inherited bool
	// AllowsPublicRepos is whether public repositories may use the group.
	AllowsPublicRepos bool
	// InheritedAllowsPublicRepos is whether the enterprise lets public
	// repositories use an inherited group.
	InheritedAllowsPublicRepos bool
	// RestrictedToWorkflows is whether the group runs only
	// SelectedWorkflows.
	RestrictedToWorkflows bool
	// WorkflowRestrictionsReadOnly is whether RestrictedToWorkflows and
	// SelectedWorkflows cannot be changed, as on a group the enterprise
	// restricts.
	WorkflowRestrictionsReadOnly bool
}

type (
	wireGroup struct {
		Name                         string   `json:"name"`
		Visibility                   string   `json:"visibility"`
		NetworkConfigurationID       string   `json:"network_configuration_id"`
		HostedRunnersURL             string   `json:"hosted_runners_url"`
		SelectedWorkflows            []string `json:"selected_workflows"`
		ID                           int64    `json:"id"`
		Default                      bool     `json:"default"`
		Inherited                    bool     `json:"inherited"`
		AllowsPublicRepos            bool     `json:"allows_public_repositories"`
		InheritedAllowsPublicRepos   bool     `json:"inherited_allows_public_repositories"`
		RestrictedToWorkflows        bool     `json:"restricted_to_workflows"`
		WorkflowRestrictionsReadOnly bool     `json:"workflow_restrictions_read_only"`
	}
	wireGroups struct {
		Groups     []wireGroup `json:"runner_groups"`
		TotalCount int         `json:"total_count"`
	}
	wireRepos struct {
		Repositories []seam.GitHubRepoRecord `json:"repositories"`
		TotalCount   int                     `json:"total_count"`
	}
)

func runnerGroup(x *seam.Conn, w *wireGroup) RunnerGroup {
	return RunnerGroup{
		Name: w.Name, NetworkConfigurationID: w.NetworkConfigurationID, HostedRunnersURL: w.HostedRunnersURL,
		SelectedWorkflows: w.SelectedWorkflows, ID: w.ID,
		Visibility: visibility(x, seam.Say("runner group visibility (rest)"), w.Visibility),
		Default:    w.Default, Inherited: w.Inherited, AllowsPublicRepos: w.AllowsPublicRepos,
		InheritedAllowsPublicRepos: w.InheritedAllowsPublicRepos, RestrictedToWorkflows: w.RestrictedToWorkflows,
		WorkflowRestrictionsReadOnly: w.WorkflowRestrictionsReadOnly,
	}
}

// groupCall is the call naming group n of organization org, then rest.
func groupCall(org string, n int64, rest ...string) (*seam.Call, error) {
	if org == "" {
		return nil, seam.Invalid(seam.Say("the call names no organization"))
	}
	groupID, err := seam.ID(n)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Segments: append([]string{org, groupID}, rest...)}, nil
}

// orgCall is the call naming organization org, then rest.
func orgCall(org string, rest ...string) (*seam.Call, error) {
	if org == "" {
		return nil, seam.Invalid(seam.Say("the call names no organization"))
	}
	return &seam.Call{Segments: append([]string{org}, rest...)}, nil
}

// ListRunnerGroups is one page of organization org's runner groups.
// [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it, and
// [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/runner-groups; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	actions.ListRunnerGroups  GitHub core, estimate 1, 1 point
func ListRunnerGroups(ctx context.Context, c *forgeapi.Client, org string, opts ...forgeapi.ListOption) (_ forgeapi.Page[RunnerGroup], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgCall(org)
	if err != nil {
		return forgeapi.Page[RunnerGroup]{}, err
	}
	return seam.List(ctx, x, opListRunnerGroups, call, opts, func(_ seam.Answer, w *wireGroups) (seam.Rows[RunnerGroup], error) {
		rows := make([]RunnerGroup, 0, len(w.Groups))
		for i := range w.Groups {
			rows = append(rows, runnerGroup(x, &w.Groups[i]))
		}
		return seam.Rows[RunnerGroup]{Items: rows, Answered: len(w.Groups), Total: &w.TotalCount}, nil
	})
}

// ListRunnerGroupRepos is one page of the repositories that may use runner
// group id of organization org, a [VisibilitySelected] group's.
// [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it, and
// [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/runner-groups/{runner_group_id}/repositories; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	actions.ListRunnerGroupRepos  GitHub core, estimate 1, 1 point
func ListRunnerGroupRepos(ctx context.Context, c *forgeapi.Client, org string, id int64, opts ...forgeapi.ListOption) (_ forgeapi.Page[forgeapi.Repository], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupCall(org, id)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	return seam.List(ctx, x, opListRunnerGroupRepos, call, opts, repoRows(x))
}

// repoRows decodes a repository list page, leaving out a record that names
// no repository the base answers.
func repoRows(x *seam.Conn) func(seam.Answer, *wireRepos) (seam.Rows[forgeapi.Repository], error) {
	return func(_ seam.Answer, w *wireRepos) (seam.Rows[forgeapi.Repository], error) {
		rows := make([]forgeapi.Repository, 0, len(w.Repositories))
		for i := range w.Repositories {
			if repo, ok := x.DecodeGitHubRepo(&w.Repositories[i]); ok {
				rows = append(rows, repo)
			}
		}
		return seam.Rows[forgeapi.Repository]{Items: rows, Answered: len(w.Repositories), Total: &w.TotalCount}, nil
	}
}
