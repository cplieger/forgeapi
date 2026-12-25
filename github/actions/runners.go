package actions

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// LabelKind is who set a runner's label.
type LabelKind int

// The LabelKind members, the label type enumeration of GitHub's runner
// label
// (https://docs.github.com/en/rest/actions/self-hosted-runners#list-labels-for-a-self-hosted-runner-for-a-repository).
const (
	// LabelUnknown is the zero value: GitHub sent no type, or one outside
	// this table, which is counted and logged.
	LabelUnknown LabelKind = iota
	// LabelReadOnly is a label GitHub applied when the runner was
	// configured, which no label write changes.
	LabelReadOnly
	// LabelCustom is a label a person added.
	LabelCustom
)

// String returns the member's spelling: "unknown", "read-only" or
// "custom".
func (k LabelKind) String() string {
	switch k {
	case LabelReadOnly:
		return "read-only"
	case LabelCustom:
		return "custom"
	case LabelUnknown:
	}
	return nameUnknown
}

var _ fmt.Stringer = LabelKind(0)

// Label is one label of a runner.
type Label struct {
	// Name is the label's name.
	Name string
	// ID is the label's id, 0 where GitHub sends none.
	ID int64
	// Kind is who set the label.
	Kind LabelKind
}

// Runner is one self-hosted runner.
type Runner struct {
	// Name is the runner's name.
	Name string
	// OS is the runner's operating system as GitHub spells it, "linux".
	OS string
	// Version is the runner application's version, empty where GitHub
	// sends none.
	Version string
	// Status is GitHub's status of the runner, an open string GitHub
	// enumerates no members of beyond "online"; compare it yourself.
	Status string
	// Labels are the runner's labels.
	Labels []Label
	// ID is the runner's id.
	ID int64
	// GroupID is the id of the runner's group, 0 where GitHub sends none.
	GroupID int64
	// Online is whether Status is "online".
	Online bool
	// Busy is whether the runner is running a job.
	Busy bool
	// Ephemeral is whether the runner takes one job and is then removed.
	Ephemeral bool
}

// The runner wire shapes.
type (
	wireRunner struct {
		Name      string      `json:"name"`
		OS        string      `json:"os"`
		Status    string      `json:"status"`
		Version   string      `json:"version"`
		Labels    []wireLabel `json:"labels"`
		ID        int64       `json:"id"`
		GroupID   int64       `json:"runner_group_id"`
		Busy      bool        `json:"busy"`
		Ephemeral bool        `json:"ephemeral"`
	}
	wireLabel struct {
		Name string `json:"name"`
		Type string `json:"type"`
		ID   int64  `json:"id"`
	}
	wireRunners struct {
		Runners    []wireRunner `json:"runners"`
		TotalCount int          `json:"total_count"`
	}
	wireLabels struct {
		Labels []wireLabel `json:"labels"`
	}
)

// online is the one runner status GitHub's schema names
// (https://docs.github.com/en/rest/actions/self-hosted-runners#get-a-self-hosted-runner-for-a-repository).
const online = "online"

func runner(x *seam.Conn, w *wireRunner) Runner {
	return Runner{
		Name: w.Name, OS: w.OS, Version: w.Version, Status: w.Status, Labels: labels(x, w.Labels),
		ID: w.ID, GroupID: w.GroupID, Online: w.Status == online, Busy: w.Busy, Ephemeral: w.Ephemeral,
	}
}

func labels(x *seam.Conn, w []wireLabel) []Label {
	out := make([]Label, 0, len(w))
	for _, l := range w {
		kind := LabelUnknown
		switch member(l.Type) {
		case "read-only":
			kind = LabelReadOnly
		case "custom":
			kind = LabelCustom
		case "":
		default:
			x.Unmapped(seam.Say("runner label type (rest)"), l.Type)
		}
		out = append(out, Label{Name: l.Name, ID: l.ID, Kind: kind})
	}
	return out
}

// ReadRunner is runner id of scope s. A runner GitHub answers 404 for is
// told apart by one read of the scope's runner list: where the list answers,
// the runner is gone, [forgeapi.KindNotFound] with [forgeapi.CodeGone];
// where it answers 404 too, the token cannot see the scope,
// [forgeapi.CodeScopeNotVisible].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runners/{runner_id} or GET /orgs/{org}/actions/runners/{runner_id}; on its 404, one read of the scope's runner list, GET {scope}/actions/runners?per_page=1, which tells a removed runner from a scope the token cannot see; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ReadRunner:repo  GitHub core, estimate 1, 1 point (a RepoScope)
//	actions.ReadRunner:org  GitHub core, estimate 1, 1 point (an OrgScope)
func ReadRunner(ctx context.Context, c *forgeapi.Client, s Scope, id int64) (_ Runner, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runnerCall(s, id)
	if err != nil {
		return Runner{}, err
	}
	call.Answers = []int{http.StatusNotFound}
	var w wireRunner
	a, err := x.Read(ctx, opReadRunner, call, &w)
	switch {
	case err != nil:
		return Runner{}, err
	case a.Status != http.StatusNotFound:
		return runner(x, &w), nil
	}
	probe := &seam.Call{
		Variant: call.Variant, Row: "GET " + scopeRoute(call.Variant) + "/actions/runners",
		Segments: call.Segments[:len(call.Segments)-1], Query: url.Values{"per_page": {"1"}},
		Answers: []int{http.StatusNotFound},
	}
	var list wireRunners
	if a, err = x.Read(ctx, opReadRunner, probe, &list); err != nil {
		return Runner{}, err
	}
	if a.Status == http.StatusNotFound {
		return Runner{}, a.Refuse(forgeapi.CodeScopeNotVisible, seam.Say("neither the runner nor its scope's runner list is visible to this token"))
	}
	return Runner{}, a.Refuse(forgeapi.CodeGone, seam.Say("the scope lists runners and holds no runner by this id"))
}

// scopeRoute is the route prefix of the scope variant names.
func scopeRoute(variant string) string {
	if variant == variantOrg {
		return "/orgs/{org}"
	}
	return "/repos/{owner}/{repo}"
}

// runnerCall is the call naming runner n of scope s.
func runnerCall(s Scope, n int64) (*seam.Call, error) {
	runnerID, err := seam.ID(n)
	if err != nil {
		return nil, err
	}
	return s.call(runnerID)
}

// ListRunners is one page of scope s's runners. [forgeapi.WithPageBound]
// and [forgeapi.WithAfter] page it, and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runners or GET /orgs/{org}/actions/runners; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListRunners:repo  GitHub core, estimate 1, 1 point (a RepoScope)
//	actions.ListRunners:org  GitHub core, estimate 1, 1 point (an OrgScope)
func ListRunners(ctx context.Context, c *forgeapi.Client, s Scope, opts ...forgeapi.ListOption) (_ forgeapi.Page[Runner], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := s.call()
	if err != nil {
		return forgeapi.Page[Runner]{}, err
	}
	return seam.List(ctx, x, opListRunners, call, opts, runnerRows(x))
}

// runnerRows decodes a runner list page.
func runnerRows(x *seam.Conn) func(seam.Answer, *wireRunners) (seam.Rows[Runner], error) {
	return func(_ seam.Answer, w *wireRunners) (seam.Rows[Runner], error) {
		rows := make([]Runner, 0, len(w.Runners))
		for i := range w.Runners {
			rows = append(rows, runner(x, &w.Runners[i]))
		}
		return seam.Rows[Runner]{Items: rows, Answered: len(w.Runners), Total: &w.TotalCount}, nil
	}
}

// DeleteRunner removes runner id from scope s. A runner GitHub answers 404
// for is already removed, which answers nil.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/actions/runners/{runner_id} or DELETE /orgs/{org}/actions/runners/{runner_id}, a 404 read as already removed; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.DeleteRunner:repo  GitHub core, estimate 1, 5 points (a RepoScope)
//	actions.DeleteRunner:org  GitHub core, estimate 1, 5 points (an OrgScope)
func DeleteRunner(ctx context.Context, c *forgeapi.Client, s Scope, id int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runnerCall(s, id)
	if err != nil {
		return err
	}
	call.Answers = []int{http.StatusNotFound}
	_, err = x.Write(ctx, opDeleteRunner, call, nil)
	return err
}

// AddRunnerLabels adds the custom labels names to runner id of scope s and
// answers the runner's labels as GitHub sends them back. No name is refused
// [forgeapi.CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/runners/{runner_id}/labels or POST /orgs/{org}/actions/runners/{runner_id}/labels; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.AddRunnerLabels:repo  GitHub core, estimate 1, 5 points (a RepoScope)
//	actions.AddRunnerLabels:org  GitHub core, estimate 1, 5 points (an OrgScope)
func AddRunnerLabels(ctx context.Context, c *forgeapi.Client, s Scope, id int64, names []string) (_ []Label, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if len(names) == 0 {
		return nil, seam.Invalid(seam.Say("name at least one label to add"))
	}
	return labelWrite(c, s, id, names, func(x *seam.Conn, call *seam.Call, w *wireLabels) error {
		_, err := x.Write(ctx, opAddRunnerLabels, call, w)
		return err
	})
}

// SetRunnerLabels replaces runner id's custom labels in scope s with names,
// an empty names removing every custom label, and answers the runner's
// labels as GitHub sends them back.
//
// Per forge:
//
//	GitHub   PUT /repos/{owner}/{repo}/actions/runners/{runner_id}/labels or PUT /orgs/{org}/actions/runners/{runner_id}/labels; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetRunnerLabels:repo  GitHub core, estimate 1, 5 points (a RepoScope)
//	actions.SetRunnerLabels:org  GitHub core, estimate 1, 5 points (an OrgScope)
func SetRunnerLabels(ctx context.Context, c *forgeapi.Client, s Scope, id int64, names []string) (_ []Label, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if names == nil {
		names = []string{}
	}
	return labelWrite(c, s, id, names, func(x *seam.Conn, call *seam.Call, w *wireLabels) error {
		_, err := x.Write(ctx, opSetRunnerLabels, call, w)
		return err
	})
}

// RemoveCustomRunnerLabels removes every custom label of runner id of scope
// s and answers the labels left, its read-only ones.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/actions/runners/{runner_id}/labels or DELETE /orgs/{org}/actions/runners/{runner_id}/labels; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.RemoveCustomRunnerLabels:repo  GitHub core, estimate 1, 5 points (a RepoScope)
//	actions.RemoveCustomRunnerLabels:org  GitHub core, estimate 1, 5 points (an OrgScope)
func RemoveCustomRunnerLabels(ctx context.Context, c *forgeapi.Client, s Scope, id int64) (_ []Label, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	return labelWrite(c, s, id, nil, func(x *seam.Conn, call *seam.Call, w *wireLabels) error {
		_, err := x.Write(ctx, opRemoveCustomRunnerLabels, call, w)
		return err
	})
}

// RemoveRunnerLabel removes custom label name from runner id of scope s and
// answers the labels left.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/actions/runners/{runner_id}/labels/{name} or DELETE /orgs/{org}/actions/runners/{runner_id}/labels/{name}; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.RemoveRunnerLabel:repo  GitHub core, estimate 1, 5 points (a RepoScope)
//	actions.RemoveRunnerLabel:org  GitHub core, estimate 1, 5 points (an OrgScope)
func RemoveRunnerLabel(ctx context.Context, c *forgeapi.Client, s Scope, id int64, name string) (_ []Label, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runnerCall(s, id)
	if err != nil {
		return nil, err
	}
	call.Segments = append(call.Segments, name)
	var w wireLabels
	if _, err := x.Write(ctx, opRemoveRunnerLabel, call, &w); err != nil {
		return nil, err
	}
	return labels(x, w.Labels), nil
}

// labelWrite sends a label write on runner id of scope s through write,
// with names as its labels body where names is not nil, and answers the
// labels GitHub sends back.
func labelWrite(c *forgeapi.Client, s Scope, id int64, names []string, write func(*seam.Conn, *seam.Call, *wireLabels) error) ([]Label, error) {
	call, err := runnerCall(s, id)
	if err != nil {
		return nil, err
	}
	if names != nil {
		call.Body = map[string][]string{"labels": names}
	}
	x := seam.Of(c)
	var w wireLabels
	if err := write(x, call, &w); err != nil {
		return nil, err
	}
	return labels(x, w.Labels), nil
}
