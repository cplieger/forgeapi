package spec

// The rows of github/security.

const pkgSecurity = "github/security"

// The GHES floors of the alert classes past code scanning, which every
// documented edition serves: Dependabot alerts from 3.8, the first edition
// listing them
// (https://docs.github.com/en/enterprise-server@3.8/rest/dependabot/alerts),
// and secret scanning from 3.18, the first whose list takes hide_secret
// (https://docs.github.com/en/enterprise-server@3.18/rest/secret-scanning/secret-scanning):
// below it every answer carries each leaked secret in clear.
const (
	floorDependabotAlerts = "3.8"
	floorSecretHidden     = "3.18"
)

// securityRole is the repository read whose permissions object names the
// account's role, which a findings refusal is told apart by.
const securityRole = "GET /repos/{owner}/{repo}"

// securityClass is one alert class's rows: its variant suffix, what selects
// it, its list route, floor, list query and the lowest role GitHub's
// documentation states for it.
type securityClass struct {
	name, selects, route, floor, role string
	query                             []string
	// hidden says the class's answers carry the secret unless asked not to.
	hidden bool
}

// securityClasses are the three classes. Code scanning and Dependabot need
// the write role, GitHub's push
// (https://docs.github.com/en/organizations/managing-user-access-to-your-organizations-repositories/managing-repository-roles/repository-roles-for-an-organization);
// secret scanning an administrator
// (https://docs.github.com/en/rest/secret-scanning/secret-scanning#list-secret-scanning-alerts-for-a-repository).
var securityClasses = []securityClass{
	{"code", "ClassCode", "/repos/{owner}/{repo}/code-scanning/alerts", floorEvery, "push", alertList(
		queryPage, queryPerPage, "assignees", "tool_name", "tool_guid", "ref", "pr", "severity",
	), false},
	{"dependency", "ClassDependency", "/repos/{owner}/{repo}/dependabot/alerts", floorDependabotAlerts, "push", alertList(
		queryPerPage, "after", queryAssignee, "ecosystem", "package", "manifest", "severity", "relationship",
		"classification", "epss_percentage", "scope", "has",
	), false},
	{variantSecret, "ClassSecret", "/repos/{owner}/{repo}/secret-scanning/alerts", floorSecretHidden, "admin", alertList(
		queryHideSecret, queryPage, queryPerPage, queryAssignee, "secret_type", "providers", "validity",
		"is_bypassed", "is_publicly_leaked", "is_multi_repo",
	), true},
}

// alertList is an alert list's query keys: its state filter, then rest.
func alertList(rest ...string) []string { return append([]string{keyState}, rest...) }

// queryAssignee is the assignee filter of the Dependabot and secret lists.
const queryAssignee = "assignee"

// queryHideSecret asks GitHub to leave a secret-scanning alert's secret
// out of its answer.
const queryHideSecret = "hide_secret"

// droppedSecret is the member of a secret-scanning alert holding the
// secret, which no decoder of this package may name.
var droppedSecret = []string{memberSecret}

// memberSecret is the member of an answer holding a secret GitHub sends.
const memberSecret = "secret"

func securityEntries() []Entry {
	list := Entry{
		Exercises: "GET /repos/{owner}/{repo}/code-scanning/alerts, GET /repos/{owner}/{repo}/dependabot/alerts or GET /repos/{owner}/{repo}/secret-scanning/alerts?hide_secret=true, by the class, with the filter's state, open by default, and its other filters; " +
			"on a 403 that is not a limit, or code scanning's 404, then GET /repos/{owner}/{repo}, whose permissions name the account's role; the Dependabot list pages by GitHub's after cursor, so its continuation records no page bound and resumes under any, where the other two record theirs",
		Requests: Requests{Min: 1, Max: 3, Paged: true},
	}
	confirm := Entry{
		Exercises: "GET /repos/{owner}/{repo}/code-scanning/alerts/{alert_number}, GET /repos/{owner}/{repo}/dependabot/alerts/{alert_number} or GET /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number}?hide_secret=true, by the class; " +
			"on a 403 that is not a limit, or a code or Dependabot 404, then GET /repos/{owner}/{repo}, whose permissions name the account's role",
		Requests: Requests{Min: 1, Max: 3},
	}
	for i := range securityClasses {
		class := &securityClasses[i]
		row := githubRead("GET "+class.route, class.floor, class.query...)
		row.Spans, row.Needs = SpansOne, []string{class.role}
		var oneQuery []string
		if class.hidden {
			row.Dropped, oneQuery = droppedSecret, []string{queryHideSecret}
		}
		one := githubRead("GET "+class.route+"/{alert_number}", class.floor, oneQuery...)
		one.Needs, one.Dropped = row.Needs, row.Dropped
		list.Variants = append(list.Variants, Variant{Name: "security.ListFindings:" + class.name, Selects: class.selects, Row: row.Name})
		confirm.Variants = append(confirm.Variants, Variant{Name: "security.ConfirmFinding:" + class.name, Selects: class.selects, Row: one.Name})
		list.Rows, confirm.Rows = append(list.Rows, row), append(confirm.Rows, one)
	}
	role := githubRead(securityRole, floorEvery)
	role.Dropped = droppedRepo
	list.Rows, confirm.Rows = append(list.Rows, role), append(confirm.Rows, role)
	return append(githubOnly(pkgSecurity, "security.ListFindings", &list), githubOnly(pkgSecurity, "security.ConfirmFinding", &confirm)...)
}
