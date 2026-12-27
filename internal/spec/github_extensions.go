package spec

// The rows of the GitHub extension packages, each operation's four entries
// built by [githubOnly] from its GitHub entry.

// floorEvery is the floor of a GitHub row every supported GHES release
// serves: the route is on the oldest edition GitHub's documentation serves.
const floorEvery = "3.0"

// floorSelfHostedPolicy is the first GHES release whose description lists
// the organization's self-hosted runner policy routes
// (https://docs.github.com/en/enterprise-server@3.19/rest/actions/permissions).
const floorSelfHostedPolicy = "3.19"

// floorDeploymentReviews is the first GHES release whose description lists
// a run's pending deployments
// (https://docs.github.com/en/enterprise-server@3.2/rest/actions/workflow-runs).
const floorDeploymentReviews = "3.2"

// pinFirst is the clause every GitHub extension row's Exercises ends on.
const pinFirst = "; on the connection's first REST request, GET /versions first, which decides the API version pin"

const (
	pkgActions  = "github/actions"
	versionsRow = "GET /versions"
	metaRow     = "GET /meta"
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

func write(name string) Row { return githubWrite(name, floorEvery) }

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

// The route prefixes of the three scopes a variable is set in.
const envScope = repoScope + "/environments/{environment_name}"

// variableScopes is each scope a variable is set in: its variant's suffix,
// what selects it and its route prefix.
var variableScopes = []struct{ name, selects, prefix string }{
	{"repo", "a RepoVariables scope", repoScope},
	{"org", "an OrgVariables scope", orgScope},
	{"env", "an EnvVariables scope", envScope},
}

// variableEntry is method's entry with one variant per variable scope, each
// starting on verb and rest below its scope's variables route, and rows
// built by row from each scope's verb-and-route pairs more names.
func variableEntry(method, verb, rest, exercises string, requests Requests, row func(string) Row, more ...string) Entry {
	e := Entry{Exercises: exercises, Requests: requests}
	for _, sc := range variableScopes {
		start := verb + " " + sc.prefix + "/actions/variables" + rest
		if sc.name == "env" {
			start = verb + " " + sc.prefix + "/variables" + rest
		}
		e.Variants = append(e.Variants, Variant{Name: method + ":" + sc.name, Selects: sc.selects, Row: start})
		e.Rows = append(e.Rows, row(start))
	}
	for _, name := range more {
		e.Rows = append(e.Rows, row(name))
	}
	return e
}

// variableExercises is the Exercises text of verb on each scope's
// variables route, then rest.
func variableExercises(verb, rest string) string {
	return verb + " " + repoScope + "/actions/variables" + rest + ", " + verb + " " + orgScope + "/actions/variables" + rest +
		" or " + verb + " " + envScope + "/variables" + rest
}

// variablesPageMax is the most variables one page serves: the variable
// lists' per_page is "max 30"
// (https://docs.github.com/en/rest/actions/variables#list-repository-variables).
const variablesPageMax = 30

func actionsEntries() []Entry {
	list := Requests{Min: 1, Max: 2, Paged: true}
	one := Requests{Min: 1, Max: 2}
	runner := "/actions/runners/{runner_id}"
	labels := runner + "/labels"
	groups := orgScope + "/actions/runner-groups"
	group := groups + "/{runner_group_id}"
	policy := orgScope + "/actions/permissions/self-hosted-runners"
	policyRepos := policy + "/repositories"
	paged := read("page", "per_page")
	policyRead := func(name string) Row { return githubRead(name, floorSelfHostedPolicy, "page", "per_page") }
	policyWrite := func(name string) Row { return githubWrite(name, floorSelfHostedPolicy) }
	entry := func(method string, requests Requests, row Row, more string) extensionOp {
		return extensionOp{method, single(method, row.Name+more, requests, &row)}
	}
	repoList := func(r Row) Row {
		r.Dropped = droppedRepo
		return r
	}
	varList := func(name string) Row {
		r := githubRead(name, floorEvery, "page", "per_page")
		r.PageMax = variablesPageMax
		return r
	}
	varRows := func(verb, rest string) []string {
		return []string{verb + " " + repoScope + "/actions/variables" + rest, verb + " " + orgScope + "/actions/variables" + rest, verb + " " + envScope + "/variables" + rest}
	}
	setVariable := variableEntry("actions.SetVariable", "PATCH", "/{name}",
		variableExercises("PATCH", "/{name}")+" with the whole variable; on its 404, one POST to the scope's variables route, which creates it",
		Requests{Min: 1, Max: 3}, write, varRows("POST", "")...)
	orgVariable := orgScope + "/actions/variables/{name}"
	workflows := repoScope + "/actions/workflows"
	workflow := workflows + "/{workflow_id}"
	usage := githubRead("GET "+workflow+"/timing", "")
	usage.HostedOnly = true
	run := repoScope + "/actions/runs/{run_id}"
	approve := githubWrite("POST "+run+"/approve", "")
	approve.HostedOnly = true
	ops := []extensionOp{
		{"actions.ListQueuedRuns", Entry{
			Variants: []Variant{{Name: "actions.ListQueuedRuns", Row: "GET /repos/{owner}/{repo}/actions/runs"}},
			Rows:     []Row{githubRead("GET /repos/{owner}/{repo}/actions/runs", floorEvery, "status", "created", "page", "per_page")},
			Exercises: "GET /repos/{owner}/{repo}/actions/runs, one walk of 100-row pages per status a run that has not finished holds " +
				"(requested, action_required, pending, queued, in_progress, waiting), or under WithRunState per status of that state, each to its end, " +
				"under WithSince with created>=<bound>, and every page after the first with created<=<the oldest second served>, or <bound>..<that second>, the union answered as one page",
			Requests: Requests{Min: 1, Max: 7, Paged: true},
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
		{"actions.DeleteRunner", Entry{
			Variants:  scoped("actions.DeleteRunner", "DELETE", runner),
			Rows:      inScopes(write, "DELETE", runner),
			Exercises: runnerExercises("DELETE", runner) + ", a 404 read as already removed",
			Requests:  one,
		}},
		{"actions.AddRunnerLabels", Entry{
			Variants:  scoped("actions.AddRunnerLabels", "POST", labels),
			Rows:      inScopes(write, "POST", labels),
			Exercises: runnerExercises("POST", labels),
			Requests:  one,
		}},
		{"actions.SetRunnerLabels", Entry{
			Variants:  scoped("actions.SetRunnerLabels", "PUT", labels),
			Rows:      inScopes(write, "PUT", labels),
			Exercises: runnerExercises("PUT", labels),
			Requests:  one,
		}},
		{"actions.RemoveCustomRunnerLabels", Entry{
			Variants:  scoped("actions.RemoveCustomRunnerLabels", "DELETE", labels),
			Rows:      inScopes(write, "DELETE", labels),
			Exercises: runnerExercises("DELETE", labels),
			Requests:  one,
		}},
		{"actions.RemoveRunnerLabel", Entry{
			Variants:  scoped("actions.RemoveRunnerLabel", "DELETE", labels+"/{name}"),
			Rows:      inScopes(write, "DELETE", labels+"/{name}"),
			Exercises: runnerExercises("DELETE", labels+"/{name}"),
			Requests:  one,
		}},
		entry("actions.ListRunnerGroups", list, paged("GET "+groups), ""),
		entry("actions.ReadRunnerGroup", one, read()("GET "+group), ""),
		entry("actions.CreateRunnerGroup", one, write("POST "+groups), ""),
		entry("actions.UpdateRunnerGroup", one, write("PATCH "+group), ", the group's name sent on every change"),
		entry("actions.DeleteRunnerGroup", one, write("DELETE "+group), ", a 404 read as already deleted"),
		entry("actions.ListRunnerGroupRepos", list, repoList(paged("GET "+group+"/repositories")), ""),
		entry("actions.SetRunnerGroupRepos", one, write("PUT "+group+"/repositories"), ", the whole set of repository ids"),
		entry("actions.ListRunnerGroupRunners", list, paged("GET "+group+"/runners"), ""),
		entry("actions.SetRunnerGroupRunners", one, write("PUT "+group+"/runners"), ", the whole set of runner ids"),
		entry("actions.AddRunnerGroupRunner", one, write("PUT "+group+"/runners/{runner_id}"), ""),
		entry("actions.RemoveRunnerGroupRunner", one, write("DELETE "+group+"/runners/{runner_id}"), ""),
		entry("actions.SelfHostedPolicy", one, githubRead("GET "+policy, floorSelfHostedPolicy), ""),
		entry("actions.SetSelfHostedPolicy", one, policyWrite("PUT "+policy), ""),
		entry("actions.ListSelfHostedRepos", list, repoList(policyRead("GET "+policyRepos)), ""),
		entry("actions.SetSelfHostedRepos", one, policyWrite("PUT "+policyRepos), ", the whole set of repository ids"),
		entry("actions.AddSelfHostedRepo", one, policyWrite("PUT "+policyRepos+"/{repository_id}"), ""),
		entry("actions.RemoveSelfHostedRepo", one, policyWrite("DELETE "+policyRepos+"/{repository_id}"), ""),
		entry("actions.InboundDomains", one, Row{
			Name: metaRow, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional,
			Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow,
		}, ", the domains.actions_inbound lists of the instance's metadata, answered to an anonymous client too"),
		{"actions.ListVariables", variableEntry("actions.ListVariables", "GET", "",
			variableExercises("GET", "")+", 30-row pages", list, varList)},
		{"actions.ReadVariable", variableEntry("actions.ReadVariable", "GET", "/{name}",
			variableExercises("GET", "/{name}")+", a 404 read as no such variable", one, read())},
		{"actions.SetVariable", setVariable},
		{"actions.DeleteVariable", variableEntry("actions.DeleteVariable", "DELETE", "/{name}",
			variableExercises("DELETE", "/{name}")+", a 404 read as already deleted", one, write)},
		entry("actions.ListVariableRepos", list, repoList(paged("GET "+orgVariable+"/repositories")), ""),
		entry("actions.SetVariableRepos", one, write("PUT "+orgVariable+"/repositories"), ", the whole set of repository ids"),
		entry("actions.ListWorkflows", list, paged("GET "+workflows), ""),
		entry("actions.ReadWorkflow", one, read()("GET "+workflow), ", the workflow named by its id or its file name"),
		entry("actions.EnableWorkflow", one, write("PUT "+workflow+"/enable"), ""),
		entry("actions.DisableWorkflow", one, write("PUT "+workflow+"/disable"), ""),
		entry("actions.DispatchWorkflow", one, write("POST "+workflow+"/dispatches"),
			", asking github.com for the run it starts (return_run_details), which no GHES release takes"),
		entry("actions.WorkflowUsage", one, usage, ", on github.com alone: no GHES release lists the route"),
		entry("actions.ListWorkflowRuns", list, read("status", "created", "page", "per_page")("GET "+workflow+"/runs"),
			", status sent as each GitHub status WithRunState's state holds: one walk where it holds one, "+
				"and where it holds several (requested, pending, queued; action_required, waiting) one walk per status, every page after the first with created<=<the oldest second served>, "+
				"each to its end, the union answered as one page"),
		entry("actions.RerunRun", one, write("POST "+run+"/rerun"), ", enable_debug_logging sent where Rerun asks for it"),
		entry("actions.ApproveRun", one, approve, ", on github.com alone: no GHES release lists the route"),
		entry("actions.PendingDeployments", one, githubRead("GET "+run+"/pending_deployments", floorDeploymentReviews), ""),
		entry("actions.ReviewDeployments", one, githubWrite("POST "+run+"/pending_deployments", floorDeploymentReviews),
			" with the environment ids, the state and the comment"),
	}
	out := make([]Entry, 0, len(ops)*len(Products))
	for i := range ops {
		out = append(out, githubOnly(pkgActions, ops[i].method, &ops[i].entry)...)
	}
	return out
}
