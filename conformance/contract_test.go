package conformance

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// check is one field of one operation's normalized answer. want is the contract's
// value, the SAME on all four products; none is the value on a product whose table
// row says it cannot supply it (the type's zero unless the row names another).
// nonZero relaxes
// want to "populated at all", only where the contract fixes that a value arrives
// but not its spelling.
type check struct {
	got     any
	want    any
	none    any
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

// present asserts only that the field is populated, for a field whose arrival the
// design fixes and whose normalized spelling it does not.
func present(path string, got, none any) check {
	return check{path: path, got: got, want: nil, none: none, nonZero: true}
}

// operation is how the suite drives one published operation and what it must
// answer. The method spelling is the table's own, which is what joins the two.
type operation struct {
	invoke func(ctx context.Context, c *forgeapi.Client, s subject) (any, error)
	// open drives an operation that builds its client, [forgeapi.Open], in
	// place of invoke: the connection, unpinned, and the case's options.
	open   func(ctx context.Context, conn forgeapi.Connection, opts []forgeapi.Option) (any, error)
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
	// names is how many names a per-name price counts: the label names the
	// case's call names, or the distinct owners its answer's rows name. A
	// read of a path counts its components instead ([operation.pricedNames]).
	names int
	// path is the path a read of the subject's file or directory names, and
	// nil for an operation naming none. Live, [livePaths] points it before any
	// setup.
	path func(s subject) string
	// holds is what a live answer must hold of the subject it read, one
	// failure a fact it misses.
	holds func(e *spec.Entry, s subject, got any) []string
	// rowArms are row fields the recorded fixture was trimmed of, asserted by a
	// dedicated test over the fixture's own row carrying the key the product's
	// published shape names.
	rowArms []string
	method  string
	prelude string
	// ref is the ref the case names offline, where it is not the canonical
	// commit's id: a branch that commit carries, which the case resolves to
	// the id. Live, every case names the live ref.
	ref      string
	mutation bool
	// dotcom runs the case's GitHub cell on a github.com connection, its
	// requests answered by the fixture server, for an operation only
	// github.com serves.
	dotcom bool
	// readsIssue is a read of the subject's one issue, which a live lane runs
	// only where its ISSUE variable names one.
	readsIssue bool
	// resolve points a live read at an object the instance holds, read before
	// the counted call, and skips the case where it holds none; the canonical
	// subject names one offline.
	resolve func(t *testing.T, c *forgeapi.Client, s *subject)
}

func (op *operation) call(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
	if !s.live {
		s.ref = op.offlineRef()
	}
	return op.invoke(ctx, c, s)
}

// pricedNames is how many names op's per-name price counts on s: a path's
// components, each directory on it one listing page, or op.names.
func (op *operation) pricedNames(s subject) int {
	if op.path != nil {
		return strings.Count(op.path(s), "/") + 1
	}
	return op.names
}

func (op *operation) offlineRef() string {
	if op.ref == "" {
		return headSHA
	}
	return op.ref
}

// rerunScopeField is the table's field for the scope a re-run takes.
const rerunScopeField = "RerunScope()"

// rerunNone is what the re-run capability answers where the table says the
// product cannot supply it: no on a Forgejo before 17, whose API document
// declares no re-run verb, and unknown elsewhere.
var rerunNone = map[spec.Product]forgeapi.Support{
	spec.GitHub: forgeapi.SupportUnknown, spec.GitLab: forgeapi.SupportUnknown,
	spec.Gitea: forgeapi.SupportUnknown, spec.Forgejo: forgeapi.SupportNo,
}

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
const afterScopeRefusal = "Support(CapReadMergeState), after a scope refusal"

// The table's fields for what a repository listing row answers under an owner scope,
// which its default case does not pass: its clone URL and its push affordance.
const (
	cloneUnderOwner   = "Items[].CloneURL, under an owner scope"
	canPushUnderGroup = "Items[].Affordances.Support(CapCanPush), under a group owner scope"
)

// productOf is the product each column's connection names. A GitHub instance
// other than github.com is GitHub Enterprise Server, as every offline fake and
// a live lane that skips the known instance are.
var productOf = map[spec.Product]forgeapi.Product{
	spec.GitHub: forgeapi.ProductGHES, spec.GitLab: forgeapi.ProductGitLab,
	spec.Gitea: forgeapi.ProductGitea, spec.Forgejo: forgeapi.ProductForgejo,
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
var operations = slices.Concat([]operation{
	{
		method:    "Client.Whoami",
		zero:      forgeapi.Account{},
		errorArms: []string{scopeInsufficient},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.Whoami(ctx)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Account)
			return []check{
				eq("ID", g.ID, int64(accountID)),
				eq("Login", g.Login, author),
				eq("Name", g.Name, accountName),
				eq("Email", g.Email, accountEmail),
				eq("WebURL", g.WebURL, accountWeb),
				eq("Scopes", g.Scopes, []string{"repo", "workflow"}),
				eq("CreatedAt", g.CreatedAt, createdAt),
				eq("Kind", g.Kind, forgeapi.AccountKindUser),
			}
		},
	},
	{
		method: "Client.ResolveOwner",
		zero:   forgeapi.Owner{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ResolveOwner(ctx, s.owner)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Owner)
			return []check{
				eq("ForgeID", g.ForgeID, int64(ownerID)),
				eq("Login", g.Login, owner),
				eq("Kind", g.Kind, forgeapi.OwnerOrg),
				// The Gitea family's organization record carries no page
				// URL, so its WebURL is the instance's own page of the login.
				present("WebURL", g.WebURL, ""),
			}
		},
	},
	{
		method: "Client.ReadRepo",
		zero:   forgeapi.Repository{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReadRepo(ctx, forgeapi.ByRef(s.repo))
		},
		expect: func(p spec.Product, got any) []check { return repoChecks(p, got.(forgeapi.Repository)) },
	},
	{
		method: "Client.ListOwners",
		zero:   forgeapi.Page[forgeapi.Owner]{},
		invoke: func(ctx context.Context, c *forgeapi.Client, _ subject) (any, error) {
			return c.ListOwners(ctx)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Owner])
			var own, org forgeapi.Owner
			if len(g.Items) == 2 {
				own, org = g.Items[0], g.Items[1]
			}
			return []check{
				eq("Items[0].ForgeID", own.ForgeID, int64(accountID)),
				eq("Items[0].Login", own.Login, author),
				eq("Items[0].Kind", own.Kind, forgeapi.OwnerUser),
				eq("Items[0].WebURL", own.WebURL, accountWeb),
				eq("Items[1].ForgeID", org.ForgeID, int64(ownerID)),
				eq("Items[1].Login", org.Login, owner),
				eq("Items[1].Kind", org.Kind, forgeapi.OwnerOrg),
				present("Items[1].WebURL", org.WebURL, ""),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
			}
		},
	},
	{
		method:    "Client.ListRepos",
		names:     1,
		zero:      forgeapi.Page[forgeapi.Repository]{},
		errorArms: []string{ownerUnresolved, cloneUnderOwner, canPushUnderGroup},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListRepos(ctx)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Repository]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Repository])
			row := first(g.Items)
			a := row.Affordances
			return slices.Concat(affordanceChecks("Items[].Affordances.", a), []check{
				eq("Items[].Ref", row.Ref, repoRef(p)),
				eq("Items[].ForgeID", row.ForgeID, int64(repoForgeID)),
				eq("Items[].Owner.ForgeID", row.Owner.ForgeID, int64(ownerID)),
				eq("Items[].Owner.Login", row.Owner.Login, owner),
				eq("Items[].Owner.Kind", row.Owner.Kind, forgeapi.OwnerOrg),
				eq("Items[].Description", row.Description, repoDesc),
				eq("Items[].WebURL", row.WebURL, repoWebURL),
				eq("Items[].CloneURL", row.CloneURL, repoCloneURL),
				eq("Items[].UpdatedAt", row.UpdatedAt, updatedAt),
				eq("Items[].Visibility", row.Visibility, forgeapi.VisibilityPublic),
				eq("Items[].Archived", row.Archived, false),
				eq("Items[].Fork", row.Fork, false),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}, repoFieldChecks("Items[].", row))
		},
	},
	{
		method: "Open",
		zero:   forgeapi.ConnectionCaps{},
		open: func(ctx context.Context, conn forgeapi.Connection, opts []forgeapi.Option) (any, error) {
			c, err := forgeapi.Open(ctx, conn, opts...)
			if err != nil {
				return nil, err
			}
			defer c.Close()
			return c.Caps(), nil
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.ConnectionCaps)
			return []check{
				eq("Family", g.Family, family(p)),
				eq("Product", g.Product, productOf[p]),
				absent("Support(CapRerunChecks)", verdictOf(g.Support(forgeapi.CapRerunChecks)),
					forgeapi.SupportYes, rerunNone[p]),
				present("Support(CapRerunChecks).Evidence.Source", evidenceOf(g.Support(forgeapi.CapRerunChecks)).Source, forgeapi.EvidenceUnknown),
				absent(rerunScopeField, verdictOf(g.RerunScope()), forgeapi.RerunScopeFailedJobs, forgeapi.RerunScopeWholeRun),
				present("RerunScope().Evidence.Source", evidenceOf(g.RerunScope()).Source, forgeapi.EvidenceUnknown),
			}
		},
	},
	{
		method:    "Client.GrantCaps",
		zero:      forgeapi.GrantCaps{},
		errorArms: []string{afterScopeRefusal},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.GrantCaps(ctx)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.GrantCaps)
			return []check{
				eq("Support(CapReadMergeState)", verdictOf(g.Support(forgeapi.CapReadMergeState)), forgeapi.SupportYes),
				present("Support(CapReadMergeState).Evidence", evidenceOf(g.Support(forgeapi.CapReadMergeState)).Source, forgeapi.EvidenceUnknown),
			}
		},
	},
	{
		method:    "Client.RepoAffordances",
		zero:      forgeapi.RepoAffordances{},
		errorArms: []string{scopeInsufficient},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.RepoAffordances(ctx, s.repo)
		},
		expect: func(p spec.Product, got any) []check {
			return affordanceChecks("", got.(forgeapi.RepoAffordances))
		},
	},
	{
		method:  "Client.BudgetState",
		zero:    budgetAfterPrelude{},
		prelude: "Client.ListRepos",
		invoke: func(_ context.Context, c *forgeapi.Client, s subject) (any, error) {
			return budgetAfterPrelude{BudgetState: c.BudgetState(), sent: s.preludeSent}, nil
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(budgetAfterPrelude)
			return []check{
				absent("Remaining", g.Remaining, remaining, forgeapi.BudgetRemainingUnknown),
				present("Reset", g.Reset, time.Time{}),
				// The two rows naming this field say the library's own per-call
				// price answers where the product sends no cost, so the last
				// call's cost is every request the read run first sent, as the
				// wire counted them.
				absent("LastCost", g.LastCost, g.sent, g.sent),
			}
		},
	},
}, workItemOperations, pullOperations, pullWriteOperations, pullEditOperations, mergeOperations, repoWriteOperations, repoReadOperations)

// budgetAfterPrelude is the budget a client reports after the case's prelude,
// beside the requests that prelude sent.
type budgetAfterPrelude struct {
	forgeapi.BudgetState
	sent int
}

// repoChecks is the canonical repository, as a single read answers it.
func repoChecks(p spec.Product, g forgeapi.Repository) []check {
	return slices.Concat(affordanceChecks("Affordances.", g.Affordances), []check{
		eq("Ref", g.Ref, repoRef(p)),
		eq("ForgeID", g.ForgeID, int64(repoForgeID)),
		eq("Owner.ForgeID", g.Owner.ForgeID, int64(ownerID)),
		eq("Owner.Login", g.Owner.Login, owner),
		eq("Owner.Kind", g.Owner.Kind, forgeapi.OwnerOrg),
		present("Owner.WebURL", g.Owner.WebURL, ""),
		eq("Description", g.Description, repoDesc),
		eq("WebURL", g.WebURL, repoWebURL),
		eq("CloneURL", g.CloneURL, repoCloneURL),
		eq("UpdatedAt", g.UpdatedAt, updatedAt),
		eq("Visibility", g.Visibility, forgeapi.VisibilityPublic),
		eq("Archived", g.Archived, false),
		eq("Fork", g.Fork, false),
	}, repoFieldChecks("", g))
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
		eq(prefix+"Support(CapHasIssues)", verdictOf(g.Support(forgeapi.CapHasIssues)), forgeapi.SupportYes),
		eq(prefix+"Support(CapCanPush)", verdictOf(g.Support(forgeapi.CapCanPush)), forgeapi.SupportYes),
		present(prefix+"Support(CapHasIssues).Evidence", evidenceOf(g.Support(forgeapi.CapHasIssues)).Source, forgeapi.EvidenceUnknown),
		present(prefix+"Support(CapCanPush).Evidence", evidenceOf(g.Support(forgeapi.CapCanPush)).Source, forgeapi.EvidenceUnknown),
		eq(prefix+"DefaultBranch", g.DefaultBranch, targetBranch),
	}
}

// verdictOf is a support answer's first result, for an assertion on it alone.
func verdictOf[T any](v T, _ forgeapi.Evidence) T { return v }

// evidenceOf is a support answer's second result.
func evidenceOf[T any](_ T, ev forgeapi.Evidence) forgeapi.Evidence { return ev }

// repoFieldChecks is the canonical repository's times, flags and topics, a
// non-fork pushed when it was last updated and never archived.
func repoFieldChecks(prefix string, g forgeapi.Repository) []check {
	return []check{
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"PushedAt", g.PushedAt, updatedAt),
		eq(prefix+"ArchivedAt", g.ArchivedAt, time.Time{}),
		eq(prefix+"Parent", g.Parent, forgeapi.RepoRef{}),
		eq(prefix+"Topics", g.Topics, []string{repoTopic}),
		eq(prefix+"IsTemplate", g.IsTemplate, false),
		eq(prefix+"Mirror", g.Mirror, false),
		eq(prefix+"Empty", g.Empty, false),
	}
}
