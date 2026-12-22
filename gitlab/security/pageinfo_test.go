package security_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

// Expected values come from the Relay cursor connections specification's
// PageInfo (hasNextPage: Boolean!) as GitLab's connections answer it: a
// page that says more findings follow names the cursor to read them after,
// and a list is whole only at the page that says it ends.

// findingsPage is a project's findings answer holding one critical code
// finding, GitLab's count critical, at position info.
func findingsPage(critical int, info string) string {
	return scopePage(`"project":{"id":"gid://gitlab/Project/7","fullPath":"group/app",`, critical, info)
}

// scopePage is a findings answer opening with scope, the root field and the
// scope's own fields, holding one critical code finding of group/app,
// GitLab's count critical, at position info.
func scopePage(scope string, critical int, info string) string {
	return `{"data":{` + scope +
		`"vulnerabilitySeveritiesCount":{"critical":` + strconv.Itoa(critical) + `,"high":0,"medium":0,"low":0,"info":0,"unknown":0},` +
		`"vulnerabilities":{` + info + `,"nodes":[{"id":"gid://gitlab/Vulnerability/9","title":"SQL injection","severity":"CRITICAL","state":"DETECTED",` +
		`"reportType":"SAST","detectedAt":"2026-11-30T08:00:00Z","project":{"fullPath":"group/app"},"scanner":{"name":"Semgrep"},` +
		`"primaryIdentifier":{"externalId":"CWE-89","name":"CWE-89"},"location":{"file":"app/db.go"}}]}}}}`
}

// sentAfter is the cursor a findings document asked after.
func sentAfter(t *testing.T, r gitlabtest.Request) string {
	t.Helper()
	var body struct {
		Variables struct {
			After string `json:"after"`
		} `json:"variables"`
	}
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatalf("the document body %q: %v", r.Body, err)
	}
	return body.Variables.After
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

// A cursor the walk already asked after can come back on a later page than
// the next, which is the walk going round, refused there.
func TestAFindingsWalkBackAtACursorItSentIsRefused(t *testing.T) {
	f := instance(t, sast(project.Selector, "CRITICAL"), sast(project.Selector, "CRITICAL"), sast(project.Selector, "CRITICAL"))
	f.Security.SetPageSize(1)
	f.Security.AfterPage = func(page int) {
		if page == 1 {
			first := sentAfter(t, documents(f, 0)[1])
			f.Answer(document, http.StatusOK, nil, findingsPage(3, `"pageInfo":{"hasNextPage":true,"endCursor":"`+first+`"}`))
		}
	}
	got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || len(got.Items) != 0 {
		t.Errorf("ListFindings = (%d rows, %v), want %s and no rows", len(got.Items), e, forgeapi.CodeAnswerMismatch)
	}
	if n := len(documents(f, 0)); n != 3 {
		t.Errorf("sent %d documents, want 3: none after the page that went round", n)
	}
}

// The project and group documents select the scope's id: a path GitLab gave
// to another project or group mid-walk takes the old cursor and the same
// count, so only the id tells its findings from the first page's.
func TestAFindingsWalkRefusesAPathGivenToAnotherScope(t *testing.T) {
	const more = `"pageInfo":{"hasNextPage":true,"endCursor":"c9"}`
	later := func(scope string) func(f *gitlabtest.Fake) {
		return func(f *gitlabtest.Fake) {
			f.Security.AfterPage = func(int) { f.Answer(document, http.StatusOK, nil, scopePage(scope, 2, more)) }
		}
	}
	for _, x := range []struct {
		set   func(f *gitlabtest.Fake)
		scope security.Scope
		name  string
		code  string
		moved int64
		docs  int
		retry bool
	}{
		{
			name: "another_project", scope: security.ProjectScope(project), code: forgeapi.CodeRepoRefStale, moved: 7, docs: 2,
			set: later(`"project":{"id":"gid://gitlab/Project/8","fullPath":"group/app",`),
		},
		{
			name: "another_group", scope: security.GroupScope("group"), code: forgeapi.CodeListChanged, retry: true, docs: 2,
			set: later(`"group":{"id":"gid://gitlab/Group/4","fullPath":"group",`),
		},
		{
			name: "a_later_project_page_without_its_id", scope: security.ProjectScope(project), code: forgeapi.CodeValidation, docs: 2,
			set: later(`"project":{"fullPath":"group/app",`),
		},
		{
			name: "a_later_group_page_without_its_id", scope: security.GroupScope("group"), code: forgeapi.CodeValidation, docs: 2,
			set: later(`"group":{"fullPath":"group",`),
		},
		{
			name: "a_later_project_page_with_an_id_past_int64", scope: security.ProjectScope(project), code: forgeapi.CodeValidation, docs: 2,
			set: later(`"project":{"id":"gid://gitlab/Project/9223372036854775808","fullPath":"group/app",`),
		},
		{
			name: "a_first_project_page_with_an_id_past_int64", scope: security.ProjectScope(project), code: forgeapi.CodeValidation, docs: 1,
			set: func(f *gitlabtest.Fake) {
				f.Answer(document, http.StatusOK, nil, scopePage(`"project":{"id":"gid://gitlab/Project/9223372036854775808","fullPath":"group/app",`, 2, more))
			},
		},
		{
			name: "a_first_group_page_without_its_id", scope: security.GroupScope("group"), code: forgeapi.CodeValidation, docs: 1,
			set: func(f *gitlabtest.Fake) {
				f.Answer(document, http.StatusOK, nil, scopePage(`"group":{"fullPath":"group",`, 2, more))
			},
		},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := instance(t, sast(project.Selector, "CRITICAL"), sast(project.Selector, "CRITICAL"))
			f.Security.SetPageSize(1)
			x.set(f)
			got, err := security.ListFindings(t.Context(), f.Client(t, token), x.scope, security.ClassCode, nil)
			e := asError(t, err)
			var moved int64
			if e.Moved != nil {
				moved = e.Moved.ForgeID
			}
			if e.Code != x.code || e.Retryable != x.retry || moved != x.moved || len(got.Items) != 0 {
				t.Errorf("ListFindings = (%d rows, %v, retryable %v, moved %d), want %s (retryable %v, moved %d) and no rows", len(got.Items), e, e.Retryable, moved, x.code, x.retry, x.moved)
			}
			if n := len(documents(f, 0)); n != x.docs {
				t.Errorf("sent %d documents, want %d", n, x.docs)
			}
		})
	}
}

// A person's id is the number a user's global id, gid://gitlab/User/<n>,
// ends in: an id of another form leaves it 0, and the username still names
// the account.
func TestAPersonsIDIsReadOnlyFromAUserGlobalID(t *testing.T) {
	for _, x := range []struct {
		name, gid string
		id        int64
	}{
		{name: "a_user_id", gid: "gid://gitlab/User/5", id: 5},
		{name: "a_group_id", gid: "gid://gitlab/Group/5"},
		{name: "past_int64", gid: "gid://gitlab/User/9223372036854775808"},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := instance(t, sast(project.Selector, "CRITICAL"))
			page := strings.Replace(findingsPage(1, `"pageInfo":{"hasNextPage":false,"endCursor":null}`),
				`"state":"DETECTED",`, `"state":"CONFIRMED","confirmedBy":{"id":"`+x.gid+`","username":"alice"},`, 1)
			f.Answer(document, http.StatusOK, nil, page)
			got, err := security.ListFindings(t.Context(), f.Client(t, token), security.ProjectScope(project), security.ClassCode, nil)
			if err != nil || len(got.Items) != 1 {
				t.Fatalf("ListFindings = (%+v, %v), want one finding", got, err)
			}
			if p := got.Items[0].ConfirmedBy; p == nil || p.Username != "alice" || p.ID != x.id {
				t.Errorf("ConfirmedBy = %+v, want alice, id %d", p, x.id)
			}
		})
	}
}
