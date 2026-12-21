package security_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

// Expected values come from the Relay cursor connections specification's
// PageInfo (hasNextPage: Boolean!) as GitLab's connections answer it: a
// page that says more findings follow names the cursor to read them after,
// and a list is whole only at the page that says it ends.

// findingsPage is a project's findings answer holding one critical code
// finding, GitLab's count critical, at position info.
func findingsPage(critical int, info string) string {
	return `{"data":{"project":{"id":"gid://gitlab/Project/7","fullPath":"group/app",` +
		`"vulnerabilitySeveritiesCount":{"critical":` + strconv.Itoa(critical) + `,"high":0,"medium":0,"low":0,"info":0,"unknown":0},` +
		`"vulnerabilities":{` + info + `,"nodes":[{"id":"gid://gitlab/Vulnerability/9","title":"SQL injection","severity":"CRITICAL","state":"DETECTED",` +
		`"reportType":"SAST","detectedAt":"2026-11-30T08:00:00Z","project":{"fullPath":"group/app"},"scanner":{"name":"Semgrep"},` +
		`"primaryIdentifier":{"externalId":"CWE-89","name":"CWE-89"},"location":{"file":"app/db.go"}}]}}}}`
}

func TestAFindingsPageThatCannotSayWhereTheListGoesOnIsRefused(t *testing.T) {
	for name, test := range map[string]struct {
		info  string
		pages int
	}{
		"no_has_next_page": {info: `"pageInfo":{"endCursor":"c1"}`, pages: 1},
		"a_null_cursor":    {info: `"pageInfo":{"hasNextPage":true,"endCursor":null}`, pages: 1},
		"an_empty_cursor":  {info: `"pageInfo":{"hasNextPage":true,"endCursor":""}`, pages: 1},
		"the_cursor_sent":  {info: `"pageInfo":{"hasNextPage":true,"endCursor":"c1"}`, pages: 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := instance(t)
			f.Answer(document, http.StatusOK, nil, findingsPage(2, test.info))
			got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
			if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || len(got.Items) != 0 {
				t.Errorf("ListFindings whose page answers %s = (%d rows, %v), want %s", test.info, len(got.Items), e, forgeapi.CodeAnswerMismatch)
			}
			if n := len(documents(f, 0)); n != test.pages {
				t.Errorf("sent %d documents, want %d", n, test.pages)
			}
		})
	}
}

// Fifty rows that match GitLab's count of fifty at the page cap are no
// proof while the fiftieth page says more follow.
func TestAWalkCutAtItsCapIsNeverComplete(t *testing.T) {
	f := instance(t)
	for range 50 {
		v := sast(project.Selector, "CRITICAL")
		f.Security.Add(&v)
	}
	f.Security.SetPageSize(1)
	f.Security.AfterPage = func(page int) {
		if page == 48 {
			f.Answer(document, http.StatusOK, nil, findingsPage(50, `"pageInfo":{"hasNextPage":true,"endCursor":"past-the-cap"}`))
		}
	}
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	if len(got.Items) != 50 || got.Counted != 50 || got.Coverage != security.CoverageUnknown {
		t.Errorf("ListFindings = %d rows, counted %d, %v; want 50, 50, unknown", len(got.Items), got.Counted, got.Coverage)
	}
	if n := len(documents(f, 0)); n != 50 {
		t.Errorf("sent %d documents, want 50", n)
	}
}
