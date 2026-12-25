// Package security reads a GitLab project's, group's or instance
// dashboard's vulnerability findings, one class per call, and changes a
// finding's state. It answers gitlab.com and self-managed GitLab, where the
// findings are Ultimate's and Enterprise Edition's; on any other product
// every function answers [forgeapi.CodeCapabilityUnsupported] before any
// request. On self-managed GitLab the instance's version, read first where
// due, chooses each document, which selects only the fields its release has.
//
// It decides no permission up front: GitLab applies the role, the tier, the
// project's switch and a fine-grained token's grants, and [ListFindings]
// sorts that answer into rows, a clean zero on GitLab's own count, a
// refusal, or an empty answer whose visibility is unknown. The matched
// secret, the finding's code and every free-text field are never read.
package security

import (
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// Class is a finding class, the report types read for it.
type Class int

// The Class members.
const (
	// ClassUnknown is the zero value, which every function refuses
	// [forgeapi.CodeRequestInvalid] before any request.
	ClassUnknown Class = iota
	// ClassCode is static analysis: SAST, and SARIF uploads from 18.11.
	ClassCode
	// ClassDependency is dependency and container scanning.
	ClassDependency
	// ClassSecret is secret detection.
	ClassSecret
	// ClassOther is every other scanner's: DAST, API fuzzing, coverage
	// fuzzing, cluster image scanning, generic reports, and container
	// scanning for registry from 17.1.
	ClassOther
)

// ReportType is the scan that found a finding, GitLab's
// VulnerabilityReportType (ee/app/models/concerns/ee/enums/vulnerability.rb:8-18
// and app/models/concerns/enums/vulnerability.rb:16-19 at v19.6.3-ee).
type ReportType int

// The ReportType members.
const (
	// ReportUnknown is the zero value: a type outside this table, which is
	// counted and logged.
	ReportUnknown ReportType = iota
	ReportSAST
	ReportDependencyScanning
	ReportContainerScanning
	ReportDAST
	ReportSecretDetection
	ReportCoverageFuzzing
	ReportAPIFuzzing
	ReportClusterImageScanning
	ReportContainerScanningForRegistry
	ReportSARIF
	ReportGeneric
)

// Severity is how severe a finding is. GitLab's UNKNOWN is
// SeverityUnknown.
type Severity int

// The Severity members.
const (
	SeverityUnknown Severity = iota
	SeverityCritical
	SeverityHigh
	SeverityMedium
	SeverityLow
	SeverityInfo
)

// State is a finding's state
// (ee/app/graphql/types/vulnerability_state_enum.rb at v19.6.3-ee).
type State int

// The State members.
const (
	// StateUnknown is the zero value: a state outside this table, which is
	// counted and logged.
	StateUnknown State = iota
	// StateOpen is GitLab's DETECTED.
	StateOpen
	StateConfirmed
	StateResolved
	StateDismissed
)

// Validity is whether a secret still works, as GitLab last checked it.
type Validity int

// The Validity members. GitLab's UNKNOWN, a status it does not answer, and
// an instance below 18.1 are ValidityUnknown, so an unchecked secret never
// reads as a live one.
const (
	ValidityUnknown Validity = iota
	ValidityActive
	ValidityInactive
)

// Coverage is whether a [Findings] answer holds every finding of its scope
// and class.
type Coverage int

// The Coverage members.
const (
	// CoverageUnknown is the zero value: GitLab gave no proof the answer
	// is whole, as it answers below Ultimate, to a role that cannot read
	// some projects and to every fine-grained token.
	CoverageUnknown Coverage = iota
	// CoverageComplete is an answer read to the page that says the list
	// ends, whose rows match GitLab's count for the same filters, stated
	// and the same on every page.
	CoverageComplete
)

// Flag is a fact GitLab may leave out: FlagUnknown where it sent null.
type Flag int

// The Flag members.
const (
	FlagUnknown Flag = iota
	FlagYes
	FlagNo
)

// Reason is why a finding was dismissed
// (ee/app/enums/vulnerabilities/dismissal_reason_enum.rb:13-17 at
// v19.6.3-ee).
type Reason int

// The Reason members.
const (
	// ReasonUnknown is the zero value: no reason, or one outside this
	// table, which is counted and logged.
	ReasonUnknown Reason = iota
	ReasonAcceptableRisk
	ReasonFalsePositive
	ReasonMitigatingControl
	ReasonUsedInTests
	ReasonNotApplicable
)

// LinkKind is how an issue is linked to a finding.
type LinkKind int

// The LinkKind members.
const (
	LinkUnknown LinkKind = iota
	// LinkRelated is an issue a person linked.
	LinkRelated
	// LinkCreated is the issue created from the finding.
	LinkCreated
)

// Presence is what an addressed read answers about one stored finding.
type Presence int

// The Presence members.
const (
	// PresenceUnknown is the zero value: the answer tells nothing, so the
	// stored finding stays as it was.
	PresenceUnknown Presence = iota
	// PresenceOpen is a finding detected or confirmed.
	PresenceOpen
	// PresenceClosed is a finding resolved or dismissed.
	PresenceClosed
	// PresenceGone is a finding the instance no longer holds.
	PresenceGone
)

// Person is an account GitLab names on a finding.
type Person struct {
	Username string
	// ID is the account's user id, 0 where GitLab's id for it is not one.
	ID int64
}

// Identifier is a name a finding is known by: its CVE, CWE or the
// scanner's own, with GitLab's type for it ("cve", "cwe").
type Identifier struct {
	Type, ID, Name, URL string
}

// CVSS is one CVSS rating, from 16.9.
type CVSS struct {
	Vendor string
	Vector string
	// Severity is the rating's own band, GitLab's spelling: NONE, LOW,
	// MEDIUM, HIGH or CRITICAL.
	Severity     string
	Version      float64
	BaseScore    float64
	OverallScore float64
}

// IssueLink is a GitLab issue linked to a finding.
type IssueLink struct {
	Title  string
	WebURL string
	// State is GitLab's spelling, opened or closed.
	State string
	IID   int
	Kind  LinkKind
}

// ExternalIssueLink is an issue in an external tracker, such as Jira,
// created from a finding.
type ExternalIssueLink struct {
	Tracker   string
	Reference string
	Title     string
	Status    string
	WebURL    string
}

// LinkedMR is a merge request linked to fix a finding.
type LinkedMR struct {
	Title  string
	WebURL string
	IID    int
	State  forgeapi.PRState
}

// Finding is one vulnerability.
type Finding struct {
	DetectedAt time.Time
	// UpdatedAt, ConfirmedAt, ResolvedAt and DismissedAt are zero where
	// GitLab sent none.
	UpdatedAt   time.Time
	ConfirmedAt time.Time
	ResolvedAt  time.Time
	DismissedAt time.Time
	// DueDate is a day, zero where none is set and below 18.11.
	DueDate time.Time
	// ConfirmedBy, ResolvedBy and DismissedBy are nil where GitLab names
	// none.
	ConfirmedBy *Person
	ResolvedBy  *Person
	DismissedBy *Person
	Repo        forgeapi.RepoRef
	// ID is the vulnerability's global ID, gid://gitlab/Vulnerability/<n>.
	ID      string
	Scanner string
	// Identifier and Title are the primary identifier's id and the
	// finding's title, a secret finding's being its rule's name.
	Identifier   string
	Title        string
	WebURL       string
	StateComment string
	// File is "" where the location has none, and the lines 0.
	File string
	// Package and Version are a dependency or container finding's package
	// and its version, Manifest the file or the image.
	Package  string
	Version  string
	Manifest string
	// SecretKind is a secret finding's identifier name, never the secret.
	SecretKind string
	// Host, RequestPath, Param and RequestMethod are a DAST or API
	// fuzzing finding's request.
	Host          string
	RequestPath   string
	Param         string
	RequestMethod string
	Identifiers   []Identifier
	CVSS          []CVSS
	IssueLinks    []IssueLink
	External      []ExternalIssueLink
	// MergeRequests is the merge requests linked to fix it; below 18.4,
	// the one GitLab names.
	MergeRequests []LinkedMR
	StartLine     int
	EndLine       int
	Class         Class
	ReportType    ReportType
	Severity      Severity
	State         State
	Validity      Validity
	Reason        Reason
	FalsePositive Flag
	// ResolvedOnDefaultBranch says the default branch no longer has it,
	// which GitLab's own report offers resolving on.
	ResolvedOnDefaultBranch bool
	PresentOnDefaultBranch  bool
	// MoreLinks says a list of links holds more than the 20 read of it, or
	// its answer did not say that it ends there.
	MoreLinks bool
}

// Findings is one class's findings of the asked states in one scope.
type Findings struct {
	Items    []Finding
	Coverage Coverage
	// Counted is GitLab's count for the same filters, summed over the
	// severities; [forgeapi.CountUnknown] where GitLab answered none.
	Counted int
}

// Scope is where a read looks: a project, a group and its subgroups, or
// the account's instance security dashboard.
type Scope struct {
	// path is the project's or the group's full path.
	path     string
	family   forgeapi.Family
	group    bool
	instance bool
}

// ProjectScope is project repo.
func ProjectScope(repo forgeapi.RepoRef) Scope {
	return Scope{path: repo.Selector, family: repo.Family}
}

// GroupScope is group, by its full path, and every subgroup in it, in one
// read. A project whose security switch is off drops out of a group's
// answer, as it does from GitLab's group report.
func GroupScope(group string) Scope { return Scope{path: group, group: true} }

// InstanceScope is the projects on the account's instance security
// dashboard, its own selection of at most 1,000 projects, archived ones
// left out (ee/app/models/instance_security_dashboard.rb:25-43 at
// v19.6.3-ee), in one read; an account that selected none reads none.
func InstanceScope() Scope { return Scope{instance: true} }
