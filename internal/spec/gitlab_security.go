package spec

// The rows of gitlab/security: a project's, a group's or the instance
// dashboard's vulnerabilities read as GraphQL documents, one
// vulnerability's state read over REST, and the four state writes as
// GraphQL mutations.

const pkgGitLabSecurity = "gitlab/security"

// variantSecret is the secret class's variant suffix in both security
// packages.
const variantSecret = "secret"

// keyState is the state filter's name in both security packages' rows.
const keyState = "state"

// tierDueDate is the release that adds dueDate and SARIF.
const tierDueDate = "18.11"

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

// findingsClasses are the four classes. SARIF is a report type from 18.11
// (ee/app/models/concerns/ee/enums/vulnerability.rb:16 at v18.11.0-ee),
// CONTAINER_SCANNING_FOR_REGISTRY from 17.1 (the same file at v17.1.0-ee:15,
// absent at v17.0.0-ee); every other type is there at v16.8.0-ee:8-16.
var findingsClasses = []findingsClass{
	{"code", "Code", "ClassCode", "SAST", "SAST, SARIF", tierDueDate, locationSast, false},
	{"dependency", "Dependency", "ClassDependency", "DEPENDENCY_SCANNING, CONTAINER_SCANNING", "", "", locationDependency, false},
	{variantSecret, "Secret", "ClassSecret", "SECRET_DETECTION", "", "", locationLeak, true},
	{
		"other", "Other", "ClassOther", "DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, GENERIC",
		"DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, CONTAINER_SCANNING_FOR_REGISTRY, GENERIC", "17.1", locationOther, false,
	},
}

// The location fragments each class reads, by the location type GitLab
// answers each report type with
// (ee/app/graphql/types/vulnerability_location_type.rb:19-39). A generic
// finding's location holds only its free-text description, never read.
const (
	locationSast       = `... on VulnerabilityLocationSast { file startLine endLine }`
	locationLeak       = `... on VulnerabilityLocationSecretDetection { file startLine endLine }`
	locationImage      = `... on VulnerabilityLocationContainerScanning { image dependency { package { name } version } }`
	locationDependency = `... on VulnerabilityLocationDependencyScanning { file dependency { package { name } version } } ` + locationImage
	locationOther      = `... on VulnerabilityLocationDast { hostname path param requestMethod } ` +
		`... on VulnerabilityLocationCoverageFuzzing { file startLine endLine } ` +
		`... on VulnerabilityLocationClusterImageScanning { image dependency { package { name } version } } ` + locationImage
)

// findingsTiers are the releases whose Vulnerability type adds a field a
// document selects, each read in ee/app/graphql/types/vulnerability_type.rb
// at the tag and absent at the one before: cvss at v16.9.0-ee:144,
// findingTokenStatus at v18.1.0-ee, mergeRequests at v18.4.0-ee, dueDate at
// v18.11.0-ee; and 17.1, which adds a report type. 16.8 is the oldest
// release the documents were read at, and its row has no floor. tag is the
// tier as a row name spells it.
var findingsTiers = []struct{ floor, tag string }{
	{"16.8", "16_8"}, {"16.9", "16_9"}, {"17.1", "17_1"}, {"18.1", "18_1"}, {"18.4", "18_4"}, {tierDueDate, "18_11"},
}

// changes reports tier floor changing class c's document text.
func (c *findingsClass) changes(floor string) bool {
	switch floor {
	case "16.8", "16.9", "18.4", tierDueDate:
		return true
	case "18.1":
		return c.token
	}
	return floor == c.moreAt
}

// findingsDropped is each Vulnerability member that carries free text or
// code, the matched secret among them, which no document selects.
var findingsDropped = []string{"description", "descriptionHtml", "details", "solution", "latestSecurityReportFinding", "notes", "discussions"}

// linksFirst is the most issue links, external issue links and merge
// requests a finding's row reads of each, the 20 gitlab/security's
// Finding.MoreLinks names.
const linksFirst = "20"

// The three scopes as a row name spells them.
const (
	scopeProject  = "Project"
	scopeGroup    = "Group"
	scopeInstance = "Instance"
)

// stateSlot is the findings documents' state filter, the four states of
// VulnerabilityState (ee/app/graphql/types/vulnerability_state_enum.rb at
// v19.6.3-ee), the open two where the call names none.
var stateSlot = Slot{
	Name: keyState, Arg: keyState, List: true,
	Members: []string{"DETECTED", "CONFIRMED", "RESOLVED", "DISMISSED"}, Default: []string{"DETECTED", "CONFIRMED"},
}

// findingsRow is the name of class c's document row on scope at tier tag:
// gitlab/security names a family by all but the tag ("FindingsProjectCodeV").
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
	filter := "{state}, reportType: [" + types + "]"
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
	if at(tierDueDate) {
		fields += ` dueDate`
	}
	count := `vulnerabilitySeveritiesCount(` + filter + `) { critical high medium low info unknown }`
	list := `vulnerabilities(` + filter + `, first: 50, after: $after) { pageInfo { hasNextPage endCursor } nodes { ` + fields + ` } }`
	switch scope {
	case scopeInstance:
		return `query ` + name + `($after: String) {
  instanceSecurityDashboard { ` + count + ` }
  ` + list + `
}`
	case scopeGroup:
		return `query ` + name + `($fullPath: ID!, $after: String) {
  group(fullPath: $fullPath) { id fullPath
    ` + count + `
    ` + list + `
  }
}`
	}
	return `query ` + name + `($fullPath: ID!, $after: String) {
  project(fullPath: $fullPath) { id fullPath
    ` + count + `
    ` + list + `
  }
}`
}

// findingsRows is class c's document rows on scope, one per tier that
// changes its text, each floored at its tier but the first.
func findingsRows(c *findingsClass, scope string) []Row {
	var out []Row
	for n, tier := range findingsTiers {
		if !c.changes(tier.floor) {
			continue
		}
		name := findingsRow(scope, c, tier.tag)
		row := Row{
			Name: name, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI,
			Document: true, Estimate: 1, Redirect: RedirectFollow, Text: findingsText(name, scope, c, tier.floor), Dropped: findingsDropped,
			Slots: []Slot{stateSlot},
		}
		if scope == scopeProject {
			row.Scope = ScopeSingle
		}
		if n > 0 {
			row.Floor = tier.floor
		}
		out = append(out, row)
	}
	return out
}

// vulnerabilitySlot is a state write's vulnerability, by its global id.
var vulnerabilitySlot = Slot{Name: "vulnerability", Arg: "id", GlobalID: "gid://gitlab/Vulnerability/"}

// reasonSlot is a dismissal's reason, VulnerabilityDismissalReason's five
// members (ee/app/graphql/types/vulnerabilities/dismissal_reason_enum.rb at
// v19.6.3-ee), none sent where the call names none.
var reasonSlot = Slot{
	Name: "reason", Arg: "dismissalReason",
	Members: []string{"ACCEPTABLE_RISK", "FALSE_POSITIVE", "MITIGATING_CONTROL", "USED_IN_TESTS", "NOT_APPLICABLE"},
}

// stateWrite is one state write's mutation row: field is the mutation,
// extra the slots it takes beside the id, mark their place in its input.
func stateWrite(name, field, mark string, extra ...Slot) Row {
	person := `{ id username }`
	return Row{
		Name: name, Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Pool: PoolGitLabAPI,
		Document: true, Estimate: 1, Redirect: RedirectNone, Slots: append([]Slot{vulnerabilitySlot}, extra...),
		Text: `mutation ` + name + `($comment: String) {
  ` + field + `(input: {{vulnerability} comment: $comment` + mark + `}) {
    errors
    vulnerability { id state stateComment dismissalReason updatedAt confirmedAt resolvedAt dismissedAt confirmedBy ` + person +
			` resolvedBy ` + person + ` dismissedBy ` + person + ` }
  }
}`,
	}
}

func gitlabSecurityEntries() []Entry {
	list := Entry{
		Exercises: "POST /api/graphql, the class's document on the project, the group and its subgroups, or the projects on the account's instance security dashboard, with the states asked (DETECTED and CONFIRMED where none) and the class's report types (code SAST, and SARIF from 18.11; dependency DEPENDENCY_SCANNING and CONTAINER_SCANNING; secret SECRET_DETECTION; other DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING and GENERIC, and CONTAINER_SCANNING_FOR_REGISTRY from 17.1), " +
			"chosen on self-managed GitLab by the instance's version, which is read first where due and whose refusal or failure is answered before any document; " +
			"50 findings a page, walked by hasNextPage to the end or the 50th page, with the scope's severity count for the same filters",
		Requests: Requests{Min: 1, Max: findingsPages},
	}
	for i := range findingsClasses {
		c := &findingsClasses[i]
		for _, scope := range []string{scopeProject, scopeGroup, scopeInstance} {
			list.Rows = append(list.Rows, findingsRows(c, scope)...)
		}
		start := findingsRow(scopeProject, c, findingsTiers[len(findingsTiers)-1].tag)
		list.Variants = append(list.Variants, Variant{Name: "security.ListFindings:" + c.name, Selects: c.selects, Row: start})
	}
	one := baseRead(GitLab, "GET /vulnerabilities/{id}")
	one.Dropped = []string{"title", "description", "finding"}
	confirm := single("security.ConfirmFinding",
		"GET /vulnerabilities/{id} with the number the finding's global id ends in, reading only its id and state: detected or confirmed open, resolved or dismissed closed, a 404 gone",
		Requests{Min: 1, Max: 1}, &one)
	out := gitlabOnly(pkgGitLabSecurity, "security.ListFindings", &list)
	out = append(out, gitlabOnly(pkgGitLabSecurity, "security.ConfirmFinding", &confirm)...)
	set := Entry{
		Exercises: "POST /api/graphql, the state's mutation on the finding's global id with the comment (vulnerabilityConfirm, vulnerabilityResolve, vulnerabilityDismiss with its reason, vulnerabilityRevertToDetected for open), answering the vulnerability's state after it",
		Requests:  Requests{Min: 1, Max: 1},
	}
	for _, w := range []struct{ name, row, field, state string }{
		{"confirm", "VulnerabilityConfirm", "vulnerabilityConfirm", "StateConfirmed"},
		{"resolve", "VulnerabilityResolve", "vulnerabilityResolve", "StateResolved"},
		{"dismiss", "VulnerabilityDismiss", "vulnerabilityDismiss", "StateDismissed"},
		{"revert", "VulnerabilityRevert", "vulnerabilityRevertToDetected", "StateOpen"},
	} {
		row := stateWrite(w.row, w.field, "")
		if w.name == "dismiss" {
			row = stateWrite(w.row, w.field, " {reason}", reasonSlot)
		}
		set.Rows = append(set.Rows, row)
		set.Variants = append(set.Variants, Variant{Name: "security.SetState:" + w.name, Selects: w.state, Row: w.row})
	}
	out = append(out, gitlabOnly(pkgGitLabSecurity, "security.SetState", &set)...)
	return out
}
