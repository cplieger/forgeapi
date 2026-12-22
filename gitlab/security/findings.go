package security

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// pages is the most pages one walk reads.
const pages = 50

// variant is c's spec variant suffix, "" for ClassUnknown.
func (c Class) variant() string {
	switch c {
	case ClassCode:
		return "code"
	case ClassDependency:
		return "dependency"
	case ClassSecret:
		return "secret"
	case ClassOther:
		return "other"
	case ClassUnknown:
	}
	return ""
}

// groupDepth bounds a group path's segments, as a project path's are.
const groupDepth = 21

// check is the refusal of a scope no document can address, before any
// request.
func (s Scope) check() error {
	if s.instance {
		return nil
	}
	if !s.group {
		if s.family != forgeapi.FamilyUnknown && s.family != forgeapi.FamilyGitLab {
			return seam.Invalid(seam.Say("the project reference belongs to another family"))
		}
		return forgeapi.ValidateSelector(forgeapi.FamilyGitLab, s.path)
	}
	parts := strings.Split(s.path, "/")
	if len(parts) > groupDepth {
		return seam.Invalid(seam.Say("the group path is deeper than a GitLab namespace path goes"))
	}
	for _, p := range parts {
		if p == "" || strings.ContainsFunc(p, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
			return seam.Invalid(seam.Say("the group path holds an empty segment or a space or control character"))
		}
	}
	return nil
}

// Filter narrows [ListFindings]. The zero Filter lists open findings.
type Filter struct {
	// States are the states listed, StateOpen and StateConfirmed where
	// empty; StateUnknown is refused [forgeapi.CodeRequestInvalid] before
	// any request.
	States []State
}

// stateNames is each State's GraphQL spelling
// (ee/app/graphql/types/vulnerability_state_enum.rb at v19.6.3-ee).
var stateNames = map[State]string{StateOpen: "DETECTED", StateConfirmed: "CONFIRMED", StateResolved: "RESOLVED", StateDismissed: "DISMISSED"}

// states is f's states as the documents spell them, nil for the default.
func (f *Filter) states() ([]string, error) {
	if f == nil {
		return nil, nil
	}
	var out []string
	for _, st := range f.States {
		name, ok := stateNames[st]
		if !ok {
			return nil, seam.Invalid(seam.Say("a state outside GitLab's four"))
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// ListFindings is every finding of class in s in filter's states, open ones
// where filter is nil, read to the last page or the 50th; [Findings.Coverage]
// says whether that is all of them. Refusals: a fine-grained denial
// [forgeapi.CodeScopeInsufficient], a scope it cannot see
// [forgeapi.CodeScopeNotVisible], a schema without the fields
// [forgeapi.CodeSchemaRefused], a bad class or state
// [forgeapi.CodeRequestInvalid], a project path GitLab gave to another
// project during the walk [forgeapi.CodeRepoRefStale], a group path given to
// another group [forgeapi.CodeListChanged].
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   POST /api/graphql, the class's document on the project, the group and its subgroups, or the projects on the account's instance security dashboard, with the states asked (DETECTED and CONFIRMED where none) and the class's report types (code SAST, and SARIF from 18.11; dependency DEPENDENCY_SCANNING and CONTAINER_SCANNING; secret SECRET_DETECTION; other DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING and GENERIC, and CONTAINER_SCANNING_FOR_REGISTRY from 17.1), chosen on self-managed GitLab by the instance's version, which is read first where due and whose refusal or failure is answered before any document; 50 findings a page, walked by hasNextPage to the end or the 50th page, with the scope's severity count for the same filters, 1 to 50 requests
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ListFindings:code  GitLab throttle_authenticated_api, estimate 1 (ClassCode)
//	security.ListFindings:dependency  GitLab throttle_authenticated_api, estimate 1 (ClassDependency)
//	security.ListFindings:secret  GitLab throttle_authenticated_api, estimate 1 (ClassSecret)
//	security.ListFindings:other  GitLab throttle_authenticated_api, estimate 1 (ClassOther)
func ListFindings(ctx context.Context, c *forgeapi.Client, s Scope, class Class, filter *Filter) (_ Findings, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	name := class.variant()
	if name == "" {
		return Findings{}, seam.Invalid(seam.Say("no finding class named"))
	}
	err = s.check()
	if err != nil {
		return Findings{}, err
	}
	states, err := filter.states()
	if err != nil {
		return Findings{}, err
	}
	w := walk{x: x, scope: s, states: states, counted: forgeapi.CountUnknown, complete: true}
	// The rows of one scope and class differ by the release that added a
	// field; the seam sends the newest the instance's version admits.
	family := "Findings" + s.rowScope() + strings.ToUpper(name[:1]) + name[1:] + "V"
	var after any
	var sent []string
	for page := range pages {
		at, a, err := w.read(ctx, name, family, after, page)
		if err != nil {
			return Findings{}, err
		}
		next, err := a.Next(at.Vulnerabilities.PageInfo, sent...)
		if err != nil {
			return Findings{}, err
		}
		w.page(page, at)
		if next == "" {
			return w.answer(), nil
		}
		sent, after = append(sent, next), next
	}
	w.complete = false
	return w.answer(), nil
}

// walk is one call's pages, folded.
type walk struct {
	x        *seam.Conn
	group    string
	states   []string
	items    []Finding
	scope    Scope
	project  int64
	counted  int
	complete bool
}

// rowScope is the scope's part of a findings row's name.
func (s Scope) rowScope() string {
	switch {
	case s.instance:
		return "Instance"
	case s.group:
		return "Group"
	}
	return "Project"
}

// read is one page of the walk's scope, after the cursor after, nil for
// the first, and its answer.
func (w *walk) read(ctx context.Context, variant, family string, after any, page int) (*wireScope, seam.Answer, error) {
	d := &seam.Doc{Variant: variant, Newest: family, Vars: map[string]any{"after": after}, Later: page > 0}
	if len(w.states) > 0 {
		d.Slots = map[string][]string{"state": w.states}
	}
	switch {
	case w.scope.instance:
	case !w.scope.group:
		d.Repo = forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: w.scope.path}
		d.RepoForgeID = w.project
	default:
		d.Vars["fullPath"] = w.scope.path
	}
	var out wirePage
	a, err := w.x.Document(ctx, opListFindings, d, &out)
	if err != nil {
		return nil, a, err
	}
	switch {
	case w.scope.instance && out.Vulnerabilities == nil:
		return nil, a, a.Refuse(forgeapi.CodeScopeNotVisible, seam.Say("the instance security dashboard is not visible to the credential"))
	case w.scope.instance:
		at := &wireScope{Vulnerabilities: *out.Vulnerabilities}
		if out.Dashboard != nil {
			at.Count = out.Dashboard.Count
		}
		return at, a, nil
	case !w.scope.group:
		// The seam refuses a later page naming another project than the
		// first page's, through the repository id sent with it.
		w.project, _ = strconv.ParseInt(strings.TrimPrefix(out.Project.ID, "gid://gitlab/Project/"), 10, 64)
		return out.Project, a, nil
	case out.Group == nil:
		return nil, a, a.Refuse(forgeapi.CodeScopeNotVisible, seam.Say("no group at this path is visible to the credential"))
	case out.Group.ID == "":
		return nil, a, a.Refuse(forgeapi.CodeValidation, seam.Say("the document answered a group without its id"))
	case w.group == "":
		w.group = out.Group.ID
	case out.Group.ID != w.group:
		return nil, a, a.Changed(seam.Say("GitLab gave this path to another group during the walk; read the findings again"))
	}
	return out.Group, a, nil
}

// page folds one page: its nodes, and its count, which must equal the
// first page's for the answer to be whole.
func (w *walk) page(n int, at *wireScope) {
	count := at.Count.sum()
	switch {
	case n == 0:
		w.counted = count
	case count != w.counted:
		w.complete = false
	}
	for i := range at.Vulnerabilities.Nodes {
		w.items = append(w.items, w.finding(&at.Vulnerabilities.Nodes[i]))
	}
}

// answer is the walk's answer, whole only where w.complete holds and the
// count matches the rows.
func (w *walk) answer() Findings {
	f := Findings{Items: w.items, Counted: w.counted}
	if w.complete && w.counted == len(w.items) {
		f.Coverage = CoverageComplete
	}
	return f
}

// The enumerations' GraphQL spellings
// (ee/app/graphql/types/vulnerability_severity_enum.rb,
// vulnerability_state_enum.rb, vulnerability_report_type_enum.rb,
// vulnerabilities/finding_token_status_state_enum.rb and
// ee/app/enums/vulnerabilities/dismissal_reason_enum.rb at v19.6.3-ee).
var (
	severities = map[string]Severity{
		"CRITICAL": SeverityCritical, "HIGH": SeverityHigh, "MEDIUM": SeverityMedium,
		"LOW": SeverityLow, "INFO": SeverityInfo, "UNKNOWN": SeverityUnknown,
	}
	states = map[string]State{
		"DETECTED": StateOpen, "CONFIRMED": StateConfirmed, "RESOLVED": StateResolved, "DISMISSED": StateDismissed,
	}
	reports = map[string]ReportType{
		"SAST": ReportSAST, "DEPENDENCY_SCANNING": ReportDependencyScanning, "CONTAINER_SCANNING": ReportContainerScanning,
		"DAST": ReportDAST, "SECRET_DETECTION": ReportSecretDetection, "COVERAGE_FUZZING": ReportCoverageFuzzing,
		"API_FUZZING": ReportAPIFuzzing, "CLUSTER_IMAGE_SCANNING": ReportClusterImageScanning,
		"CONTAINER_SCANNING_FOR_REGISTRY": ReportContainerScanningForRegistry, "SARIF": ReportSARIF, "GENERIC": ReportGeneric,
	}
	classes = map[ReportType]Class{
		ReportSAST: ClassCode, ReportSARIF: ClassCode, ReportDependencyScanning: ClassDependency,
		ReportContainerScanning: ClassDependency, ReportSecretDetection: ClassSecret, ReportDAST: ClassOther,
		ReportCoverageFuzzing: ClassOther, ReportAPIFuzzing: ClassOther, ReportClusterImageScanning: ClassOther,
		ReportContainerScanningForRegistry: ClassOther, ReportGeneric: ClassOther,
	}
	validities = map[string]Validity{"ACTIVE": ValidityActive, "INACTIVE": ValidityInactive, "UNKNOWN": ValidityUnknown}
	reasons    = map[string]Reason{
		"ACCEPTABLE_RISK": ReasonAcceptableRisk, "FALSE_POSITIVE": ReasonFalsePositive, "MITIGATING_CONTROL": ReasonMitigatingControl,
		"USED_IN_TESTS": ReasonUsedInTests, "NOT_APPLICABLE": ReasonNotApplicable,
	}
	linkKinds = map[string]LinkKind{"RELATED": LinkRelated, "CREATED": LinkCreated}
	mrStates  = map[string]forgeapi.PRState{
		"opened": forgeapi.PRStateOpen, "locked": forgeapi.PRStateOpen, "closed": forgeapi.PRStateClosed, "merged": forgeapi.PRStateMerged,
	}
)

// member is table's member for value, counted and logged as field where
// GitLab sent a value outside it.
func member[T comparable](x *seam.Conn, table map[string]T, field seam.Words, value string) T {
	m, ok := table[value]
	if !ok && value != "" {
		x.Unmapped(field, value)
	}
	return m
}

func (w *walk) finding(v *wireVulnerability) Finding {
	x := w.x
	f := Finding{
		DetectedAt: v.DetectedAt, UpdatedAt: zero(v.UpdatedAt), ConfirmedAt: zero(v.ConfirmedAt),
		ResolvedAt: zero(v.ResolvedAt), DismissedAt: zero(v.DismissedAt), DueDate: day(x, v.DueDate),
		ConfirmedBy: v.ConfirmedBy.person(), ResolvedBy: v.ResolvedBy.person(), DismissedBy: v.DismissedBy.person(),
		Repo: forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: v.Project.FullPath},
		ID:   v.ID, Scanner: v.Scanner.Name, Identifier: v.Primary.ExternalID, Title: v.Title, WebURL: v.WebURL,
		StateComment: v.StateComment,
		File:         v.Location.File, Package: v.Location.Dependency.Package.Name, Version: v.Location.Dependency.Version,
		ReportType: member(x, reports, seam.Say("vulnerability report type"), v.ReportType),
		Host:       v.Location.Hostname, RequestPath: v.Location.Path, Param: v.Location.Param, RequestMethod: v.Location.RequestMethod,
		Severity: member(x, severities, seam.Say("vulnerability severity"), v.Severity),
		State:    member(x, states, seam.Say("vulnerability state"), v.State),
		Reason:   member(x, reasons, seam.Say("vulnerability dismissal reason"), v.DismissalReason),
		// A null status is GitLab's answer with validity checks off and
		// to every fine-grained token, so it is unknown, never active.
		Validity:                member(x, validities, seam.Say("vulnerability token status"), v.TokenStatus.status()),
		FalsePositive:           flag(v.FalsePositive),
		ResolvedOnDefaultBranch: v.ResolvedOnDefaultBranch, PresentOnDefaultBranch: v.PresentOnDefaultBranch,
	}
	f.Class = classes[f.ReportType]
	f.StartLine, f.EndLine = line(v.Location.StartLine), line(v.Location.EndLine)
	switch {
	case v.Location.Image != "":
		f.Manifest = v.Location.Image
	case f.Package != "":
		f.Manifest, f.File = f.File, ""
	}
	if f.Class == ClassSecret {
		f.SecretKind = v.Primary.Name
	}
	for _, id := range v.Identifiers {
		f.Identifiers = append(f.Identifiers, Identifier{Type: id.ExternalType, ID: id.ExternalID, Name: id.Name, URL: id.URL})
	}
	for _, s := range v.CVSS {
		f.CVSS = append(f.CVSS, CVSS{Vendor: s.Vendor, Vector: s.Vector, Severity: s.Severity, Version: s.Version, BaseScore: s.BaseScore, OverallScore: s.OverallScore})
	}
	for _, l := range v.IssueLinks.Nodes {
		f.IssueLinks = append(f.IssueLinks, IssueLink{
			Title: l.Issue.Title, WebURL: l.Issue.WebURL, State: l.Issue.State, IID: number(l.Issue.IID),
			Kind: member(x, linkKinds, seam.Say("vulnerability issue link type"), l.LinkType),
		})
	}
	for _, l := range v.External.Nodes {
		e := l.ExternalIssue
		f.External = append(f.External, ExternalIssueLink{Tracker: e.Tracker, Reference: e.Reference, Title: e.Title, Status: e.Status, WebURL: e.WebURL})
	}
	more := !v.IssueLinks.PageInfo.Ends() || !v.External.PageInfo.Ends()
	var mrs []wireMR
	if m := v.MergeRequests; m != nil {
		mrs, more = m.Nodes, more || !m.PageInfo.Ends()
	}
	if v.MergeRequest != nil {
		mrs = append(mrs, *v.MergeRequest)
	}
	for _, m := range mrs {
		f.MergeRequests = append(f.MergeRequests, LinkedMR{
			Title: m.Title, WebURL: m.WebURL, IID: number(m.IID),
			State: member(x, mrStates, seam.Say("merge request state"), m.State),
		})
	}
	f.MoreLinks = more
	return f
}

func zero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// day is an ISO 8601 date, zero where none was sent or it is no date.
func day(x *seam.Conn, s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		x.Unmapped(seam.Say("vulnerability due date"), s)
	}
	return t
}

func flag(b *bool) Flag {
	switch {
	case b == nil:
		return FlagUnknown
	case *b:
		return FlagYes
	}
	return FlagNo
}

// line is a location's line, which GitLab's schema types as a String; 0
// where it sent none.
func line(s *string) int {
	if s == nil {
		return 0
	}
	n, err := strconv.Atoi(*s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// number is an iid GitLab's schema types as a String.
func number(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
