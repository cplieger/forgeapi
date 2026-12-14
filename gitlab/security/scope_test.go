package security_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

// Expected values: GitLab's VulnerabilityState, Query.vulnerabilities and
// report-type sources at v19.6.3-ee, each cited on the case that reads it.

// stateList is the state list a document sends.
func stateList(query string) string {
	_, rest, _ := strings.Cut(query, "state: [")
	list, _, _ := strings.Cut(rest, "]")
	return list
}

func TestTheFilterSendsTheStatesAsked(t *testing.T) {
	resolved, dismissed := sast(project.Selector, "HIGH"), sast(project.Selector, "LOW")
	resolved.State, dismissed.State = "RESOLVED", "DISMISSED"
	for _, tc := range []struct {
		filter *security.Filter
		name   string
		sent   string
		rows   int
	}{
		{name: "nil", sent: "DETECTED, CONFIRMED", rows: 1},
		{name: "empty", filter: &security.Filter{}, sent: "DETECTED, CONFIRMED", rows: 1},
		{name: "closed", filter: &security.Filter{States: []security.State{security.StateResolved, security.StateDismissed}}, sent: "RESOLVED, DISMISSED", rows: 2},
		{name: "repeated", filter: &security.Filter{States: []security.State{security.StateResolved, security.StateResolved}}, sent: "RESOLVED", rows: 1},
		{name: "all_four", filter: &security.Filter{States: []security.State{security.StateOpen, security.StateConfirmed, security.StateResolved, security.StateDismissed}}, sent: "DETECTED, CONFIRMED, RESOLVED, DISMISSED", rows: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := instance(t, sast(project.Selector, "MEDIUM"), resolved, dismissed)
			got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, tc.filter)
			if err != nil {
				t.Fatalf("ListFindings = %v", err)
			}
			docs := documents(f, 0)
			if len(docs) != 1 {
				t.Fatalf("sent %d documents, want 1", len(docs))
			}
			q := sentQuery(t, docs[0])
			if got := stateList(q); got != tc.sent {
				t.Errorf("state = [%s], want [%s]", got, tc.sent)
			}
			if strings.Count(q, "state: ["+tc.sent+"]") != 2 {
				t.Errorf("the document %q does not filter the count and the list alike", q)
			}
			if len(got.Items) != tc.rows || got.Coverage != security.CoverageComplete {
				t.Errorf("ListFindings = %d rows, %v; want %d, complete", len(got.Items), got.Coverage, tc.rows)
			}
		})
	}
}

func TestAStateOutsideTheFourIsRefusedBeforeAnyRequest(t *testing.T) {
	f := instance(t)
	c := f.Client(t, token)
	n := len(f.Requests())
	_, err := security.ListFindings(t.Context(), c, security.ProjectScope(project), security.ClassCode, &security.Filter{States: []security.State{security.StateUnknown}})
	if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
		t.Errorf("ListFindings = %v, want request_invalid", e)
	}
	if got := f.Requests()[n:]; len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestTheInstanceScopeReadsTheDashboardsProjects(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"), sast("other/app", "LOW"), sast("third/app", "CRITICAL"))
	f.Security.SetDashboard(project.Selector, "third/app")
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.InstanceScope(), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	var repos []string
	for _, item := range got.Items {
		repos = append(repos, item.Repo.Selector)
	}
	if !slices.Equal(repos, []string{project.Selector, "third/app"}) || got.Coverage != security.CoverageComplete || got.Counted != 2 {
		t.Errorf("ListFindings = %v, %v, counted %d; want the dashboard's two projects, complete, 2", repos, got.Coverage, got.Counted)
	}
	q := sentQuery(t, documents(f, 0)[0])
	if strings.Contains(q, "fullPath:") || !strings.Contains(q, "instanceSecurityDashboard") {
		t.Errorf("the document %q addresses a path, want the query root and the dashboard's count", q)
	}
}

func TestAnEmptyDashboardIsACleanZero(t *testing.T) {
	f := instance(t, sast(project.Selector, "HIGH"))
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.InstanceScope(), security.ClassCode, nil)
	if err != nil || len(got.Items) != 0 || got.Counted != 0 || got.Coverage != security.CoverageComplete {
		t.Errorf("ListFindings = (%+v, %v), want no rows, counted 0, complete", got, err)
	}
}

// Community Edition declares neither root field
// (ee/app/graphql/ee/types/query_type.rb is Enterprise Edition's).
func TestTheInstanceScopeOnCommunityEditionIsASchemaRefusal(t *testing.T) {
	f := instance(t)
	f.SetMetadata("19.6.3", "abc123", false)
	_, err := security.ListFindings(t.Context(), f.Client(t, token), security.InstanceScope(), security.ClassCode, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeSchemaRefused {
		t.Errorf("ListFindings = %v, want schema_refused", e)
	}
}

func TestTheOtherClassReadsEveryOtherReportType(t *testing.T) {
	dast := gitlabtest.Vulnerability{
		Project: project.Selector, Title: "Missing header", Severity: "LOW", State: "DETECTED", ReportType: "DAST",
		Scanner: "ZAP", PrimaryID: "10038", Host: "https://app.example", RequestPath: "/login", DetectedAt: detected,
	}
	cluster := gitlabtest.Vulnerability{
		Project: project.Selector, Title: "openssl", Severity: "HIGH", State: "DETECTED", ReportType: "CLUSTER_IMAGE_SCANNING",
		Scanner: "Trivy", PrimaryID: "CVE-2024-0001", Image: "registry.example/app:1", Package: "openssl", PackageVersion: "3.0.1", DetectedAt: detected,
	}
	generic := gitlabtest.Vulnerability{Project: project.Selector, Title: "Policy", Severity: "INFO", State: "DETECTED", ReportType: "GENERIC", Scanner: "custom", DetectedAt: detected}
	f := instance(t, dast, cluster, generic, sast(project.Selector, "HIGH"))
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassOther, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	q := sentQuery(t, documents(f, 0)[0])
	if want := "DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, CONTAINER_SCANNING_FOR_REGISTRY, GENERIC"; reportTypes(q) != want {
		t.Errorf("reportType = [%s], want [%s]", reportTypes(q), want)
	}
	if len(got.Items) != 3 || got.Coverage != security.CoverageComplete {
		t.Fatalf("ListFindings = %d rows, %v; want the three other findings, complete", len(got.Items), got.Coverage)
	}
	want := []security.ReportType{security.ReportDAST, security.ReportClusterImageScanning, security.ReportGeneric}
	for i, item := range got.Items {
		if item.ReportType != want[i] || item.Class != security.ClassOther {
			t.Errorf("row %d = %v of %v, want %v of ClassOther", i, item.ReportType, item.Class, want[i])
		}
	}
	if d := got.Items[0]; d.Host != "https://app.example" || d.RequestPath != "/login" || d.RequestMethod != "GET" {
		t.Errorf("the DAST row = host %q path %q method %q, want its request", d.Host, d.RequestPath, d.RequestMethod)
	}
	if c := got.Items[1]; c.Manifest != "registry.example/app:1" || c.Package != "openssl" || c.Version != "3.0.1" {
		t.Errorf("the cluster row = %q %q %q, want its image, package and version", c.Manifest, c.Package, c.Version)
	}
}

func TestTheRegistryScanningTypeIsSentFrom17Dot1(t *testing.T) {
	for _, tc := range []struct{ version, types string }{
		{"17.0.5-ee", "DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, GENERIC"},
		{"17.1.0-ee", "DAST, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, CONTAINER_SCANNING_FOR_REGISTRY, GENERIC"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			f := instance(t)
			f.SetMetadata(tc.version, "abc123", true)
			if _, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassOther, nil); err != nil {
				t.Fatalf("ListFindings = %v; the instance refuses a type newer than its release", err)
			}
			if got := reportTypes(sentQuery(t, documents(f, 0)[0])); got != tc.types {
				t.Errorf("reportType = [%s], want [%s]", got, tc.types)
			}
		})
	}
}

// Query.vulnerabilities is nullable (ee/app/graphql/ee/types/query_type.rb:210-212),
// and a null connection is no answer of findings.
func TestANullInstanceConnectionIsNotVisible(t *testing.T) {
	f := instance(t)
	f.Answer(document, http.StatusOK, nil, `{"data":{"instanceSecurityDashboard":null,"vulnerabilities":null}}`)
	_, err := security.ListFindings(t.Context(), f.Client(t, token), security.InstanceScope(), security.ClassCode, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeScopeNotVisible {
		t.Errorf("ListFindings = %v, want scope_not_visible", e)
	}
}

// GitLab adds report types between releases (CONTAINER_SCANNING_FOR_REGISTRY
// at 17.1, SARIF at 18.11), so a type a later release sends is unknown, never
// another class's.
func TestAReportTypeOutsideTheElevenIsUnknown(t *testing.T) {
	f := instance(t)
	f.Answer(document, http.StatusOK, nil, `{"data":{"project":{"id":"gid://gitlab/Project/7","fullPath":"group/app",`+
		`"vulnerabilitySeveritiesCount":{"critical":0,"high":0,"medium":0,"low":1,"info":0,"unknown":0},`+
		`"vulnerabilities":{"pageInfo":{"hasNextPage":false,"endCursor":"e"},"nodes":[{"id":"gid://gitlab/Vulnerability/9",`+
		`"reportType":"NEW_SCANNER","state":"DETECTED","severity":"LOW","detectedAt":"2026-11-30T08:00:00Z","project":{"fullPath":"group/app"}}]}}}}`)
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassOther, nil)
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("ListFindings = (%+v, %v), want one row", got, err)
	}
	if item := got.Items[0]; item.ReportType != security.ReportUnknown || item.Class != security.ClassUnknown {
		t.Errorf("row = %v of %v, want ReportUnknown of ClassUnknown", item.ReportType, item.Class)
	}
}
