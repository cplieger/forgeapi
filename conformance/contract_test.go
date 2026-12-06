package conformance

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// check is one field of one operation's normalized answer. want is the contract's
// value, the SAME on all four products; none is the value on a product whose table
// row says it cannot supply it (the type's zero unless the row names another), and
// noneBy carries it where two products name two different ones. nonZero relaxes
// want to "populated at all", only where the contract fixes that a value arrives
// but not its spelling.
type check struct {
	got     any
	want    any
	none    any
	noneBy  map[spec.Product]any
	path    string
	nonZero bool
}

// eq asserts the contract's value.
func eq(path string, got, want any) check {
	return check{path: path, got: got, want: want, none: zeroLike(want)}
}

// absent asserts the contract's value, naming the value a product that cannot
// supply the field answers instead where that value is not the type's zero.
func absent(path string, got, want, none any) check {
	return check{path: path, got: got, want: want, none: none}
}

// absentBy is absent with one none value per product, for a field two products
// cannot supply for two different reasons and with two different answers.
func absentBy(path string, got, want, none any, by map[spec.Product]any) check {
	return check{path: path, got: got, want: want, none: none, noneBy: by}
}

// present asserts only that the field is populated, for a field whose arrival the
// design fixes and whose normalized spelling it does not.
func present(path string, got, none any) check {
	return check{path: path, got: got, want: nil, none: none, nonZero: true}
}

// operation is how the suite drives one published operation and what it must
// answer. The method spelling is the table's own, which is what joins the two.
type operation struct {
	invoke func(ctx context.Context, c any, s subject) (any, error)
	expect func(p spec.Product, got any) []check
	items  func(got any) int
	// zero is the operation's answer type at its zero value, which is what lets
	// the departure-coverage gate read the declared field paths even on a tree
	// whose operations panic.
	zero any
	// errorArms are the table fields naming what the operation answers under an
	// option, after an earlier answer on the connection or on an older release,
	// or what a write does beyond its answer, rather than a field of its default
	// answer. A dedicated test asserts each one, and the departure-coverage gate
	// reads them beside the fields expect declares.
	errorArms []string
	// names is how many label names the case's call names, which a per-name
	// price counts.
	names int
	// rowArms are row fields the recorded fixture was trimmed of, asserted by a
	// dedicated test over the fixture's own row carrying the key the product's
	// published shape names.
	rowArms  []string
	method   string
	prelude  string
	mutation bool
}

// The table's fields for what the connection's capabilities answer about the re-run
// verb: before Forgejo 17, and the scope a re-run takes.
const (
	capsBefore17    = "Caps[rerun_checks], before 17"
	rerunScopeField = "RerunScope"
)

// ownerUnresolved is the table's field for what a cross-repository list answers
// when the instance does not resolve the owner it was scoped to.
const ownerUnresolved = "error, owner unresolved"

// scopeInsufficient is the table's field for what an operation answers when the
// instance authenticated the credential and refused it for a permission or scope it
// lacks.
const scopeInsufficient = "error, scope insufficient"

// afterScopeRefusal is the table's field for what the merge-state grant answers
// once a request on the connection was refused for a permission the credential
// lacks.
const afterScopeRefusal = "Caps[read_merge_state], after a scope refusal"

// The table's fields for what a list answers under an option its default case does
// not pass, or on an older release than the recorded one: the run listing's walk under
// a since bound and its rows' times before v28, a repository listing row's clone URL
// and push affordance under an owner scope, and the cross-repository lists' rows from
// archived repositories.
const (
	nextUnderSince       = "Next, under a since bound"
	createdBeforeV28     = "Items[].CreatedAt, before v28"
	updatedBeforeV28     = "Items[].UpdatedAt, before v28"
	runStartedAt         = "Items[].StartedAt"
	cloneUnderOwner      = "Items[].CloneURL, under an owner scope"
	canPushUnderGroup    = "Items[].Affordances.CanPush, under a group owner scope"
	archivedRows         = "Items[], from an archived repository"
	archivedRowsForOwner = "Items[], from an archived repository under an owner scope"
)

// productOf is the product each column's connection names.
var productOf = map[spec.Product]forgeapi.Product{
	spec.GitHub: forgeapi.ProductGitHub, spec.GitLab: forgeapi.ProductGitLab,
	spec.Gitea: forgeapi.ProductGitea, spec.Forgejo: forgeapi.ProductForgejo,
}

// roleAbsent is what an operation answers when the client does not implement the
// role that declares it. The roles are the INTERSECTION, so a family that cannot
// serve one does not implement it, and the negative half cannot be a compile-time
// assertion: the assertion that would state it is the one that fails the build.
func roleAbsent(role string) error {
	return fmt.Errorf("the client does not implement the %s role", role)
}

// first returns a slice's first element, the zero value where there is none, which
// is what lets a row-level path be checked on a product whose answer carries no row
// at all.
func first[T any](s []T) T {
	var zero T
	if len(s) == 0 {
		return zero
	}
	return s[0]
}

// operations is the suite's contract: one entry per published operation, in the
// order the roles declare them. Every want derives from the normalized contract and
// is single valued across the products. A field holding the forge's own text is
// checked against the fixture's value, the same string on every product; a field
// the table marks unmeasured on a product is skipped there by the driver, with the
// reason; and a field no normalized value is fixed for is named in the record.
var operations = []operation{
	{
		method:    "Identity.Whoami",
		zero:      forgeapi.Account{},
		errorArms: []string{scopeInsufficient},
		invoke: func(ctx context.Context, c any, s subject) (any, error) {
			r, ok := c.(forgeapi.Identity)
			if !ok {
				return nil, roleAbsent("Identity")
			}
			return r.Whoami(ctx)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Account)
			return []check{
				eq("Login", g.Login, author),
				eq("Name", g.Name, accountName),
				eq("Email", g.Email, accountEmail),
				eq("WebURL", g.WebURL, accountWeb),
				eq("Scopes", g.Scopes, []string{"repo", "workflow"}),
			}
		},
	},
	{
		method:    "Repos.ListRepos",
		zero:      forgeapi.Page[forgeapi.Repository]{},
		errorArms: []string{ownerUnresolved, cloneUnderOwner, canPushUnderGroup},
		invoke: func(ctx context.Context, c any, s subject) (any, error) {
			r, ok := c.(forgeapi.Repos)
			if !ok {
				return nil, roleAbsent("Repos")
			}
			return r.ListRepos(ctx)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Repository]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Repository])
			row := first(g.Items)
			a := row.Affordances
			return append(affordanceChecks("Items[].Affordances.", a), []check{
				eq("Items[].Ref", row.Ref, repoRef(p)),
				eq("Items[].Description", row.Description, repoDesc),
				eq("Items[].WebURL", row.WebURL, repoWebURL),
				eq("Items[].CloneURL", row.CloneURL, repoCloneURL),
				eq("Items[].UpdatedAt", row.UpdatedAt, updatedAt),
				eq("Items[].Private", row.Private, false),
				eq("Items[].Archived", row.Archived, false),
				eq("Items[].Fork", row.Fork, false),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Successor", g.Successor, (*forgeapi.RepoRef)(nil)),
			}...)
		},
	},
	{
		method:    "Capabilities.ConnectionCaps",
		zero:      forgeapi.ConnectionCaps{},
		errorArms: []string{capsBefore17},
		invoke: func(ctx context.Context, c any, s subject) (any, error) {
			r, ok := c.(forgeapi.Capabilities)
			if !ok {
				return nil, roleAbsent("Capabilities")
			}
			return r.ConnectionCaps(ctx)
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.ConnectionCaps)
			return []check{
				eq("Product", g.Product, productOf[p]),
				absent("Caps[rerun_checks]", g.Caps[forgeapi.CapRerunChecks],
					forgeapi.SupportYes, forgeapi.SupportUnknown),
				present("Ev[rerun_checks].Source", g.Ev[forgeapi.CapRerunChecks].Source, forgeapi.EvidenceUnknown),
				absent(rerunScopeField, g.RerunScope, forgeapi.RerunScopeFailedJobs, forgeapi.RerunScopeWholeRun),
				present("RerunScopeEv.Source", g.RerunScopeEv.Source, forgeapi.EvidenceUnknown),
			}
		},
	},
	{
		method:    "Capabilities.GrantCaps",
		zero:      forgeapi.GrantCaps{},
		errorArms: []string{afterScopeRefusal},
		invoke: func(ctx context.Context, c any, s subject) (any, error) {
			r, ok := c.(forgeapi.Capabilities)
			if !ok {
				return nil, roleAbsent("Capabilities")
			}
			return r.GrantCaps(ctx)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.GrantCaps)
			return []check{
				eq("Caps[read_merge_state]", g.Caps[forgeapi.CapReadMergeState], forgeapi.SupportYes),
				present("Ev", len(g.Ev), 0),
			}
		},
	},
	{
		method:    "Capabilities.RepoAffordances",
		zero:      forgeapi.RepoAffordances{},
		errorArms: []string{scopeInsufficient},
		invoke: func(ctx context.Context, c any, s subject) (any, error) {
			r, ok := c.(forgeapi.Capabilities)
			if !ok {
				return nil, roleAbsent("Capabilities")
			}
			return r.RepoAffordances(ctx, s.repo)
		},
		expect: func(p spec.Product, got any) []check {
			return affordanceChecks("", got.(forgeapi.RepoAffordances))
		},
	},
	{
		method:  "Governor.BudgetState",
		zero:    forgeapi.BudgetState{},
		prelude: "Repos.ListRepos",
		invoke: func(_ context.Context, c any, _ subject) (any, error) {
			r, ok := c.(forgeapi.Governor)
			if !ok {
				return nil, roleAbsent("Governor")
			}
			return r.BudgetState(), nil
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.BudgetState)
			return []check{
				absent("Remaining", g.Remaining, remaining, forgeapi.BudgetRemainingUnknown),
				present("Reset", g.Reset, time.Time{}),
				// The two rows naming this field say the library's own per-call
				// price answers where the product sends no cost, and the read
				// this case runs first costs one request on every product.
				absent("LastCost", g.LastCost, lastCost, lastCost),
				eq("RotationCursor", g.RotationCursor, forgeapi.RotationCursor("")),
			}
		},
	},
}

// affordanceChecks is the normalized repository affordances, one statement serving
// the accessor and the listing row that carries the same record.
func affordanceChecks(prefix string, g forgeapi.RepoAffordances) []check {
	return []check{
		// Presence is the whole claim here: the members are the family's own
		// spellings of what the repository allows, which
		// TestGiteaFamilyListsTheMergeStrategiesItsRecordSwitchesOn holds per flag.
		present(prefix+"MergeStrategies", len(g.MergeStrategies), 0),
		// On GitLab these two are three-valued rather than boolean because an
		// anonymous read of that product's project record answers neither, so
		// "no issues" and "cannot see" are different answers there.
		eq(prefix+"HasIssues", g.HasIssues, forgeapi.SupportYes),
		eq(prefix+"CanPush", g.CanPush, forgeapi.SupportYes),
		// Unknown on GitHub, where a merge queue is a ruleset property and the
		// only read that answers it costs a request per ruleset the budget does
		// not price; No on the Gitea family, where the absence is a fixed
		// product property its version body settles.
		absentBy(prefix+"MergeTrain", g.MergeTrain, forgeapi.SupportYes, forgeapi.SupportUnknown,
			map[spec.Product]any{spec.Gitea: forgeapi.SupportNo, spec.Forgejo: forgeapi.SupportNo}),
		present(prefix+"Ev", len(g.Ev), 0),
		eq(prefix+"DefaultBranch", g.DefaultBranch, targetBranch),
	}
}

// fieldValue is one named field of a reflected struct as the value it holds, nil
// where the struct is absent or declares no such field, so a missing field fails
// the comparison it was named in rather than the run.
func fieldValue(v reflect.Value, name string) any {
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return nil
	}
	f := v.FieldByName(name)
	if !f.IsValid() {
		return nil
	}
	return f.Interface()
}
