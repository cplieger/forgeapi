// Package security reads and changes a GitHub repository's security
// findings: code-scanning alerts (CodeQL and every tool uploading to code
// scanning), Dependabot alerts and secret-scanning alerts, one class per call.
// It answers github.com and GHES (code scanning on every edition, Dependabot
// from 3.8, secret scanning from 3.18), elsewhere [forgeapi.CodeCapabilityUnsupported]
// before any request. A secret alert's secret is never asked for or decoded.
//
// A message saying that the repository has the class switched off is
// [forgeapi.CodeFeatureOff]. Any other 403 that is not a limit is followed by
// one repository read: a role below
// the class's is [forgeapi.CodeRoleRequired], [forgeapi.Error.Needs] naming
// GitHub's lowest that suffices ("push", "admin" for secrets); a message naming
// Advanced Security, Code Security or Secret Protection [forgeapi.CodeTierRequired];
// any other the base's 403. A code-scanning 404 on a repository the read answers
// is [forgeapi.CodeFeatureOff] too; any other secret-scanning 404, which GitHub
// also answers for an alert it does not have, [forgeapi.CodeAnswerAmbiguous].
package security

import (
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names one alert class's functions for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureCodeScanning is [ClassCode].
	FeatureCodeScanning
	// FeatureDependabot is [ClassDependency].
	FeatureDependabot
	// FeatureSecretScanning is [ClassSecret].
	FeatureSecretScanning
)

// Offered is whether c serves every function on f's class, and why, from
// what c holds; it sends nothing. A GHES client answers
// [forgeapi.SupportUnknown] until a read of the instance's version
// answered.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	class := map[Feature]Class{FeatureCodeScanning: ClassCode, FeatureDependabot: ClassDependency, FeatureSecretScanning: ClassSecret}[f]
	if class == ClassUnknown {
		return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
	}
	x := seam.Of(c)
	if s, ev := x.SupportRow(opListFindings, class.list()); s != forgeapi.SupportYes {
		return s, ev
	}
	return x.SupportRow(opConfirmFinding, class.one())
}

// Class is an alert class.
type Class int

// The Class members.
const (
	// ClassUnknown is the zero value, which every function refuses
	// [forgeapi.CodeRequestInvalid] before any request.
	ClassUnknown Class = iota
	// ClassCode is code scanning.
	ClassCode
	// ClassDependency is Dependabot.
	ClassDependency
	// ClassSecret is secret scanning.
	ClassSecret
)

// Severity is how severe a finding is.
type Severity int

// The Severity members. A secret finding is SeverityUnknown: GitHub states
// none.
const (
	SeverityUnknown Severity = iota
	SeverityCritical
	SeverityHigh
	SeverityMedium
	SeverityLow
	SeverityInfo
)

// State is an alert's state as GitHub answers it
// (https://docs.github.com/en/rest/code-scanning/code-scanning#get-a-code-scanning-alert).
type State int

// The State members.
const (
	// StateUnknown is the zero value: GitHub sent a state outside this
	// table, which is counted and logged.
	StateUnknown State = iota
	StateOpen
	// StateDismissed is a code-scanning or Dependabot alert a person
	// dismissed.
	StateDismissed
	// StateFixed is a code-scanning or Dependabot alert the code no longer
	// carries.
	StateFixed
	// StateAutoDismissed is a Dependabot alert a rule dismissed.
	StateAutoDismissed
	// StateResolved is a secret-scanning alert a person resolved.
	StateResolved
)

// Validity is whether a secret still works, as GitHub last checked it.
type Validity int

// The Validity members. GitHub's "unknown" is ValidityUnknown.
const (
	ValidityUnknown Validity = iota
	ValidityActive
	ValidityInactive
)

// Flag is a fact GitHub may leave out: FlagUnknown where it sent none or
// null.
type Flag int

// The Flag members.
const (
	FlagUnknown Flag = iota
	FlagYes
	FlagNo
)

// LocationKind is the kind of place a secret was found
// (https://docs.github.com/en/rest/secret-scanning/secret-scanning#list-locations-for-a-secret-scanning-alert).
type LocationKind int

// The LocationKind members, one per kind of place GitHub names.
const (
	// LocationUnknown is the zero value: a code-scanning location, or a
	// secret's place of a shape outside this table.
	LocationUnknown LocationKind = iota
	LocationCommit
	LocationWikiCommit
	LocationIssueTitle
	LocationIssueBody
	LocationIssueComment
	LocationDiscussionTitle
	LocationDiscussionBody
	LocationDiscussionComment
	LocationPullRequestTitle
	LocationPullRequestBody
	LocationPullRequestComment
	LocationPullRequestReview
	LocationPullRequestReviewComment
	LocationActionsLog
)

// Classification is what kind of file a code-scanning instance is in.
type Classification int

// The Classification members.
const (
	ClassificationUnknown Classification = iota
	ClassificationSource
	ClassificationGenerated
	ClassificationTest
	ClassificationLibrary
)

// DependencyScope is whether a vulnerable dependency is needed at run time
// or only to develop.
type DependencyScope int

// The DependencyScope members.
const (
	ScopeUnknown DependencyScope = iota
	ScopeDevelopment
	ScopeRuntime
)

// Relationship is how a vulnerable dependency is reached from the
// manifest. GitHub's own "unknown" is RelationshipUnknown.
type Relationship int

// The Relationship members.
const (
	RelationshipUnknown Relationship = iota
	RelationshipDirect
	RelationshipTransitive
	RelationshipInconclusive
)

// AdvisoryClass is what kind of advisory a Dependabot alert stands on.
type AdvisoryClass int

// The AdvisoryClass members.
const (
	AdvisoryUnknown AdvisoryClass = iota
	AdvisoryGeneral
	AdvisoryMalware
)

// Presence is what an addressed read answers about one stored finding.
type Presence int

// The Presence members.
const (
	// PresenceUnknown is the zero value: the answer tells nothing, so the
	// stored finding stays as it was.
	PresenceUnknown Presence = iota
	// PresenceOpen is a finding still open.
	PresenceOpen
	// PresenceClosed is a finding in a closed state.
	PresenceClosed
	// PresenceGone is a finding the forge no longer holds.
	PresenceGone
)

// Reason is why an alert was closed, each member one some class takes
// (https://docs.github.com/en/rest/code-scanning/code-scanning#update-a-code-scanning-alert,
// https://docs.github.com/en/rest/dependabot/alerts#update-a-dependabot-alert,
// https://docs.github.com/en/rest/secret-scanning/secret-scanning#update-a-secret-scanning-alert).
type Reason int

// The Reason members, with the classes that take each.
const (
	// ReasonUnknown is the zero value: no reason, or one outside this
	// table, which is counted and logged.
	ReasonUnknown Reason = iota
	// ReasonFalsePositive, ReasonWontFix and ReasonUsedInTests are code
	// scanning's and secret scanning's.
	ReasonFalsePositive
	ReasonWontFix
	ReasonUsedInTests
	// ReasonMitigated is code scanning's.
	ReasonMitigated
	// ReasonFixStarted, ReasonInaccurate, ReasonNoBandwidth, ReasonNotUsed
	// and ReasonTolerableRisk are Dependabot's.
	ReasonFixStarted
	ReasonInaccurate
	ReasonNoBandwidth
	ReasonNotUsed
	ReasonTolerableRisk
	// ReasonRevoked is secret scanning's.
	ReasonRevoked
)

// Closure is how a closed alert was closed: dismissed or resolved by a
// person, zero on an open one.
type Closure struct {
	At time.Time
	// By closed it and ApprovedBy approved a code-scanning dismissal, nil
	// where GitHub names none.
	By         *Person
	ApprovedBy *Person
	Comment    string
	Reason     Reason
}

// Person is an account GitHub names on an alert.
type Person struct {
	Login string
	ID    int64
	Kind  forgeapi.AccountKind
}

// Tool is the scanner that found a finding.
type Tool struct {
	// Name is "Dependabot" and "Secret scanning" on those classes.
	Name string
	// Version and GUID are code scanning's, "" where the upload named
	// none.
	Version string
	GUID    string
}

// Rule is what a finding is an instance of: a code-scanning rule, an
// advisory or a secret type.
type Rule struct {
	// ID and Summary are the rule's id and description, the advisory's
	// GHSA id and summary, or the secret's type and its display name.
	ID      string
	Summary string
	// Name, Description, Tags, Help and HelpURI are code scanning's; only
	// code scanning sends them, Description beside the advisory's
	// description too.
	Name        string
	Description string
	Help        string
	HelpURI     string
	Tags        []string
}

// Location is where a finding stands. Path and the lines are "" and 0 where
// it has no file.
type Location struct {
	Path string
	// CommitSHA is the commit a code-scanning instance or a secret was
	// found in, BlobSHA the secret's file blob.
	CommitSHA string
	BlobSHA   string
	// URL is the API address GitHub names for a secret's place: its
	// commit, wiki page, issue, discussion or pull request part.
	URL string
	// WebURL is the place's page, where GitHub names one.
	WebURL string
	// WorkflowRunID and JobID name an Actions log a secret was found in.
	WorkflowRunID int64
	JobID         int64
	StartLine     int
	EndLine       int
	StartColumn   int
	EndColumn     int
	// Kind is set on a secret finding only.
	Kind LocationKind
}

// Instance is one place a code-scanning alert stands.
type Instance struct {
	Ref         string
	CommitSHA   string
	Category    string
	Environment string
	AnalysisKey string
	// Message is the instance's own text.
	Message         string
	Classifications []Classification
	Location        Location
	State           State
}

// LinkedPR is a pull request GitHub links to a code-scanning alert.
type LinkedPR struct {
	MergedAt time.Time
	Repo     string
	Title    string
	WebURL   string
	Number   int
	State    forgeapi.PRState
	Draft    bool
}

// LinkedIssue is an issue GitHub links to a code-scanning alert.
type LinkedIssue struct {
	Repo   string
	Title  string
	WebURL string
	// State is GitHub's spelling, open or closed.
	State string
	// Type is the issue's organisation-defined type, "" for none.
	Type   string
	Number int
}

// Package is a Dependabot finding's dependency; "" where GitHub names none.
type Package struct {
	Ecosystem          string
	Name               string
	Manifest           string
	VersionRequirement string
	// VulnerableRange is the versions the advisory names vulnerable, and
	// PatchedVersion the first fixed one, "" where none is.
	VulnerableRange string
	PatchedVersion  string
	Scope           DependencyScope
	Relationship    Relationship
}

// CVSS is one CVSS rating.
type CVSS struct {
	Vector string
	Score  float64
}

// Weakness is a CWE an advisory names.
type Weakness struct{ ID, Name string }

// Identifier is an id an advisory is known by: its GHSA or CVE.
type Identifier struct{ Type, Value string }

// Vulnerability is one package range an advisory covers.
type Vulnerability struct {
	Ecosystem       string
	Name            string
	VulnerableRange string
	PatchedVersion  string
	Severity        Severity
}

// Advisory is the advisory a Dependabot finding stands on.
type Advisory struct {
	PublishedAt time.Time
	UpdatedAt   time.Time
	// WithdrawnAt is zero on an advisory never withdrawn.
	WithdrawnAt time.Time
	// CVSSv3 and CVSSv4 are nil where GitHub rates none.
	CVSSv3 *CVSS
	CVSSv4 *CVSS
	// EPSSPercentage and EPSSPercentile are the exploit prediction, nil
	// where GitHub sends none.
	EPSSPercentage  *float64
	EPSSPercentile  *float64
	CVE             string
	Description     string
	Weaknesses      []Weakness
	Identifiers     []Identifier
	References      []string
	Vulnerabilities []Vulnerability
	Class           AdvisoryClass
}

// Bypass is a push that went past secret scanning's push protection.
type Bypass struct {
	At time.Time
	// By pushed past it and Reviewer reviewed the request to, nil where
	// GitHub names none.
	By              *Person
	Reviewer        *Person
	ReviewerComment string
	RequestComment  string
	RequestURL      string
	Bypassed        Flag
}

// Secret is a secret finding's facts, never the secret itself.
type Secret struct {
	// Kind is the secret type's display name ("Adafruit IO Key").
	Kind         string
	Provider     string
	ProviderSlug string
	Bypass       Bypass
	Validity     Validity
	// PubliclyLeaked, MultiRepo and Base64 are FlagUnknown where GitHub
	// sent none: every GHES answer through 3.23 leaves PubliclyLeaked out.
	PubliclyLeaked Flag
	MultiRepo      Flag
	Base64         Flag
	// MoreLocations says the secret stands in more places than Location.
	MoreLocations bool
}

// Finding is one alert.
type Finding struct {
	CreatedAt time.Time
	// UpdatedAt is zero where GitHub sent none.
	UpdatedAt time.Time
	// FixedAt is when a code-scanning or Dependabot alert was fixed, and
	// AutoDismissedAt when a rule dismissed a Dependabot alert; zero where
	// it was not.
	FixedAt         time.Time
	AutoDismissedAt time.Time
	Repo            forgeapi.RepoRef
	Tool            Tool
	// ID is the alert's number, stable within Repo and Class.
	ID      string
	WebURL  string
	Rule    Rule
	Closure Closure
	// Assignees are the accounts assigned to it: at most one on a secret
	// alert.
	Assignees []Person
	// Instance, its most recent, LinkedPRs and LinkedIssues are code
	// scanning's.
	LinkedPRs    []LinkedPR
	LinkedIssues []LinkedIssue
	// Package and Advisory are Dependabot's.
	Advisory Advisory
	Package  Package
	Secret   Secret
	Location Location
	Instance Instance
	Class    Class
	Severity Severity
	State    State
	// SecurityRated says that Severity is a security severity: the level
	// GitHub gives a code-scanning rule, or the advisory's. It is false where
	// Severity is only how a code-scanning tool rates the rule, so that an
	// "error" of a style rule reads SeverityHigh too, and on a secret. A level
	// this package does not know is true with SeverityUnknown.
	SecurityRated bool
}
