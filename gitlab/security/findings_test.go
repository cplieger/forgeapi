package security_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

func TestACountMatchingEveryRowIsComplete(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"), sast(project.Selector, "LOW"), sast(project.Selector, "CRITICAL"))
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 3 || got.Coverage != security.CoverageComplete || got.Counted != 3 {
		t.Errorf("ListFindings = %d rows, coverage %v, counted %d; want 3, complete, 3", len(got.Items), got.Coverage, got.Counted)
	}
}

func TestACountOfZeroIsACleanZero(t *testing.T) {
	f := instance(t)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 0 || got.Coverage != security.CoverageComplete || got.Counted != 0 {
		t.Errorf("ListFindings = %+v, want no rows, complete, counted 0", got)
	}
}

// An empty connection with a null count is GitLab's answer below Ultimate
// and to a fine-grained token without Vulnerability: Read.
func TestAnEmptyAnswerWithANullCountIsNeverAZero(t *testing.T) {
	for _, tc := range []struct {
		set  func(*gitlabtest.Fake)
		name string
	}{
		{name: "below_ultimate", set: func(f *gitlabtest.Fake) { f.Security.SetBelowUltimate(true) }},
		{name: "fine_grained_without_read", set: func(f *gitlabtest.Fake) { f.Security.SetFineGrained(true, false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := instance(t, sast(project.Selector, "HIGH"))
			tc.set(f)
			got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
			if err != nil {
				t.Fatalf("ListFindings = %v", err)
			}
			if len(got.Items) != 0 || got.Coverage != security.CoverageUnknown || got.Counted != forgeapi.CountUnknown {
				t.Errorf("ListFindings = %+v, want no rows, unknown, CountUnknown", got)
			}
		})
	}
}

func TestRowsWithANullCountAreIncomplete(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"), sast(project.Selector, "LOW"))
	f.Security.SetFineGrained(true, true)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 2 || got.Coverage != security.CoverageUnknown || got.Counted != forgeapi.CountUnknown {
		t.Errorf("ListFindings = %d rows, %v, counted %d; want 2, unknown, CountUnknown", len(got.Items), got.Coverage, got.Counted)
	}
}

func TestACountAboveTheRowsIsIncomplete(t *testing.T) {
	hidden := sast(project.Selector, "MEDIUM")
	hidden.Hidden = true
	f := instance(t, sast(project.Selector, "HIGH"), sast(project.Selector, "LOW"), hidden, hidden, hidden)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 2 || got.Coverage != security.CoverageUnknown || got.Counted != 5 {
		t.Errorf("ListFindings = %d rows, %v, counted %d; want 2, unknown, 5", len(got.Items), got.Coverage, got.Counted)
	}
}

func TestAFineGrainedDenialNamesThePermission(t *testing.T) {
	f := instance(t)
	f.Answer(document, http.StatusOK, nil, `{"data":{"project":null},"errors":[{"message":"Access denied: This operation requires a fine-grained personal access token with the following project permissions: [Vulnerability: Read].","locations":[{"line":2,"column":3}],"path":["project"]}]}`)
	_, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	e := asError(t, err)
	if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || !slices.Equal(e.Needs, []string{"Vulnerability: Read"}) {
		t.Errorf("ListFindings = %v (%v, %s, needs %v), want forbidden, scope insufficient, Vulnerability: Read", e, e.Kind, e.Code, e.Needs)
	}
}

func TestAScopeNoDocumentFindsIsNotVisible(t *testing.T) {
	f := instance(t)
	for _, s := range []struct {
		scope security.Scope
		name  string
	}{
		{name: "project", scope: security.ProjectScope(forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/gone"})},
		{name: "group", scope: security.GroupScope("elsewhere")},
	} {
		t.Run(s.name, func(t *testing.T) {
			_, err := security.ListFindings(t.Context(), f.Client(t, token), s.scope, security.ClassCode, nil)
			if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeScopeNotVisible {
				t.Errorf("ListFindings = %v, want not found, scope not visible", e)
			}
		})
	}
}

func TestCommunityEditionRefusesTheSchema(t *testing.T) {
	t.Run("the_document_as_built", func(t *testing.T) {
		f := instance(t)
		f.SetMetadata("19.6.3", "2fa7bc5d", false)
		_, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassDependency, nil)
		e := asError(t, err)
		if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeSchemaRefused {
			t.Fatalf("ListFindings = %v, want unsupported, schema refused", e)
		}
		for _, said := range []string{"Field 'vulnerabilities' doesn't exist on type 'Project'", "Variable $after is declared by"} {
			if !strings.Contains(e.Evidence.Detail, said) {
				t.Errorf("Evidence.Detail = %q, want it quoting %q", e.Evidence.Detail, said)
			}
		}
	})
	// A document typing a variable with an Enterprise enum adds
	// variableRequiresValidType
	// (lib/graphql/static_validation/rules/variables_are_input_types.rb).
	t.Run("an_enterprise_typed_variable", func(t *testing.T) {
		f := instance(t)
		f.Answer(document, http.StatusOK, nil, `{"errors":[`+
			`{"message":"VulnerabilityState isn't a defined input type (on $state)","extensions":{"code":"variableRequiresValidType","typeName":"VulnerabilityState","variableName":"state"}},`+
			`{"message":"Field 'vulnerabilities' doesn't exist on type 'Project'","extensions":{"code":"undefinedField","typeName":"Project","fieldName":"vulnerabilities"}}]}`)
		_, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassDependency, nil)
		if e := asError(t, err); e.Code != forgeapi.CodeSchemaRefused || !strings.Contains(e.Evidence.Detail, "isn't a defined input type") {
			t.Errorf("ListFindings = %v (detail %q), want schema refused quoting the entry", e, e.Evidence.Detail)
		}
	})
	t.Run("another_entry_beside_them", func(t *testing.T) {
		f := instance(t)
		f.Answer(document, http.StatusOK, nil, `{"errors":[{"message":"Field 'vulnerabilities' doesn't exist on type 'Project'","extensions":{"code":"undefinedField"}},{"message":"Internal server error"}]}`)
		_, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassDependency, nil)
		if e := asError(t, err); e.Code == forgeapi.CodeSchemaRefused {
			t.Errorf("ListFindings = %v, want no schema refusal for an entry without a validation code", e)
		}
	})
}

func TestAFailureOnALaterPageFailsTheWalk(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"), sast(project.Selector, "LOW"))
	f.Security.SetPageSize(1)
	f.Security.AfterPage = func(int) { f.Answer(document, http.StatusBadGateway, nil, `{"message":"502 Bad Gateway"}`) }
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	e := asError(t, err)
	if !e.Retryable || len(got.Items) != 0 {
		t.Errorf("ListFindings = (%d rows, %v), want no rows and a retryable error", len(got.Items), e)
	}
	if n := len(documents(f, 0)); n != 2 {
		t.Errorf("sent %d documents, want 2", n)
	}
}

func TestAnEmptyPageWithMoreToReadIsNotTheEnd(t *testing.T) {
	hidden := sast(project.Selector, "HIGH")
	hidden.Hidden = true
	f := instance(t, hidden, hidden, sast(project.Selector, "LOW"))
	f.Security.SetPageSize(2)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 1 || got.Items[0].Severity != security.SeverityLow {
		t.Errorf("ListFindings = %+v, want the second page's finding", got.Items)
	}
	if n := len(documents(f, 0)); n != 2 {
		t.Errorf("sent %d documents, want 2", n)
	}
}

// A finding added after the first page and fixed after the second leaves
// as many rows as the first count, which is still no proof.
func TestACountChangingMidWalkIsIncomplete(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"), sast(project.Selector, "LOW"))
	f.Security.SetPageSize(1)
	added := sast(project.Selector, "INFO")
	added.ID = 99
	f.Security.AfterPage = func(page int) {
		switch page {
		case 0:
			f.Security.Add(&added)
		case 1:
			f.Security.Delete(added.ID)
		}
	}
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if got.Coverage != security.CoverageUnknown {
		t.Errorf("Coverage = %v, want unknown once the count moved", got.Coverage)
	}
}

func TestAWalkStopsAtFiftyPages(t *testing.T) {
	var vs []gitlabtest.Vulnerability
	for range 51 {
		vs = append(vs, sast(project.Selector, "LOW"))
	}
	f := instance(t, vs...)
	f.Security.SetPageSize(1)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 50 || got.Coverage != security.CoverageUnknown || got.Counted != 51 {
		t.Errorf("ListFindings = %d rows, %v, counted %d; want 50, unknown, 51", len(got.Items), got.Coverage, got.Counted)
	}
	if n := len(documents(f, 0)); n != 50 {
		t.Errorf("sent %d documents, want 50", n)
	}
}

// The tiers each field's release adds: SARIF from 18.11
// (ee/app/models/concerns/ee/enums/vulnerability.rb:16 at v18.11.0-ee),
// findingTokenStatus from 18.1, cvss from 16.9, mergeRequests from 18.4 and
// dueDate from 18.11 (ee/app/graphql/types/vulnerability_type.rb at each
// tag and absent at the one before).
func TestTheVersionChoosesTheDocument(t *testing.T) {
	for _, tc := range []struct {
		version string
		types   string
		selects []string
		omits   []string
		class   security.Class
	}{
		{version: "18.10.2-ee", class: security.ClassCode, types: "SAST", selects: []string{" cvss ", " mergeRequests"}, omits: []string{" dueDate"}},
		{version: "18.11.0-ee", class: security.ClassCode, types: "SAST, SARIF", selects: []string{" dueDate"}},
		{version: "18.0.1-ee", class: security.ClassSecret, types: "SECRET_DETECTION", omits: []string{" findingTokenStatus ", " mergeRequests"}},
		{version: "18.1.0-ee", class: security.ClassSecret, types: "SECRET_DETECTION", selects: []string{" findingTokenStatus "}},
		{version: "16.8.0-ee", class: security.ClassDependency, types: "DEPENDENCY_SCANNING, CONTAINER_SCANNING", omits: []string{" cvss ", " mergeRequests"}},
		{version: "16.9.0-ee", class: security.ClassDependency, types: "DEPENDENCY_SCANNING, CONTAINER_SCANNING", selects: []string{" cvss "}},
	} {
		t.Run(tc.version+"_"+tc.types, func(t *testing.T) {
			f := instance(t)
			f.SetMetadata(tc.version, "abc123", true)
			if _, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), tc.class, nil); err != nil {
				t.Fatalf("ListFindings = %v; the instance refuses a document newer than its release", err)
			}
			docs := documents(f, 0)
			if len(docs) != 1 {
				t.Fatalf("sent %d documents, want 1", len(docs))
			}
			q := sentQuery(t, docs[0])
			if got := reportTypes(q); got != tc.types {
				t.Errorf("reportType = [%s], want [%s]", got, tc.types)
			}
			for _, s := range tc.selects {
				if !strings.Contains(q, s) {
					t.Errorf("the document omits %q", s)
				}
			}
			for _, s := range tc.omits {
				if strings.Contains(q, s) {
					t.Errorf("the document selects %q", s)
				}
			}
		})
	}
}

func TestTheVersionIsReadOnceBeforeTheFirstDocument(t *testing.T) {
	f := instance(t)
	c := f.Client(t, token)
	for _, class := range []security.Class{security.ClassCode, security.ClassSecret} {
		if _, err := security.ListFindings(t.Context(), c, security.ProjectScope(project), class, nil); err != nil {
			t.Fatalf("ListFindings = %v", err)
		}
	}
	got := f.Requests()
	if f.Sent(metadata) != 1 || got[0].Route != metadata {
		t.Errorf("sent %v, want one version read, first", got)
	}
}

func TestAHeldVersionRefusalAnswersBeforeAnyDocument(t *testing.T) {
	for _, tc := range []struct {
		set   func(*gitlabtest.Fake)
		check func(*testing.T, *forgeapi.Error)
		name  string
	}{
		{name: "refused", set: func(f *gitlabtest.Fake) { f.RefuseMetadata(true) }, check: func(t *testing.T, e *forgeapi.Error) {
			if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || !slices.Equal(e.Needs, []string{"Metadata: Read"}) {
				t.Errorf("error = %v (needs %v), want forbidden needing Metadata: Read", e, e.Needs)
			}
		}},
		{name: "failed", set: func(f *gitlabtest.Fake) { f.SetMetadataStatus(http.StatusServiceUnavailable) }, check: func(t *testing.T, e *forgeapi.Error) {
			if !e.Retryable {
				t.Errorf("error = %v, want retryable", e)
			}
		}},
	} {
		for _, class := range []security.Class{security.ClassCode, security.ClassDependency, security.ClassSecret} {
			t.Run(tc.name+"_"+classNames[class], func(t *testing.T) {
				f := instance(t)
				tc.set(f)
				_, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), class, nil)
				tc.check(t, asError(t, err))
				if n := len(documents(f, 0)); n != 0 {
					t.Errorf("sent %d documents, want none", n)
				}
			})
		}
	}
}

func TestAnUnknownClassIsRefusedBeforeAnyRequest(t *testing.T) {
	f := instance(t)
	_, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassUnknown, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
		t.Errorf("ListFindings = %v, want request invalid", e)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}

func TestAnUncheckedSecretIsNeverActive(t *testing.T) {
	secret := func(status string) gitlabtest.Vulnerability {
		return gitlabtest.Vulnerability{
			Project: project.Selector, Title: "GitLab personal access token", Severity: "CRITICAL", State: "DETECTED",
			ReportType: "SECRET_DETECTION", Scanner: "Gitleaks", PrimaryID: "gitlab_personal_access_token",
			PrimaryName: "GitLab personal access token", File: "config.yml", StartLine: 3, EndLine: 3, TokenStatus: status, DetectedAt: detected,
		}
	}
	for _, tc := range []struct {
		name        string
		want        []security.Validity
		fineGrained bool
	}{
		{name: "classic", want: []security.Validity{security.ValidityUnknown, security.ValidityActive}},
		{name: "fine_grained_with_read", fineGrained: true, want: []security.Validity{security.ValidityUnknown, security.ValidityUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := instance(t, secret(""), secret("ACTIVE"))
			f.Security.SetFineGrained(tc.fineGrained, true)
			got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassSecret, nil)
			if err != nil {
				t.Fatalf("ListFindings = %v", err)
			}
			var validity []security.Validity
			for _, item := range got.Items {
				validity = append(validity, item.Validity)
			}
			if !slices.Equal(validity, tc.want) {
				t.Errorf("validity = %v, want %v", validity, tc.want)
			}
			if len(got.Items) > 0 && got.Items[0].SecretKind != "GitLab personal access token" {
				t.Errorf("SecretKind = %q, want the identifier's name", got.Items[0].SecretKind)
			}
		})
	}
}

func TestAGroupReadsEveryProjectBelowIt(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"), sast("group/sub/lib", "LOW"), sast("other/app", "LOW"))
	f.AddProject(&gitlabtest.Project{ID: 8, Path: "group/sub/lib", Name: "lib", Visibility: "private", AccessLevel: 40})
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.GroupScope("group"), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	var repos []string
	for _, item := range got.Items {
		repos = append(repos, item.Repo.Selector)
	}
	if !slices.Equal(repos, []string{project.Selector, "group/sub/lib"}) || got.Coverage != security.CoverageComplete {
		t.Errorf("ListFindings = %v, %v; want both of the group's projects, complete", repos, got.Coverage)
	}
}

func TestAFindingCarriesWhatGitLabSends(t *testing.T) {
	v := sast(project.Selector, "HIGH")
	v.State, v.ConfirmedBy, v.StateComment = "CONFIRMED", "alice", "seen in review"
	v.ConfirmedAt = detected.Add(time.Hour)
	v.UpdatedAt = detected.Add(2 * time.Hour)
	v.DueDate = time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	dep := gitlabtest.Vulnerability{
		Project: project.Selector, Title: "lodash prototype pollution", Severity: "MEDIUM", State: "DETECTED",
		ReportType: "DEPENDENCY_SCANNING", Scanner: "Gemnasium", PrimaryID: "CVE-2021-23337", PrimaryName: "CVE-2021-23337",
		File: "package-lock.json", Package: "lodash", PackageVersion: "4.17.20", DetectedAt: detected,
	}
	image := gitlabtest.Vulnerability{
		Project: project.Selector, Title: "openssl", Severity: "LOW", State: "DETECTED", ReportType: "CONTAINER_SCANNING",
		Scanner: "Trivy", PrimaryID: "CVE-2024-0001", Image: "registry.example/app:1", Package: "openssl", PackageVersion: "3.0.1", DetectedAt: detected,
	}
	f := instance(t, v, dep, image)
	c := f.Client(t, token)
	code, err := security.ListFindings(t.Context(), c, security.ProjectScope(project), security.ClassCode, nil)
	if err != nil || len(code.Items) != 1 {
		t.Fatalf("ListFindings(code) = (%+v, %v)", code, err)
	}
	got := code.Items[0]
	if got.Class != security.ClassCode || got.State != security.StateConfirmed || got.Severity != security.SeverityHigh {
		t.Errorf("class, state, severity = %v, %v, %v; want code, confirmed, high", got.Class, got.State, got.Severity)
	}
	if got.File != "app/db.go" || got.StartLine != 12 || got.EndLine != 14 || got.Identifier != "CWE-89" || got.Scanner != "Semgrep" {
		t.Errorf("location and identifier = %q %d-%d %q %q", got.File, got.StartLine, got.EndLine, got.Identifier, got.Scanner)
	}
	if !got.DetectedAt.Equal(detected) || !got.ConfirmedAt.Equal(v.ConfirmedAt) || !got.UpdatedAt.Equal(v.UpdatedAt) || !got.DueDate.Equal(v.DueDate) {
		t.Errorf("times = %v %v %v %v", got.DetectedAt, got.ConfirmedAt, got.UpdatedAt, got.DueDate)
	}
	if got.ConfirmedBy == nil || got.ConfirmedBy.Username != "alice" || got.ConfirmedBy.ID != 1 || got.StateComment != "seen in review" {
		t.Errorf("ConfirmedBy, StateComment = %+v, %q", got.ConfirmedBy, got.StateComment)
	}
	if got.ID != "gid://gitlab/Vulnerability/"+strings.TrimPrefix(got.ID, "gid://gitlab/Vulnerability/") || got.Repo != project {
		t.Errorf("ID, Repo = %q, %+v", got.ID, got.Repo)
	}
	if len(got.Identifiers) != 1 || got.Identifiers[0].ID != "CWE-89" || got.Identifiers[0].Type != "cwe" {
		t.Errorf("Identifiers = %+v", got.Identifiers)
	}
	deps, err := security.ListFindings(t.Context(), c, security.ProjectScope(project), security.ClassDependency, nil)
	if err != nil || len(deps.Items) != 2 {
		t.Fatalf("ListFindings(dependency) = (%+v, %v)", deps, err)
	}
	for i, want := range []struct{ pkg, version, manifest, file string }{
		{"lodash", "4.17.20", "package-lock.json", ""},
		{"openssl", "3.0.1", "registry.example/app:1", ""},
	} {
		if g := deps.Items[i]; g.Package != want.pkg || g.Version != want.version || g.Manifest != want.manifest || g.File != want.file {
			t.Errorf("dependency %d = %q %q %q %q, want %+v", i, g.Package, g.Version, g.Manifest, g.File, want)
		}
	}
}

// The matched secret can sit in a finding's free-text fields and its code;
// no document selects them, and an answer carrying them anyway reaches no
// output.
func TestAPlantedSecretNeverReachesAFinding(t *testing.T) {
	const planted = "glpat-PLANTEDSECRETVALUE0001" // gitleaks:allow
	f := instance(t)
	f.Answer(document, http.StatusOK, nil, `{"data":{"project":{"id":"gid://gitlab/Project/7","fullPath":"group/app",`+
		`"vulnerabilitySeveritiesCount":{"critical":1,"high":0,"medium":0,"low":0,"info":0,"unknown":0},`+
		`"vulnerabilities":{"pageInfo":{"hasNextPage":false,"endCursor":"x"},"nodes":[{"id":"gid://gitlab/Vulnerability/9",`+
		`"title":"GitLab personal access token","severity":"CRITICAL","state":"DETECTED","reportType":"SECRET_DETECTION","detectedAt":"2026-11-30T08:00:00Z",`+
		`"description":"`+planted+`","descriptionHtml":"`+planted+`","solution":"`+planted+`","details":[{"value":"`+planted+`"}],`+
		`"latestSecurityReportFinding":{"raw":"`+planted+`"},"notes":"`+planted+`","discussions":"`+planted+`","secret":"`+planted+`",`+
		`"project":{"fullPath":"group/app"},"scanner":{"name":"Gitleaks"},"primaryIdentifier":{"externalId":"gitlab_personal_access_token","name":"GitLab personal access token"},`+
		`"location":{"file":"config.yml","startLine":"3","endLine":"3","raw":"`+planted+`"}}]}}}}`)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassSecret, nil)
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("ListFindings = (%+v, %v)", got, err)
	}
	if s := fmtAll(got); strings.Contains(s, "PLANTED") {
		t.Errorf("the finding carries the planted secret: %s", s)
	}
}

// A value outside the enums GitLab's schema declares at the pin
// (vulnerability_state_enum.rb, dismissal_reason_enum.rb:13-17,
// vulnerability/issue_link_type_enum.rb) reads as the member's unknown.
func TestAValueOutsideGitLabsEnumsIsUnknown(t *testing.T) {
	f := instance(t)
	f.Answer(document, http.StatusOK, nil, `{"data":{"project":{"id":"gid://gitlab/Project/7","fullPath":"group/app",`+
		`"vulnerabilitySeveritiesCount":{"critical":0,"high":1,"medium":0,"low":0,"info":0,"unknown":0},`+
		`"vulnerabilities":{"pageInfo":{"hasNextPage":false,"endCursor":"x"},"nodes":[{"id":"gid://gitlab/Vulnerability/9",`+
		`"title":"t","severity":"HIGH","state":"ARCHIVED","reportType":"SAST","detectedAt":"2026-11-30T08:00:00Z","dismissalReason":"LATER",`+
		`"project":{"fullPath":"group/app"},"scanner":{"name":"Semgrep"},"primaryIdentifier":{"externalId":"CWE-89","name":"CWE-89"},"location":{"file":"a.go"},`+
		`"issueLinks":{"pageInfo":{"hasNextPage":true},"nodes":[{"linkType":"BLOCKS","issue":{"iid":"4","title":"i","state":"opened","webUrl":"u"}}]}}]}}}}`)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("ListFindings = (%+v, %v)", got, err)
	}
	item := got.Items[0]
	if item.State != security.StateUnknown || item.Reason != security.ReasonUnknown {
		t.Errorf("State, Reason = %v, %v; want unknown", item.State, item.Reason)
	}
	if len(item.IssueLinks) != 1 || item.IssueLinks[0].Kind != security.LinkUnknown || item.IssueLinks[0].IID != 4 || !item.MoreLinks {
		t.Errorf("IssueLinks, MoreLinks = %+v, %v; want one unknown link, iid 4, more", item.IssueLinks, item.MoreLinks)
	}
}

// linksAnswer is a project's findings answer holding one finding whose issue
// links, external issue links and merge requests answer those positions.
func linksAnswer(issues, external, mrs string) string {
	return `{"data":{"project":{"id":"gid://gitlab/Project/7","fullPath":"group/app",` +
		`"vulnerabilitySeveritiesCount":{"critical":0,"high":1,"medium":0,"low":0,"info":0,"unknown":0},` +
		`"vulnerabilities":{"pageInfo":{"hasNextPage":false,"endCursor":"x"},"nodes":[{"id":"gid://gitlab/Vulnerability/9",` +
		`"title":"t","severity":"HIGH","state":"DETECTED","reportType":"SAST","detectedAt":"2026-11-30T08:00:00Z",` +
		`"project":{"fullPath":"group/app"},"scanner":{"name":"Semgrep"},"primaryIdentifier":{"externalId":"CWE-89","name":"CWE-89"},"location":{"file":"a.go"},` +
		`"issueLinks":{"pageInfo":` + issues + `,"nodes":[{"linkType":"RELATED","issue":{"iid":"4","title":"i","state":"opened","webUrl":"u"}}]},` +
		`"externalIssueLinks":{"pageInfo":` + external + `,"nodes":[]},"mergeRequests":{"pageInfo":` + mrs + `,"nodes":[]}}]}}}}`
}

// A link list is whole only on the hasNextPage false its answer wrote
// (Relay's PageInfo), and before 18.4 the document selects no merge request
// connection (vulnerability_type.rb at v18.3.0-ee), so none is waited on.
func TestMoreLinksIsSetUnlessEverySelectedLinkListEnds(t *testing.T) {
	const ends, unstated = `{"hasNextPage":false}`, `{"endCursor":"l1"}`
	answer := func(body string) func(f *gitlabtest.Fake) {
		return func(f *gitlabtest.Fake) { f.Answer(document, http.StatusOK, nil, body) }
	}
	for _, x := range []struct {
		set  func(f *gitlabtest.Fake)
		name string
		more bool
	}{
		{name: "every_list_ends", set: func(*gitlabtest.Fake) {}},
		{name: "before_18_4_both_selected_lists_end", set: func(f *gitlabtest.Fake) { f.SetMetadata("18.3.2-ee", "abc123", true) }},
		{name: "issue_links_that_do_not_say_they_end", more: true, set: answer(linksAnswer(unstated, ends, ends))},
		{name: "external_issue_links_that_do_not_say_they_end", more: true, set: answer(linksAnswer(ends, unstated, ends))},
		{name: "merge_requests_that_do_not_say_they_end", more: true, set: answer(linksAnswer(ends, ends, unstated))},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := instance(t, sast(project.Selector, "HIGH"))
			x.set(f)
			got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
			if err != nil || len(got.Items) != 1 {
				t.Fatalf("ListFindings = (%+v, %v), want one finding", got, err)
			}
			if got.Items[0].MoreLinks != x.more {
				t.Errorf("MoreLinks = %v, want %v", got.Items[0].MoreLinks, x.more)
			}
		})
	}
}
