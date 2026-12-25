package actions

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// VariableScope is where a variable is set: a repository, an organization
// or a repository's environment. The zero VariableScope names none; it, a
// nil one and a scope whose repository reference its constructor refused
// are refused before any request, the zero and nil ones
// [forgeapi.CodeRequestInvalid].
type VariableScope struct {
	err      error
	variant  string
	segments []string
	names    []int
}

// RepoVariables is repository repo's variables.
func RepoVariables(repo forgeapi.RepoRef) VariableScope {
	segments, err := seam.RepoSegments(repo)
	return VariableScope{variant: variantRepo, segments: segments, err: err}
}

// OrgVariables is organization org's variables, each visible to the
// repositories its [Visibility] names.
func OrgVariables(org string) VariableScope {
	return VariableScope{variant: variantOrg, segments: []string{org}}
}

// EnvVariables is the variables of environment env of repository repo, the
// name sent percent-escaped, as GitHub's routes take it. Before any
// request, an empty name is refused [forgeapi.CodeRequestInvalid], and one
// over 512 bytes, not UTF-8, or holding a control character, a "\", an empty,
// "." or ".." component or a "%" before two hex digits
// [forgeapi.CodeRepoRefInvalid].
func EnvVariables(repo forgeapi.RepoRef, env string) VariableScope {
	segments, err := seam.RepoSegments(repo)
	return VariableScope{variant: variantEnv, segments: append(segments, env), names: []int{len(segments)}, err: err}
}

// variantEnv is an environment's variable variant.
const variantEnv = "env"

// call is the variant s takes and its route segments, then rest, or the
// refusal of a scope or a variable name naming nothing.
func (s *VariableScope) call(rest ...string) (*seam.Call, error) {
	switch {
	case s == nil:
		return nil, seam.Invalid(seam.Say("the call names no scope"))
	case s.err != nil:
		return nil, s.err
	case s.variant == "" || slices.Contains(s.segments, ""):
		return nil, seam.Invalid(seam.Say("the scope names no repository, organization or environment"))
	case slices.Contains(rest, ""):
		return nil, seam.Invalid(seam.Say("the call names no variable"))
	}
	return &seam.Call{Variant: s.variant, Segments: append(slices.Clone(s.segments), rest...), Names: s.names}, nil
}

// createRow is the row that creates a variable in the scope variant names.
func createRow(variant string) string {
	switch variant {
	case variantOrg:
		return "POST /orgs/{org}/actions/variables"
	case variantEnv:
		return "POST /repos/{owner}/{repo}/environments/{environment_name}/variables"
	}
	return "POST /repos/{owner}/{repo}/actions/variables"
}

// Variable is one Actions variable. Its value is plain text by GitHub's
// design, never a secret.
type Variable struct {
	// CreatedAt is when the variable was created.
	CreatedAt time.Time
	// UpdatedAt is when the variable last changed.
	UpdatedAt time.Time
	// Name is the variable's name, as GitHub spells it, upper case.
	Name string
	// Value is the variable's value.
	Value string
	// Visibility is which repositories of the organization see an
	// organization's variable; [VisibilityUnknown] on a repository's or an
	// environment's, which has none.
	Visibility Visibility
}

type (
	wireVariable struct {
		CreatedAt  time.Time `json:"created_at"`
		UpdatedAt  time.Time `json:"updated_at"`
		Name       string    `json:"name"`
		Value      string    `json:"value"`
		Visibility string    `json:"visibility"`
	}
	wireVariables struct {
		Variables  []wireVariable `json:"variables"`
		TotalCount int            `json:"total_count"`
	}
)

func variable(x *seam.Conn, w *wireVariable) Variable {
	return Variable{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, Name: w.Name, Value: w.Value,
		Visibility: visibility(x, seam.Say("organization variable visibility (rest)"), w.Visibility),
	}
}

// ListVariables is one page of scope s's variables, at most 30 a page,
// GitHub's largest for these lists. [forgeapi.WithPageBound] and
// [forgeapi.WithAfter] page it, and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/variables, GET /orgs/{org}/actions/variables or GET /repos/{owner}/{repo}/environments/{environment_name}/variables, 30-row pages; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListVariables:repo  GitHub core, estimate 1, 1 point (a RepoVariables scope)
//	actions.ListVariables:org  GitHub core, estimate 1, 1 point (an OrgVariables scope)
//	actions.ListVariables:env  GitHub core, estimate 1, 1 point (an EnvVariables scope)
func ListVariables(ctx context.Context, c *forgeapi.Client, s *VariableScope, opts ...forgeapi.ListOption) (_ forgeapi.Page[Variable], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := s.call()
	if err != nil {
		return forgeapi.Page[Variable]{}, err
	}
	return seam.List(ctx, x, opListVariables, call, opts, func(_ seam.Answer, w *wireVariables) (seam.Rows[Variable], error) {
		rows := make([]Variable, 0, len(w.Variables))
		for i := range w.Variables {
			rows = append(rows, variable(x, &w.Variables[i]))
		}
		return seam.Rows[Variable]{Items: rows, Answered: len(w.Variables), Total: &w.TotalCount}, nil
	})
}

// ReadVariable is variable name of scope s, found false with a nil error
// where GitHub answers 404, its answer for a variable that is not set.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/variables/{name}, GET /orgs/{org}/actions/variables/{name} or GET /repos/{owner}/{repo}/environments/{environment_name}/variables/{name}, a 404 read as no such variable; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ReadVariable:repo  GitHub core, estimate 1, 1 point (a RepoVariables scope)
//	actions.ReadVariable:org  GitHub core, estimate 1, 1 point (an OrgVariables scope)
//	actions.ReadVariable:env  GitHub core, estimate 1, 1 point (an EnvVariables scope)
func ReadVariable(ctx context.Context, c *forgeapi.Client, s *VariableScope, name string) (v Variable, found bool, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := s.call(name)
	if err != nil {
		return Variable{}, false, err
	}
	call.Answers = []int{http.StatusNotFound}
	var w wireVariable
	a, err := x.Read(ctx, opReadVariable, call, &w)
	if err != nil || a.Status == http.StatusNotFound {
		return Variable{}, false, err
	}
	return variable(x, &w), true, nil
}

// VariableValue is the whole variable [SetVariable] sets; a nil one is
// refused [forgeapi.CodeRequestInvalid] before any request.
type VariableValue struct {
	// Name is the variable's name; empty is refused
	// [forgeapi.CodeRequestInvalid] before any request.
	Name string
	// Value is the variable's value.
	Value string
	// RepoIDs are the repositories a [VisibilitySelected] organization
	// variable is visible to, sent as the whole set; naming any for
	// another visibility is refused [forgeapi.CodeRequestInvalid] before
	// any request.
	RepoIDs []int64
	// Visibility is an organization variable's visibility, which every set
	// sends, so [VisibilityUnknown] and a value no member holds are refused
	// there; on a repository's or an environment's variable, any but
	// [VisibilityUnknown] is refused. Each refusal is
	// [forgeapi.CodeRequestInvalid] before any request.
	Visibility Visibility
}

// body is v as the body of a write in the scope variant names.
func (v *VariableValue) body(variant string) (map[string]any, error) {
	switch {
	case v == nil:
		return nil, seam.Invalid(seam.Say("the call names no variable value"))
	case v.Name == "":
		return nil, seam.Invalid(seam.Say("the variable names no name"))
	}
	body := map[string]any{"name": v.Name, "value": v.Value}
	switch {
	case variant != variantOrg && (v.Visibility != VisibilityUnknown || len(v.RepoIDs) > 0):
		return nil, seam.Invalid(seam.Say("only an organization's variable takes a visibility or repositories"))
	case variant != variantOrg:
		return body, nil
	case v.Visibility.String() == nameUnknown:
		return nil, seam.Invalid(seam.Say("the variable names no visibility GitHub takes"))
	case v.Visibility != VisibilitySelected && len(v.RepoIDs) > 0:
		return nil, seam.Invalid(seam.Say("only a selected visibility takes repositories"))
	}
	body["visibility"] = v.Visibility.String()
	if v.Visibility == VisibilitySelected {
		held, err := ids(v.RepoIDs)
		if err != nil {
			return nil, err
		}
		body["selected_repository_ids"] = held
	}
	return body, nil
}

// SetVariable sets variable v in scope s whole, creating it where it is not
// set: one PATCH, and on its 404 one POST. A POST GitHub refuses 409, the
// variable created between the two, is not resent: it answers
// [forgeapi.KindConflict], and the caller reads back.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/actions/variables/{name}, PATCH /orgs/{org}/actions/variables/{name} or PATCH /repos/{owner}/{repo}/environments/{environment_name}/variables/{name} with the whole variable; on its 404, one POST to the scope's variables route, which creates it; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetVariable:repo  GitHub core, estimate 1, 5 points (a RepoVariables scope)
//	actions.SetVariable:org  GitHub core, estimate 1, 5 points (an OrgVariables scope)
//	actions.SetVariable:env  GitHub core, estimate 1, 5 points (an EnvVariables scope)
func SetVariable(ctx context.Context, c *forgeapi.Client, s *VariableScope, v *VariableValue) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	create, err := s.call()
	if err != nil {
		return err
	}
	body, err := v.body(create.Variant)
	if err != nil {
		return err
	}
	update, err := s.call(v.Name)
	if err != nil {
		return err
	}
	update.Body, update.Answers = body, []int{http.StatusNotFound}
	a, err := x.Write(ctx, opSetVariable, update, nil)
	if err != nil || a.Status != http.StatusNotFound {
		return err
	}
	create.Row, create.Body = createRow(create.Variant), body
	_, err = x.Write(ctx, opSetVariable, create, nil)
	return err
}

// DeleteVariable deletes variable name of scope s. A variable GitHub
// answers 404 for is already deleted, which answers nil.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/actions/variables/{name}, DELETE /orgs/{org}/actions/variables/{name} or DELETE /repos/{owner}/{repo}/environments/{environment_name}/variables/{name}, a 404 read as already deleted; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.DeleteVariable:repo  GitHub core, estimate 1, 5 points (a RepoVariables scope)
//	actions.DeleteVariable:org  GitHub core, estimate 1, 5 points (an OrgVariables scope)
//	actions.DeleteVariable:env  GitHub core, estimate 1, 5 points (an EnvVariables scope)
func DeleteVariable(ctx context.Context, c *forgeapi.Client, s *VariableScope, name string) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := s.call(name)
	if err != nil {
		return err
	}
	call.Answers = []int{http.StatusNotFound}
	_, err = x.Write(ctx, opDeleteVariable, call, nil)
	return err
}

// orgVariableCall is the call naming variable name of organization scope
// s, or the refusal of another scope, whose variables have no repositories.
func orgVariableCall(s *VariableScope, name string) (*seam.Call, error) {
	call, err := s.call(name)
	if err != nil {
		return nil, err
	}
	if s.variant != variantOrg {
		return nil, seam.Invalid(seam.Say("only an organization's variable is visible to repositories it names"))
	}
	call.Variant = ""
	return call, nil
}

// ListVariableRepos is one page of the repositories variable name of
// organization scope s ([OrgVariables]) is visible to, a [VisibilitySelected] variable's; GitHub
// answers 409 for another visibility, [forgeapi.KindConflict].
// [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it, and
// [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/variables/{name}/repositories; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListVariableRepos  GitHub core, estimate 1, 1 point
func ListVariableRepos(ctx context.Context, c *forgeapi.Client, s *VariableScope, name string, opts ...forgeapi.ListOption) (_ forgeapi.Page[forgeapi.Repository], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgVariableCall(s, name)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	return seam.List(ctx, x, opListVariableRepos, call, opts, repoRows(x))
}

// SetVariableRepos makes repoIDs the whole set of repositories variable
// name of organization scope s ([OrgVariables]) is visible to, an empty repoIDs none; GitHub
// answers 409 for a variable whose visibility is not selected,
// [forgeapi.KindConflict].
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/variables/{name}/repositories, the whole set of repository ids; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetVariableRepos  GitHub core, estimate 1, 5 points
func SetVariableRepos(ctx context.Context, c *forgeapi.Client, s *VariableScope, name string, repoIDs []int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgVariableCall(s, name)
	if err != nil {
		return err
	}
	held, err := ids(repoIDs)
	if err != nil {
		return err
	}
	call.Body = map[string][]int64{"selected_repository_ids": held}
	_, err = x.Write(ctx, opSetVariableRepos, call, nil)
	return err
}
