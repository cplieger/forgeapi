package spec

// The rows of gitlab/security: a project's or a group's vulnerabilities read
// as GraphQL documents, and one vulnerability's state read over REST.

const pkgGitLabSecurity = "gitlab/security"

// variantSecret is the secret class's variant suffix in both security
// packages.
const variantSecret = "secret"

// findingsPages is the most pages one findings walk reads, the bound
// gitlab/security's walk holds.
const findingsPages = 50

// findingsClass is one class's report types: below the tier that adds a
// report type, and from it.
type findingsClass struct {
	// title is name as a row name spells it.
	name, title, selects string
	types                string
	// more is the report types from moreAt on, "" where none is added.
	more, moreAt string
	// location is the class's location fragments.
	location string
	// token says the class selects the secret's token status from 18.1.
	token bool
}

// findingsClasses are the three classes. SARIF is a report type from 18.11
// (ee/app/models/concerns/ee/enums/vulnerability.rb:16 at v18.11.0-ee).
var findingsClasses = []findingsClass{
	{"code", "Code", "ClassCode", "SAST", "SAST, SARIF", "18.11", locationSast, false},
	{"dependency", "Dependency", "ClassDependency", "DEPENDENCY_SCANNING, CONTAINER_SCANNING", "", "", locationDependency, false},
	{variantSecret, "Secret", "ClassSecret", "SECRET_DETECTION", "", "", locationLeak, true},
}

// The location fragments each class reads.
const (
	locationSast       = `... on VulnerabilityLocationSast { file startLine endLine }`
	locationLeak       = `... on VulnerabilityLocationSecretDetection { file startLine endLine }`
	locationDependency = `... on VulnerabilityLocationDependencyScanning { file dependency { package { name } version } } ` +
		`... on VulnerabilityLocationContainerScanning { image dependency { package { name } version } }`
)

// findingsTiers are the releases whose Vulnerability type adds a field a
// document selects, each read in ee/app/graphql/types/vulnerability_type.rb
// at the tag and absent at the one before: cvss at v16.9.0-ee:144,
// findingTokenStatus at v18.1.0-ee, mergeRequests at v18.4.0-ee, dueDate at
// v18.11.0-ee. 16.8 is the oldest release the documents were read at, and
// its row has no floor. tag is the tier as a row name spells it.
var findingsTiers = []struct{ floor, tag string }{
	{"16.8", "16_8"}, {"16.9", "16_9"}, {"18.1", "18_1"}, {"18.4", "18_4"}, {"18.11", "18_11"},
}

// findingsDropped is each Vulnerability member that carries free text or
// code, the matched secret among them, which no document selects.
var findingsDropped = []string{"description", "descriptionHtml", "details", "solution", "latestSecurityReportFinding", "notes", "discussions"}

// linksFirst is the most issue links, external issue links and merge
// requests a finding's row reads of each, the 20 gitlab/security's
// Finding.MoreLinks names.
const linksFirst = "20"

// findingsRow is the name of class c's document row on scope, "Project" or
// "Group", at tier tag: gitlab/security names a family by all but the tag
// ("FindingsProjectCodeV").
func findingsRow(scope string, c *findingsClass, tag string) string {
	return "Findings" + scope + c.title + "V" + tag
}

// findingsText is class's document on scope at tier.
func findingsText(name, scope string, c *findingsClass, tier string) string {
	at := func(floor string) bool { return VersionAtLeast(tier, floor) }
	types := c.types
	if c.more != "" && at(c.moreAt) {
		types = c.more
	}
	filter := "state: [DETECTED, CONFIRMED], reportType: [" + types + "]"
	person := `{ id username }`
	links := `(first: ` + linksFirst + `) { pageInfo { hasNextPage } nodes { `
	fields := `id title severity state reportType detectedAt updatedAt confirmedAt resolvedAt dismissedAt webUrl stateComment dismissalReason ` +
		`resolvedOnDefaultBranch presentOnDefaultBranch falsePositive confirmedBy ` + person + ` resolvedBy ` + person + ` dismissedBy ` + person +
		` scanner { name } primaryIdentifier { externalType externalId name url } identifiers { externalType externalId name url } project { fullPath } ` +
		`location { ` + c.location + ` } issueLinks` + links + `id linkType issue { iid title state webUrl } } } externalIssueLinks` + links +
		`id linkType externalIssue { externalTracker relativeReference title status webUrl } } }`
	if at("16.9") {
		fields += ` cvss { vendor version vector baseScore overallScore severity }`
	}
	if c.token && at("18.1") {
		fields += ` findingTokenStatus { status }`
	}
	if at("18.4") {
		fields += ` mergeRequests` + links + `iid title state webUrl } }`
	} else {
		fields += ` mergeRequest { iid title state webUrl }`
	}
	if at("18.11") {
		fields += ` dueDate`
	}
	root := `project(fullPath: $fullPath) { id fullPath`
	if scope == "Group" {
		root = `group(fullPath: $fullPath) { id fullPath`
	}
	return `query ` + name + `($fullPath: ID!, $after: String) {
  ` + root + `
    vulnerabilitySeveritiesCount(` + filter + `) { critical high medium low info unknown }
    vulnerabilities(` + filter + `, first: 50, after: $after) { pageInfo { hasNextPage endCursor } nodes { ` + fields + ` } }
  }
}`
}

// findingsRows is class c's document rows on scope, one per tier that
// changes its text, each floored at its tier but the first.
func findingsRows(c *findingsClass, scope string) []Row {
	var out []Row
	for n, tier := range findingsTiers {
		if tier.floor == "18.1" && !c.token {
			continue
		}
		name := findingsRow(scope, c, tier.tag)
		row := Row{
			Name: name, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI,
			Document: true, Estimate: 1, Redirect: RedirectFollow, Text: findingsText(name, scope, c, tier.floor), Dropped: findingsDropped,
		}
		if scope == "Project" {
			row.Scope = ScopeSingle
		}
		if n > 0 {
			row.Floor = tier.floor
		}
		out = append(out, row)
	}
	return out
}

func gitlabSecurityEntries() []Entry {
	list := Entry{
		Exercises: "POST /api/graphql, the class's document on the project, or the group and its subgroups, with state DETECTED and CONFIRMED and the class's report types (code SAST, and SARIF from 18.11; dependency DEPENDENCY_SCANNING and CONTAINER_SCANNING; secret SECRET_DETECTION), " +
			"chosen on self-managed GitLab by the instance's version, which is read first where due and whose refusal or failure is answered before any document; " +
			"50 findings a page, walked by hasNextPage to the end or the 50th page, with the scope's severity count for the same filters",
		Requests: Requests{Min: 1, Max: findingsPages},
	}
	for i := range findingsClasses {
		c := &findingsClasses[i]
		list.Rows = append(list.Rows, findingsRows(c, "Project")...)
		list.Rows = append(list.Rows, findingsRows(c, "Group")...)
		start := findingsRow("Project", c, findingsTiers[len(findingsTiers)-1].tag)
		list.Variants = append(list.Variants, Variant{Name: "security.ListFindings:" + c.name, Selects: c.selects, Row: start})
	}
	one := baseRead(GitLab, "GET /vulnerabilities/{id}")
	one.Dropped = []string{"title", "description", "finding"}
	confirm := single("security.ConfirmFinding",
		"GET /vulnerabilities/{id} with the number the finding's global id ends in, reading only its id and state: detected or confirmed open, resolved or dismissed closed, a 404 gone",
		Requests{Min: 1, Max: 1}, &one)
	out := gitlabOnly(pkgGitLabSecurity, "security.ListFindings", &list)
	return append(out, gitlabOnly(pkgGitLabSecurity, "security.ConfirmFinding", &confirm)...)
}
