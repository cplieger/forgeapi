package spec

// metaRow is GitHub's metadata read.
const metaRow = "GET /meta"

// The rows of the GitHub extension packages, each operation's four entries
// built by [githubOnly] from its GitHub entry.

// floorEvery is the floor of a GitHub row every supported GHES release
// serves: the route is on the oldest edition GitHub's documentation serves.
const floorEvery = "3.0"

// pinFirst is the clause every GitHub extension row's Exercises ends on.
const pinFirst = "; on the connection's first REST request, GET /versions first, which decides the API version pin"

const (
	pkgActions  = "github/actions"
	versionsRow = "GET /versions"
)

// githubOnly is a GitHub extension operation's four entries: g on GitHub,
// with the connection's GET /versions row beside its own at the credential
// policy of its first variant's row, and the operation unsupported on every
// other product. A versions row sending no credential has no 401 to replay.
func githubOnly(pkg, method string, g *Entry) []Entry {
	e := *g
	e.Exercises += pinFirst
	credential, replay := CredentialRequired, ReplayRead
	if row, ok := e.Row(e.Variants[0].Row); ok {
		credential = row.Credential
	}
	if credential == CredentialNever {
		replay = ReplayNone
	}
	e.Rows = append(e.Rows, Row{
		Name: versionsRow, Exchange: ExchangeRead, Replay: replay, Credential: credential,
		Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone,
	})
	return githubOnlyEntries(pkg, method, &e)
}

// githubOnlyEntries is g on GitHub as it stands, and the operation
// unsupported on every other product: a GraphQL-only operation's, which
// sends no REST request and so no versions read.
func githubOnlyEntries(pkg, method string, g *Entry) []Entry {
	e := *g
	e.Method, e.Package, e.Product, e.Support = method, pkg, GitHub, Supported
	out := make([]Entry, 0, len(Products))
	out = append(out, e)
	for _, p := range Products[1:] {
		out = append(out, Entry{Method: method, Package: pkg, Product: p, Support: Unsupported})
	}
	return out
}

// githubRead is a GitHub REST read needing the credential, served from
// floor, taking query.
func githubRead(name, floor string, query ...string) Row {
	return Row{
		Name: name, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired,
		Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Floor: floor, Query: query,
	}
}

// githubWrite is a GitHub REST write, sent once, served from floor.
func githubWrite(name, floor string) Row {
	return Row{
		Name: name, Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired,
		Pool: PoolCore, Estimate: 1, Points: 5, Redirect: RedirectNone, Floor: floor,
	}
}

// The route prefixes of the two scopes a runner is registered in.
const (
	repoScope = "/repos/{owner}/{repo}"
	orgScope  = "/orgs/{org}"
)

// scoped is method's two variants, a repository's and an organization's,
// each starting on its scope's spelling of verb and rest.
func scoped(method, verb, rest string) []Variant {
	return []Variant{
		{Name: method + ":repo", Selects: "a RepoScope", Row: verb + " " + repoScope + rest},
		{Name: method + ":org", Selects: "an OrgScope", Row: verb + " " + orgScope + rest},
	}
}

// inScopes is row in each scope, rest the route below the scope.
func inScopes(row func(name string) Row, verb, rest string) []Row {
	return []Row{row(verb + " " + repoScope + rest), row(verb + " " + orgScope + rest)}
}

func read(query ...string) func(string) Row {
	return func(name string) Row { return githubRead(name, floorEvery, query...) }
}

// runnerExercises is the Exercises text of a runner route below either
// scope.
func runnerExercises(verb, rest string) string {
	return verb + " /repos/{owner}/{repo}" + rest + " or " + verb + " /orgs/{org}" + rest
}

// extensionOp is one extension operation's method name and its GitHub
// entry.
type extensionOp struct {
	method string
	entry  Entry
}

// single is a one-variant entry starting on row's route.
func single(method, exercises string, requests Requests, row *Row) Entry {
	return Entry{
		Variants:  []Variant{{Name: method, Row: row.Name}},
		Rows:      []Row{*row},
		Exercises: exercises,
		Requests:  requests,
	}
}

func actionsEntries() []Entry {
	list := Requests{Min: 1, Max: 2, Paged: true}
	one := Requests{Min: 1, Max: 2}
	runner := "/actions/runners/{runner_id}"
	groups := orgScope + "/actions/runner-groups"
	group := groups + "/{runner_group_id}"
	paged := read("page", "per_page")
	entry := func(method string, requests Requests, row Row, more string) extensionOp {
		return extensionOp{method, single(method, row.Name+more, requests, &row)}
	}
	repoList := func(r Row) Row {
		r.Dropped = droppedRepo
		return r
	}
	workflows := repoScope + "/actions/workflows"
	workflow := workflows + "/{workflow_id}"
	ops := []extensionOp{
		{"actions.ListQueuedRuns", Entry{
			Variants: []Variant{{Name: "actions.ListQueuedRuns", Row: "GET /repos/{owner}/{repo}/actions/runs"}},
			Rows:     []Row{githubRead("GET /repos/{owner}/{repo}/actions/runs", floorEvery, "status", "page", "per_page")},
			Exercises: "GET /repos/{owner}/{repo}/actions/runs, one walk of 100-row pages per status a run that has not finished holds " +
				"(in_progress, requested, action_required, waiting, pending, queued, in_progress again), each to its end, the union answered as one page",
			Requests: Requests{Min: 7, Max: 8, Paged: true},
		}},
		{"actions.ListJobs", Entry{
			Variants:  []Variant{{Name: "actions.ListJobs", Row: "GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs"}},
			Rows:      []Row{githubRead("GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs", floorEvery, "filter", "page", "per_page")},
			Exercises: "GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs, filter=latest or filter=all",
			Requests:  list,
		}},
		{"actions.ReadRunner", Entry{
			Variants: scoped("actions.ReadRunner", "GET", runner),
			Rows:     append(inScopes(read(), "GET", runner), inScopes(read("per_page"), "GET", "/actions/runners")...),
			Exercises: runnerExercises("GET", runner) + "; on its 404, one read of the scope's runner list, " +
				"GET {scope}/actions/runners?per_page=1, which tells a removed runner from a scope the token cannot see",
			Requests: Requests{Min: 1, Max: 3},
		}},
		{"actions.ListRunners", Entry{
			Variants:  scoped("actions.ListRunners", "GET", "/actions/runners"),
			Rows:      inScopes(read("page", "per_page"), "GET", "/actions/runners"),
			Exercises: runnerExercises("GET", "/actions/runners"),
			Requests:  list,
		}},
		entry("actions.ListRunnerGroups", list, paged("GET "+groups), ""),
		entry("actions.ListRunnerGroupRepos", list, repoList(paged("GET "+group+"/repositories")), ""),
		entry("actions.ListWorkflows", list, paged("GET "+workflows), ""),
		entry("actions.ReadWorkflow", one, read()("GET "+workflow), ", the workflow named by its id or its file name"),
		entry("actions.InboundDomains", one, Row{
			Name: metaRow, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional,
			Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow,
		}, ", the domains.actions_inbound lists of the instance's metadata, answered to an anonymous client too"),
	}
	out := make([]Entry, 0, len(ops)*len(Products))
	for i := range ops {
		out = append(out, githubOnly(pkgActions, ops[i].method, &ops[i].entry)...)
	}
	return out
}
