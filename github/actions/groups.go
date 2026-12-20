package actions

import (
	"context"
	"fmt"
	"net/http"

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
	wireNewGroup struct {
		Name                   string   `json:"name"`
		Visibility             string   `json:"visibility"`
		NetworkConfigurationID string   `json:"network_configuration_id,omitempty"`
		RepoIDs                []int64  `json:"selected_repository_ids"`
		RunnerIDs              []int64  `json:"runners"`
		SelectedWorkflows      []string `json:"selected_workflows"`
		AllowsPublicRepos      bool     `json:"allows_public_repositories"`
		RestrictedToWorkflows  bool     `json:"restricted_to_workflows"`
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

// NewRunnerGroup is a runner group [CreateRunnerGroup] creates; a nil one
// is refused [forgeapi.CodeRequestInvalid] before any request.
type NewRunnerGroup struct {
	// Name is the group's name; empty is refused
	// [forgeapi.CodeRequestInvalid] before any request.
	Name string
	// NetworkConfigurationID is the hosted compute network configuration for
	// the group's GitHub-hosted runners, empty for none; GHES takes none.
	NetworkConfigurationID string
	// RepoIDs are the repositories that may use a [VisibilitySelected]
	// group.
	RepoIDs []int64
	// RunnerIDs are the organization's runners the group takes.
	RunnerIDs []int64
	// SelectedWorkflows are the workflows the group runs where
	// RestrictedToWorkflows is set, each "owner/repo/path@ref".
	SelectedWorkflows []string
	// Visibility is which repositories may use the group;
	// [VisibilityUnknown] and a value no member holds are refused
	// [forgeapi.CodeRequestInvalid] before any request.
	Visibility Visibility
	// AllowsPublicRepos is whether public repositories may use the group.
	AllowsPublicRepos bool
	// RestrictedToWorkflows is whether the group runs only
	// SelectedWorkflows.
	RestrictedToWorkflows bool
}

// RunnerGroupChange is what [UpdateRunnerGroup] changes; a nil member
// leaves its setting as it is, and a nil change is refused
// [forgeapi.CodeRequestInvalid] before any request.
type RunnerGroupChange struct {
	// Visibility is the group's new visibility; [VisibilityUnknown] and a
	// value no member holds are refused [forgeapi.CodeRequestInvalid]
	// before any request.
	Visibility *Visibility
	// AllowsPublicRepos is whether public repositories may use the group.
	AllowsPublicRepos *bool
	// RestrictedToWorkflows is whether the group runs only
	// SelectedWorkflows.
	RestrictedToWorkflows *bool
	// SelectedWorkflows are the workflows the group runs where it is
	// restricted, each "owner/repo/path@ref".
	SelectedWorkflows *[]string
	// NetworkConfigurationID is the group's hosted compute network
	// configuration; an empty string clears it.
	NetworkConfigurationID *string
	// Name is the group's name after the change, sent on every change
	// because GitHub's update requires it: the name read, to keep it. Empty
	// is refused [forgeapi.CodeRequestInvalid] before any request.
	Name string
}

// body is ch as the update route's body.
func (ch *RunnerGroupChange) body() (map[string]any, error) {
	switch {
	case ch == nil:
		return nil, seam.Invalid(seam.Say("the call names no change"))
	case ch.Name == "":
		return nil, seam.Invalid(seam.Say("the change names no group name, which every update sends"))
	}
	body := map[string]any{"name": ch.Name}
	if ch.Visibility != nil {
		if ch.Visibility.String() == nameUnknown {
			return nil, seam.Invalid(seam.Say("the change names no visibility GitHub takes"))
		}
		body["visibility"] = ch.Visibility.String()
	}
	if ch.AllowsPublicRepos != nil {
		body["allows_public_repositories"] = *ch.AllowsPublicRepos
	}
	if ch.RestrictedToWorkflows != nil {
		body["restricted_to_workflows"] = *ch.RestrictedToWorkflows
	}
	if ch.SelectedWorkflows != nil {
		body["selected_workflows"] = orEmpty(*ch.SelectedWorkflows)
	}
	if ch.NetworkConfigurationID != nil {
		// The route takes null to clear the configuration.
		var network any
		if *ch.NetworkConfigurationID != "" {
			network = *ch.NetworkConfigurationID
		}
		body["network_configuration_id"] = network
	}
	return body, nil
}

// orEmpty is s, or an empty slice where s is nil, which JSON sends as []
// rather than null.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// ids is each of n as positive, or the refusal of one that is not.
func ids(n []int64) ([]int64, error) {
	for _, v := range n {
		if _, err := seam.ID(v); err != nil {
			return nil, err
		}
	}
	return orEmpty(n), nil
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
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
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

// ReadRunnerGroup is runner group id of organization org.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/runner-groups/{runner_group_id}; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ReadRunnerGroup  GitHub core, estimate 1, 1 point
func ReadRunnerGroup(ctx context.Context, c *forgeapi.Client, org string, id int64) (_ RunnerGroup, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupCall(org, id)
	if err != nil {
		return RunnerGroup{}, err
	}
	return groupExchange(c, call, func(x *seam.Conn, call *seam.Call, w *wireGroup) error {
		_, err := x.Read(ctx, opReadRunnerGroup, call, w)
		return err
	})
}

// CreateRunnerGroup creates g in organization org and answers the group
// GitHub created. RepoIDs, RunnerIDs and SelectedWorkflows are sent as []
// where empty.
//
// Per forge:
//
//	GitHub   POST /orgs/{org}/actions/runner-groups; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.CreateRunnerGroup  GitHub core, estimate 1, 5 points
func CreateRunnerGroup(ctx context.Context, c *forgeapi.Client, org string, g *NewRunnerGroup) (_ RunnerGroup, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgCall(org)
	if err != nil {
		return RunnerGroup{}, err
	}
	switch {
	case g == nil:
		return RunnerGroup{}, seam.Invalid(seam.Say("the call names no group"))
	case g.Name == "":
		return RunnerGroup{}, seam.Invalid(seam.Say("the group names no name"))
	case g.Visibility.String() == nameUnknown:
		return RunnerGroup{}, seam.Invalid(seam.Say("the group names no visibility GitHub takes"))
	}
	repos, err := ids(g.RepoIDs)
	if err != nil {
		return RunnerGroup{}, err
	}
	runners, err := ids(g.RunnerIDs)
	if err != nil {
		return RunnerGroup{}, err
	}
	call.Body = wireNewGroup{
		Name: g.Name, Visibility: g.Visibility.String(), NetworkConfigurationID: g.NetworkConfigurationID,
		RepoIDs: repos, RunnerIDs: runners, SelectedWorkflows: orEmpty(g.SelectedWorkflows),
		AllowsPublicRepos: g.AllowsPublicRepos, RestrictedToWorkflows: g.RestrictedToWorkflows,
	}
	return groupExchange(c, call, func(x *seam.Conn, call *seam.Call, w *wireGroup) error {
		_, err := x.Write(ctx, opCreateRunnerGroup, call, w)
		return err
	})
}

// UpdateRunnerGroup changes runner group id of organization org by ch and
// answers the group as GitHub sends it back.
//
// Per forge:
//
//	GitHub   PATCH /orgs/{org}/actions/runner-groups/{runner_group_id}, the group's name sent on every change; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.UpdateRunnerGroup  GitHub core, estimate 1, 5 points
func UpdateRunnerGroup(ctx context.Context, c *forgeapi.Client, org string, id int64, ch *RunnerGroupChange) (_ RunnerGroup, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupCall(org, id)
	if err != nil {
		return RunnerGroup{}, err
	}
	if call.Body, err = ch.body(); err != nil {
		return RunnerGroup{}, err
	}
	return groupExchange(c, call, func(x *seam.Conn, call *seam.Call, w *wireGroup) error {
		_, err := x.Write(ctx, opUpdateRunnerGroup, call, w)
		return err
	})
}

// groupExchange sends call through send and answers the group GitHub
// sends.
func groupExchange(c *forgeapi.Client, call *seam.Call, send func(*seam.Conn, *seam.Call, *wireGroup) error) (RunnerGroup, error) {
	x := seam.Of(c)
	var w wireGroup
	if err := send(x, call, &w); err != nil {
		return RunnerGroup{}, err
	}
	return runnerGroup(x, &w), nil
}

// DeleteRunnerGroup deletes runner group id of organization org; its
// runners move to the default group. A group GitHub answers 404 for is
// already deleted, which answers nil.
//
// Per forge:
//
//	GitHub   DELETE /orgs/{org}/actions/runner-groups/{runner_group_id}, a 404 read as already deleted; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.DeleteRunnerGroup  GitHub core, estimate 1, 5 points
func DeleteRunnerGroup(ctx context.Context, c *forgeapi.Client, org string, id int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupCall(org, id)
	if err != nil {
		return err
	}
	call.Answers = []int{http.StatusNotFound}
	_, err = x.Write(ctx, opDeleteRunnerGroup, call, nil)
	return err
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
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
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

// SetRunnerGroupRepos makes repoIDs the whole set of repositories that may
// use runner group id of organization org, an empty repoIDs none.
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/repositories, the whole set of repository ids; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetRunnerGroupRepos  GitHub core, estimate 1, 5 points
func SetRunnerGroupRepos(ctx context.Context, c *forgeapi.Client, org string, id int64, repoIDs []int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := idSetCall(org, id, "selected_repository_ids", repoIDs)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opSetRunnerGroupRepos, call, nil)
	return err
}

// idSetCall is the whole-set write on group n of org sending set under key.
func idSetCall(org string, n int64, key string, set []int64) (*seam.Call, error) {
	call, err := groupCall(org, n)
	if err != nil {
		return nil, err
	}
	held, err := ids(set)
	if err != nil {
		return nil, err
	}
	call.Body = map[string][]int64{key: held}
	return call, nil
}

// ListRunnerGroupRunners is one page of the runners runner group id of
// organization org holds. [forgeapi.WithPageBound] and [forgeapi.WithAfter]
// page it, and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/runner-groups/{runner_group_id}/runners; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListRunnerGroupRunners  GitHub core, estimate 1, 1 point
func ListRunnerGroupRunners(ctx context.Context, c *forgeapi.Client, org string, id int64, opts ...forgeapi.ListOption) (_ forgeapi.Page[Runner], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupCall(org, id)
	if err != nil {
		return forgeapi.Page[Runner]{}, err
	}
	return seam.List(ctx, x, opListRunnerGroupRunners, call, opts, runnerRows(x))
}

// SetRunnerGroupRunners makes runnerIDs the whole set of runners runner
// group id of organization org holds; a runner it held that runnerIDs does
// not name moves to the default group.
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/runners, the whole set of runner ids; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetRunnerGroupRunners  GitHub core, estimate 1, 5 points
func SetRunnerGroupRunners(ctx context.Context, c *forgeapi.Client, org string, id int64, runnerIDs []int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := idSetCall(org, id, "runners", runnerIDs)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opSetRunnerGroupRunners, call, nil)
	return err
}

// GroupRunner names one runner of one runner group.
type GroupRunner struct {
	// Group is the runner group's id.
	Group int64
	// Runner is the runner's id.
	Runner int64
}

// AddRunnerGroupRunner moves runner r.Runner of organization org into
// runner group r.Group.
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/runners/{runner_id}; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.AddRunnerGroupRunner  GitHub core, estimate 1, 5 points
func AddRunnerGroupRunner(ctx context.Context, c *forgeapi.Client, org string, r GroupRunner) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupRunnerCall(org, r)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opAddRunnerGroupRunner, call, nil)
	return err
}

// RemoveRunnerGroupRunner moves runner r.Runner of organization org out of
// runner group r.Group, into the default group.
//
// Per forge:
//
//	GitHub   DELETE /orgs/{org}/actions/runner-groups/{runner_group_id}/runners/{runner_id}; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.RemoveRunnerGroupRunner  GitHub core, estimate 1, 5 points
func RemoveRunnerGroupRunner(ctx context.Context, c *forgeapi.Client, org string, r GroupRunner) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := groupRunnerCall(org, r)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opRemoveRunnerGroupRunner, call, nil)
	return err
}

// groupRunnerCall is the call naming runner r.Runner in group r.Group of
// org.
func groupRunnerCall(org string, r GroupRunner) (*seam.Call, error) {
	member, err := seam.ID(r.Runner)
	if err != nil {
		return nil, err
	}
	return groupCall(org, r.Group, member)
}
