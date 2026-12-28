package security

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The spec rows each class sends.
const rowRole = "GET /repos/{owner}/{repo}"

// variant is c's spec variant suffix, "" for ClassUnknown.
func (c Class) variant() string {
	switch c {
	case ClassCode:
		return "code"
	case ClassDependency:
		return "dependency"
	case ClassSecret:
		return "secret"
	case ClassUnknown:
	}
	return ""
}

// list and one are c's list and single-alert rows.
func (c Class) list() string {
	return "GET /repos/{owner}/{repo}/" + map[Class]string{
		ClassCode: "code-scanning", ClassDependency: "dependabot", ClassSecret: "secret-scanning",
	}[c] + "/alerts"
}

func (c Class) one() string { return c.list() + "/{alert_number}" }

// query is what every read of c sends beside its route: a secret read asks
// GitHub to leave the secret out.
func (c Class) query() url.Values {
	if c == ClassSecret {
		return url.Values{"hide_secret": {valueTrue}}
	}
	return url.Values{}
}

// valueTrue is GitHub's spelling of a true query value.
const valueTrue = "true"

// errAnswered stops a list page whose answer is a refusal the call reads
// itself.
var errAnswered = errors.New("security: the page answered a refusal")

// ListFindings is one page, at most 100, of repo's findings of class under
// filter, a nil one read as the zero [Filter], the filter held in its
// continuation. An alert with no positive number is skipped. ClassUnknown is
// [forgeapi.CodeRequestInvalid] before any request, and a filter member below
// its GHES floor [forgeapi.CodeCapabilityUnsupported] before the alert-list
// request. A 403 or 404 that is not a limit answers as the package doc says.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/code-scanning/alerts, GET /repos/{owner}/{repo}/dependabot/alerts or GET /repos/{owner}/{repo}/secret-scanning/alerts?hide_secret=true, by the class, with the filter's state, open by default, and its other filters; on a 403 that is not a limit, or code scanning's 404, then GET /repos/{owner}/{repo}, whose permissions name the account's role; the Dependabot list pages by GitHub's after cursor, so its continuation records no page bound and resumes under any, where the other two record theirs; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ListFindings:code  GitHub core, estimate 1, 1 point (ClassCode)
//	security.ListFindings:dependency  GitHub core, estimate 1, 1 point (ClassDependency)
//	security.ListFindings:secret  GitHub core, estimate 1, 1 point (ClassSecret)
func ListFindings(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, class Class, filter *Filter, opts ...forgeapi.ListOption) (_ forgeapi.Page[Finding], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if class.variant() == "" {
		return forgeapi.Page[Finding]{}, seam.Invalid(seam.Say("no alert class named"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return forgeapi.Page[Finding]{}, err
	}
	if filter == nil {
		filter = &Filter{}
	}
	query, floored, err := filter.query(class)
	if err != nil {
		return forgeapi.Page[Finding]{}, err
	}
	if refused := requireMembers(ctx, x, floored); refused != nil {
		return forgeapi.Page[Finding]{}, refused
	}
	var problem wireProblem
	call := &seam.Call{Variant: class.variant(), Segments: segments, Query: query, Answers: []int{http.StatusForbidden}, Problem: &problem}
	if class != ClassDependency {
		call.Answers = append(call.Answers, http.StatusNotFound)
	}
	repo.Family = forgeapi.FamilyGitHub
	var refused seam.Answer
	var page forgeapi.Page[Finding]
	switch class {
	case ClassCode:
		page, err = listOf(ctx, x, call, opts, &refused, func(w *wireCodeAlert) Finding { return codeFinding(x, repo, w) })
	case ClassDependency:
		page, err = listOf(ctx, x, call, opts, &refused, func(w *wireDependabotAlert) Finding { return dependabotFinding(x, repo, w) })
	default:
		page, err = listOf(ctx, x, call, opts, &refused, func(w *wireSecretAlert) Finding { return secretFinding(x, repo, w) })
	}
	if errors.Is(err, errAnswered) {
		_, err = refusal(class, segments, refused, problem.Message, false, func(call *seam.Call, into any) error {
			_, read := x.Read(ctx, opListFindings, call, into)
			return read
		})
	}
	return page, err
}

// listOf is one page of call's list, each alert decoded by decode; an
// answer at a status call lists is held in refused and stops the page with
// errAnswered.
func listOf[W any](ctx context.Context, x *seam.Conn, call *seam.Call, opts []forgeapi.ListOption, refused *seam.Answer, decode func(*W) Finding) (forgeapi.Page[Finding], error) {
	return seam.List(ctx, x, opListFindings, call, opts, func(a seam.Answer, w *[]W) (seam.Rows[Finding], error) {
		if a.Status >= http.StatusBadRequest {
			*refused = a
			return seam.Rows[Finding]{}, errAnswered
		}
		rows := make([]Finding, 0, len(*w))
		for i := range *w {
			if f := decode(&(*w)[i]); f.ID != "" {
				rows = append(rows, f)
			}
		}
		return seam.Rows[Finding]{Items: rows, Answered: len(*w)}, nil
	})
}

// refusal is answer a, a 403 or 404 a read or write of class listed, as
// its error, or on an addressed read the presence a 404 proves; read sends
// the role read under the caller's own operation.
func refusal(class Class, segments []string, a seam.Answer, message string, addressed bool, read func(*seam.Call, any) error) (Presence, error) {
	if err := outright(class, a, message); err != nil {
		return PresenceUnknown, err
	}
	// GitHub states a secondary limit by a 403's message alone, which the
	// base's mapping reads as the limit it is.
	var base error
	if a.Status == http.StatusForbidden {
		base = a.Refused()
		if e, ok := errors.AsType[*forgeapi.Error](base); ok && e.Kind == forgeapi.KindRateLimited {
			return PresenceUnknown, base
		}
	}
	var w wireRole
	if err := read(&seam.Call{Variant: class.variant(), Row: rowRole, Segments: segments}, &w); err != nil {
		return PresenceUnknown, err
	}
	known := w.Permissions != nil
	if known && !w.holds(class) {
		return PresenceUnknown, a.Refuse(forgeapi.CodeRoleRequired, seam.Say("the account's role on the repository is below the one this class needs"))
	}
	switch {
	case a.Status == http.StatusForbidden && tier(message):
		return PresenceUnknown, a.RefuseQuoting(forgeapi.CodeTierRequired, seam.Say("the repository's plan does not include this class"), message)
	case a.Status == http.StatusForbidden:
		return PresenceUnknown, base
	case !addressed:
		return PresenceUnknown, a.Refuse(forgeapi.CodeAnswerAmbiguous, seam.Say("GitHub answered 404 for the list and did not say why"))
	case known:
		return PresenceGone, nil
	}
	return PresenceUnknown, nil
}

// outright is the refusal that a tells by itself, nil where the account's role
// decides.
func outright(class Class, a seam.Answer, message string) error {
	if off, ok := switchedOff[class][a.Status]; ok && strings.HasPrefix(message, off) {
		return a.Refuse(forgeapi.CodeFeatureOff, seam.Say("the repository has this class of alerts switched off, or was never scanned"))
	}
	if a.Status == http.StatusNotFound && class == ClassSecret {
		return a.Refuse(forgeapi.CodeAnswerAmbiguous,
			seam.Say("GitHub answers 404 alike for no such alert and for a repository whose alerts it does not show"))
	}
	return nil
}

// holds reports whether the role w names reaches class's: an administrator
// for secrets, the write role GitHub calls push for the others.
func (w *wireRole) holds(class Class) bool {
	p := w.Permissions
	if class == ClassSecret {
		return p.Admin
	}
	return p.Admin || p.Maintain || p.Push
}

// switchedOff is GitHub's answer where a repository has a class of alerts
// switched off or was never scanned, as it read on 28 December 2026. Other
// words, or another status, prove neither.
var switchedOff = map[Class]map[int]string{
	ClassCode: {
		http.StatusForbidden: "Code scanning is not enabled for this repository.",
		http.StatusNotFound:  "no analysis found",
	},
	ClassDependency: {http.StatusForbidden: "Dependabot alerts are disabled for this repository."},
	ClassSecret:     {http.StatusNotFound: "Secret scanning is disabled on this repository."},
}

// tier reports whether a 403's message names the GitHub product the
// repository's plan lacks, as code scanning's 403 does
// (https://docs.github.com/en/rest/code-scanning/code-scanning#list-code-scanning-alerts-for-a-repository).
func tier(message string) bool {
	for _, product := range []string{"Advanced Security", "Code Security", "Secret Protection"} {
		if strings.Contains(message, product) {
			return true
		}
	}
	return false
}

// The enumerations' GitHub spellings.
var (
	states = map[string]State{
		"open": StateOpen, "dismissed": StateDismissed, "fixed": StateFixed,
		"auto_dismissed": StateAutoDismissed, "resolved": StateResolved,
	}
	severities = map[string]Severity{
		"critical": SeverityCritical, "high": SeverityHigh, "medium": SeverityMedium, "low": SeverityLow,
	}
	// ruleSeverities is code scanning's rule severity, read where a rule
	// carries no security severity level.
	ruleSeverities = map[string]Severity{
		"error": SeverityHigh, "warning": SeverityMedium, "note": SeverityLow, "none": SeverityInfo,
	}
	classifications = map[string]Classification{
		"source": ClassificationSource, "generated": ClassificationGenerated, "test": ClassificationTest, "library": ClassificationLibrary,
	}
	scopes        = map[string]DependencyScope{"development": ScopeDevelopment, "runtime": ScopeRuntime}
	relationships = map[string]Relationship{
		"unknown": RelationshipUnknown, "direct": RelationshipDirect, "transitive": RelationshipTransitive, "inconclusive": RelationshipInconclusive,
	}
	advisoryClasses = map[string]AdvisoryClass{"general": AdvisoryGeneral, "malware": AdvisoryMalware}
	validities      = map[string]Validity{"unknown": ValidityUnknown, "active": ValidityActive, "inactive": ValidityInactive}
	codeReasons     = map[string]Reason{
		"false positive": ReasonFalsePositive, "won't fix": ReasonWontFix, "used in tests": ReasonUsedInTests, "mitigated": ReasonMitigated,
	}
	dependabotReasons = map[string]Reason{
		"fix_started": ReasonFixStarted, "inaccurate": ReasonInaccurate, "no_bandwidth": ReasonNoBandwidth,
		"not_used": ReasonNotUsed, "tolerable_risk": ReasonTolerableRisk,
	}
	secretReasons = map[string]Reason{
		"false_positive": ReasonFalsePositive, "wont_fix": ReasonWontFix, "revoked": ReasonRevoked, "used_in_tests": ReasonUsedInTests,
	}
	prStates = map[string]forgeapi.PRState{"open": forgeapi.PRStateOpen, "closed": forgeapi.PRStateClosed, "merged": forgeapi.PRStateMerged}
)

// mapped is raw's member in table, the zero member for "", and raw counted
// and logged under field where table lacks it.
func mapped[T comparable](x *seam.Conn, field seam.Words, table map[string]T, raw string) T {
	v, ok := table[raw]
	if !ok && raw != "" {
		x.Unmapped(field, raw)
	}
	return v
}

func person(x *seam.Conn, w *wireUser) *Person {
	if w == nil || w.Login == "" {
		return nil
	}
	return &Person{Login: w.Login, ID: w.ID, Kind: x.DecodeGitHubActorKind(w.Type)}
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

func alertID(number int) string {
	if number < 1 {
		return ""
	}
	return strconv.Itoa(number)
}

func codeFinding(x *seam.Conn, repo forgeapi.RepoRef, w *wireCodeAlert) Finding {
	severity := mapped(x, seam.Say("code scanning security severity level"), severities, w.Rule.SecuritySeverityLevel)
	if w.Rule.SecuritySeverityLevel == "" {
		severity = mapped(x, seam.Say("code scanning rule severity"), ruleSeverities, w.Rule.Severity)
	}
	f := Finding{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, FixedAt: w.FixedAt, Repo: repo, ID: alertID(w.Number), WebURL: w.HTMLURL,
		Class: ClassCode, Severity: severity, SecurityRated: w.Rule.SecuritySeverityLevel != "",
		State: mapped(x, seam.Say("code scanning alert state"), states, w.State),
		Closure: Closure{
			At: w.DismissedAt, By: person(x, w.DismissedBy), ApprovedBy: person(x, w.ApprovedBy), Comment: w.DismissedComment,
			Reason: mapped(x, seam.Say("code scanning dismissed reason"), codeReasons, w.DismissedReason),
		},
		Assignees: people(x, w.Assignees),
		Tool:      Tool{Name: w.Tool.Name, Version: w.Tool.Version, GUID: w.Tool.GUID},
		Rule: Rule{
			ID: w.Rule.ID, Summary: w.Rule.Description, Name: w.Rule.Name, Description: w.Rule.FullDescription,
			Help: w.Rule.Help, HelpURI: w.Rule.HelpURI, Tags: w.Rule.Tags,
		},
		Instance: instance(x, &w.Instance),
	}
	f.Location = f.Instance.Location
	for i := range w.LinkedPRs {
		pr := &w.LinkedPRs[i]
		f.LinkedPRs = append(f.LinkedPRs, LinkedPR{
			MergedAt: pr.MergedAt, Repo: pr.Repository.FullName, Title: pr.Title, WebURL: pr.HTMLURL, Number: pr.Number,
			State: mapped(x, seam.Say("linked pull request state"), prStates, pr.State), Draft: pr.Draft,
		})
	}
	for i := range w.LinkedIssues {
		is := &w.LinkedIssues[i]
		issue := LinkedIssue{Repo: is.Repository.FullName, Title: is.Title, WebURL: is.HTMLURL, State: is.State, Number: is.Number}
		if is.IssueType != nil {
			issue.Type = is.IssueType.Name
		}
		f.LinkedIssues = append(f.LinkedIssues, issue)
	}
	return f
}

// instance is w as an Instance.
func instance(x *seam.Conn, w *wireInstance) Instance {
	in := Instance{
		Ref: w.Ref, CommitSHA: w.CommitSHA, Category: w.Category, Environment: w.Environment, AnalysisKey: w.AnalysisKey,
		Message: w.Message.Text, State: mapped(x, seam.Say("code scanning instance state"), states, w.State),
		Location: Location{
			Path: w.Location.Path, CommitSHA: w.CommitSHA, WebURL: w.HTMLURL,
			StartLine: w.Location.StartLine, EndLine: w.Location.EndLine,
			StartColumn: w.Location.StartColumn, EndColumn: w.Location.EndColumn,
		},
	}
	for _, raw := range w.Classifications {
		in.Classifications = append(in.Classifications, mapped(x, seam.Say("code scanning classification"), classifications, raw))
	}
	return in
}

func people(x *seam.Conn, ws []wireUser) []Person {
	var out []Person
	for i := range ws {
		if p := person(x, &ws[i]); p != nil {
			out = append(out, *p)
		}
	}
	return out
}

func patched(w *wireVulnerability) string {
	if w.Patched == nil {
		return ""
	}
	return w.Patched.Identifier
}

func cvss(w *wireCVSS) *CVSS {
	if w == nil {
		return nil
	}
	return &CVSS{Vector: w.Vector, Score: w.Score}
}

func float(n *number) *float64 {
	if n == nil {
		return nil
	}
	f := float64(*n)
	return &f
}

func dependabotFinding(x *seam.Conn, repo forgeapi.RepoRef, w *wireDependabotAlert) Finding {
	adv, dep := &w.Advisory, &w.Dependency
	severity := seam.Say("Dependabot advisory severity")
	f := Finding{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, FixedAt: w.FixedAt, AutoDismissedAt: w.AutoDismissedAt,
		Repo: repo, ID: alertID(w.Number), WebURL: w.HTMLURL, Assignees: people(x, w.Assignees),
		Closure: Closure{
			At: w.DismissedAt, By: person(x, w.DismissedBy), Comment: w.DismissedComment,
			Reason: mapped(x, seam.Say("Dependabot dismissed reason"), dependabotReasons, w.DismissedReason),
		},
		Class: ClassDependency, Severity: mapped(x, severity, severities, adv.Severity), SecurityRated: adv.Severity != "",
		State: mapped(x, seam.Say("Dependabot alert state"), states, w.State),
		Tool:  Tool{Name: "Dependabot"},
		Rule:  Rule{ID: adv.GHSA, Summary: adv.Summary, Description: adv.Description},
		Package: Package{
			Ecosystem: dep.Package.Ecosystem, Name: dep.Package.Name, Manifest: dep.ManifestPath, VersionRequirement: dep.VersionRequirement,
			VulnerableRange: w.Vulnerability.Range, PatchedVersion: patched(&w.Vulnerability),
			Scope:        mapped(x, seam.Say("Dependabot dependency scope"), scopes, dep.Scope),
			Relationship: mapped(x, seam.Say("Dependabot dependency relationship"), relationships, dep.Relationship),
		},
		Advisory: Advisory{
			PublishedAt: adv.PublishedAt, UpdatedAt: adv.UpdatedAt, WithdrawnAt: adv.WithdrawnAt,
			CVSSv3: cvss(adv.CVSSSeverities.V3), CVSSv4: cvss(adv.CVSSSeverities.V4),
			CVE: adv.CVE, Description: adv.Description,
			Class: mapped(x, seam.Say("Dependabot advisory classification"), advisoryClasses, adv.Classification),
		},
	}
	if adv.EPSS != nil {
		f.Advisory.EPSSPercentage, f.Advisory.EPSSPercentile = float(adv.EPSS.Percentage), float(adv.EPSS.Percentile)
	}
	for _, c := range adv.CWEs {
		f.Advisory.Weaknesses = append(f.Advisory.Weaknesses, Weakness{ID: c.ID, Name: c.Name})
	}
	for _, id := range adv.Identifiers {
		f.Advisory.Identifiers = append(f.Advisory.Identifiers, Identifier{Type: id.Type, Value: id.Value})
	}
	for _, r := range adv.References {
		f.Advisory.References = append(f.Advisory.References, r.URL)
	}
	for i := range adv.Vulnerabilities {
		v := &adv.Vulnerabilities[i]
		f.Advisory.Vulnerabilities = append(f.Advisory.Vulnerabilities, Vulnerability{
			Ecosystem: v.Package.Ecosystem, Name: v.Package.Name, VulnerableRange: v.Range, PatchedVersion: patched(v),
			Severity: mapped(x, severity, severities, v.Severity),
		})
	}
	return f
}

func secretFinding(x *seam.Conn, repo forgeapi.RepoRef, w *wireSecretAlert) Finding {
	f := Finding{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, Repo: repo, ID: alertID(w.Number), WebURL: w.HTMLURL,
		Closure: Closure{
			At: w.ResolvedAt, By: person(x, w.ResolvedBy), Comment: w.ResolutionComment,
			Reason: mapped(x, seam.Say("secret scanning resolution"), secretReasons, w.Resolution),
		},
		Class: ClassSecret, State: mapped(x, seam.Say("secret scanning alert state"), states, w.State),
		Tool: Tool{Name: "Secret scanning"},
		Rule: Rule{ID: w.SecretType, Summary: w.DisplayName},
		Secret: Secret{
			Kind: w.DisplayName, Provider: w.Provider, ProviderSlug: w.ProviderSlug,
			Validity:       mapped(x, seam.Say("secret scanning validity"), validities, w.Validity),
			PubliclyLeaked: flag(w.PubliclyLeaked), MultiRepo: flag(w.MultiRepo), Base64: flag(w.Base64),
			MoreLocations: w.MoreLocations,
			Bypass: Bypass{
				At: w.BypassedAt, By: person(x, w.BypassedBy), Reviewer: person(x, w.Reviewer),
				ReviewerComment: w.ReviewerComment, RequestComment: w.RequestComment, RequestURL: w.RequestURL,
				Bypassed: flag(w.Bypassed),
			},
		},
	}
	if p := person(x, w.AssignedTo); p != nil {
		f.Assignees = []Person{*p}
	}
	if w.First != nil {
		f.Location = secretLocation(x, w.First)
	}
	return f
}

// secretLocation is w as a Location, its kind told by the member only that
// kind's shape requires.
func secretLocation(x *seam.Conn, w *wireSecretLocation) Location {
	l := Location{
		Path: w.Path, CommitSHA: w.CommitSHA, BlobSHA: w.BlobSHA, WebURL: w.HTMLURL,
		WorkflowRunID: w.WorkflowRunID, JobID: w.JobID,
		StartLine: int(w.StartLine), EndLine: int(w.EndLine), StartColumn: int(w.StartColumn), EndColumn: int(w.EndColumn),
	}
	for _, place := range []struct {
		url  string
		kind LocationKind
	}{
		{w.BlobURL, LocationCommit},
		{w.PageURL, LocationWikiCommit},
		{w.IssueTitleURL, LocationIssueTitle},
		{w.IssueBodyURL, LocationIssueBody},
		{w.IssueCommentURL, LocationIssueComment},
		{w.DiscussionTitleURL, LocationDiscussionTitle},
		{w.DiscussionBodyURL, LocationDiscussionBody},
		{w.DiscussionCommentURL, LocationDiscussionComment},
		{w.PullRequestTitleURL, LocationPullRequestTitle},
		{w.PullRequestBodyURL, LocationPullRequestBody},
		{w.PullRequestCommentURL, LocationPullRequestComment},
		{w.PullRequestReviewURL, LocationPullRequestReview},
		{w.PullRequestReviewCommentURL, LocationPullRequestReviewComment},
	} {
		if place.url != "" {
			l.Kind, l.URL = place.kind, place.url
			if place.kind == LocationCommit {
				l.URL = w.CommitURL
			}
			return l
		}
	}
	switch {
	case w.Path != "":
		l.Kind = LocationActionsLog
	default:
		x.Unmapped(seam.Say("secret scanning location"), "a place of no known shape")
	}
	return l
}
