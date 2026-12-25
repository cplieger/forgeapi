package security_test

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/security"
)

// The query keys and their spellings are each list's parameters in
// GitHub's REST description (api.github.com 2026-03-10).

func TestAFilterSendsGitHubsQuery(t *testing.T) {
	cases := []struct {
		want   url.Values
		name   string
		filter security.Filter
		class  security.Class
	}{
		{
			name: "code", class: security.ClassCode,
			filter: security.Filter{States: []security.State{security.StateFixed}, Assignee: "ada", Code: security.CodeFilter{
				ToolName: "CodeQL", ToolGUID: "g", Ref: "refs/heads/dev", Severity: "high", PR: 7,
			}},
			want: url.Values{"state": {"fixed"}, "assignees": {"ada"}, "tool_name": {"CodeQL"}, "tool_guid": {"g"}, "ref": {"refs/heads/dev"}, "severity": {"high"}, "pr": {"7"}},
		},
		{
			name: "dependabot", class: security.ClassDependency,
			filter: security.Filter{States: []security.State{security.StateDismissed, security.StateAutoDismissed}, Assignee: "*", Dependabot: security.DependabotFilter{
				Ecosystems: []string{"pip", "npm"}, Packages: []string{"django"}, Manifests: []string{"requirements.txt"},
				Severities:    []security.Severity{security.SeverityCritical, security.SeverityHigh},
				Relationships: []security.Relationship{security.RelationshipDirect, security.RelationshipUnknown},
				Classes:       []security.AdvisoryClass{security.AdvisoryMalware}, EPSSPercentage: ">=0.5",
				Scope: security.ScopeDevelopment, HasPatch: true,
			}},
			want: url.Values{
				"state": {"dismissed,auto_dismissed"}, "assignee": {"*"}, "ecosystem": {"pip,npm"}, "package": {"django"},
				"manifest": {"requirements.txt"}, "severity": {"critical,high"}, "relationship": {"direct,unknown"},
				"classification": {"malware"}, "epss_percentage": {">=0.5"}, "scope": {"development"}, "has": {"patch"},
			},
		},
		{
			name: "secret", class: security.ClassSecret,
			filter: security.Filter{States: []security.State{security.StateResolved}, Assignee: "none", Secret: security.SecretFilter{
				Types: []string{"adafruit_io_key"}, Providers: []string{"Adafruit"},
				Validities: []security.Validity{security.ValidityActive, security.ValidityUnknown},
				Bypassed:   security.FlagNo, PubliclyLeaked: true, MultiRepo: true,
			}},
			want: url.Values{
				"state": {"resolved"}, "hide_secret": {"true"}, "assignee": {"none"}, "secret_type": {"adafruit_io_key"},
				"providers": {"Adafruit"}, "validity": {"active,unknown"}, "is_bypassed": {"false"},
				"is_publicly_leaked": {"true"}, "is_multi_repo": {"true"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
			c := f.Client(t, "tok")
			n := len(f.Requests())
			if _, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, &tc.filter); err != nil {
				t.Fatalf("ListFindings: %v", err)
			}
			reqs := sent(f, n)
			if len(reqs) != 1 {
				t.Fatalf("sent %v, want the one list read", routes(f, n))
			}
			q, _ := url.ParseQuery(reqs[0].Query)
			for _, k := range []string{"page", "per_page"} {
				q.Del(k)
			}
			if q.Encode() != tc.want.Encode() {
				t.Errorf("query = %s, want %s", q.Encode(), tc.want.Encode())
			}
		})
	}
}

func TestAClosedFilterReadsHowEachAlertClosed(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	c := f.Client(t, "tok")
	octocat := security.Person{Login: "octocat", ID: 1, Kind: forgeapi.AccountKindUser}
	monalisa := security.Person{Login: "monalisa", ID: 2, Kind: forgeapi.AccountKindUser}
	cases := []struct {
		closure  security.Closure
		assigned []security.Person
		id       string
		state    security.State
		class    security.Class
	}{
		{class: security.ClassCode, state: security.StateDismissed, id: "3", closure: security.Closure{
			At: at("2020-02-14T12:29:18Z"), By: &octocat, Reason: security.ReasonFalsePositive,
			Comment: "This alert is not actually correct, because there's a sanitizer included in the library.",
		}},
		{class: security.ClassDependency, state: security.StateDismissed, id: "2", assigned: []security.Person{octocat}, closure: security.Closure{
			At: at("2022-08-23T14:29:47Z"), By: &octocat, Reason: security.ReasonTolerableRisk, Comment: "This alert is accurate but we use a sanitizer.",
		}},
		{class: security.ClassSecret, state: security.StateResolved, id: "2", assigned: []security.Person{octocat}, closure: security.Closure{
			At: at("2020-11-07T02:47:13Z"), By: &monalisa, Reason: security.ReasonFalsePositive, Comment: "Example comment",
		}},
	}
	for _, tc := range cases {
		page, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, &security.Filter{States: []security.State{tc.state}})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("ListFindings(%d) = %d items, %v; want the closed one", tc.class, len(page.Items), err)
		}
		got := page.Items[0]
		if got.ID != tc.id || got.State != tc.state {
			t.Errorf("class %d: alert %s at %v, want %s at %v", tc.class, got.ID, got.State, tc.id, tc.state)
		}
		cl := got.Closure
		if !cl.At.Equal(tc.closure.At) || cl.By == nil || *cl.By != *tc.closure.By || cl.Reason != tc.closure.Reason || cl.Comment != tc.closure.Comment {
			t.Errorf("class %d: Closure = %+v, want %+v", tc.class, cl, tc.closure)
		}
		if !slices.Equal(got.Assignees, tc.assigned) {
			t.Errorf("class %d: Assignees = %+v, want %+v", tc.class, got.Assignees, tc.assigned)
		}
	}
}

func TestAFilterTheClassDoesNotTakeIsRefusedBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name   string
		filter security.Filter
		class  security.Class
	}{
		{"a_dependabot_filter_on_code", security.Filter{Dependabot: security.DependabotFilter{HasPatch: true}}, security.ClassCode},
		{"a_secret_filter_on_dependabot", security.Filter{Secret: security.SecretFilter{MultiRepo: true}}, security.ClassDependency},
		{"a_code_filter_on_secret", security.Filter{Code: security.CodeFilter{PR: 3}}, security.ClassSecret},
		{"two_states_on_code", security.Filter{States: []security.State{security.StateOpen, security.StateFixed}}, security.ClassCode},
		{"resolved_on_code", security.Filter{States: []security.State{security.StateResolved}}, security.ClassCode},
		{"dismissed_on_secret", security.Filter{States: []security.State{security.StateDismissed}}, security.ClassSecret},
		{"the_unknown_state", security.Filter{States: []security.State{security.StateUnknown}}, security.ClassDependency},
		{"a_severity_dependabot_has_not", security.Filter{Dependabot: security.DependabotFilter{Severities: []security.Severity{security.SeverityInfo}}}, security.ClassDependency},
		{"the_unknown_advisory_class", security.Filter{Dependabot: security.DependabotFilter{Classes: []security.AdvisoryClass{security.AdvisoryUnknown}}}, security.ClassDependency},
	}
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	c := f.Client(t, "tok")
	n := len(f.Requests())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, &tc.filter)
			if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("ListFindings = %q, want request_invalid", e.Code)
			}
		})
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}

func TestAFilterMemberBelowItsGHESFloorIsRefusedBeforeTheList(t *testing.T) {
	cases := []struct {
		name    string
		version string
		filter  security.Filter
		class   security.Class
		served  bool
	}{
		{"dependabot_assignee_at_3.20", "3.20.0", security.Filter{Assignee: "ada"}, security.ClassDependency, false},
		{"dependabot_assignee_at_3.21", "3.21.0", security.Filter{Assignee: "ada"}, security.ClassDependency, true},
		{"relationship_on_every_edition", "3.23.0", security.Filter{Dependabot: security.DependabotFilter{Relationships: []security.Relationship{security.RelationshipDirect}}}, security.ClassDependency, false},
		{"secret_providers_at_3.21", "3.21.0", security.Filter{Secret: security.SecretFilter{Providers: []string{"Adafruit"}}}, security.ClassSecret, false},
		{"secret_bypassed_at_3.22", "3.22.0", security.Filter{Secret: security.SecretFilter{Bypassed: security.FlagYes}}, security.ClassSecret, true},
		{"code_assignees_at_3.19", "3.19.0", security.Filter{Assignee: "ada"}, security.ClassCode, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGHES, roleAdmin)
			f.SetInstalledVersion(tc.version)
			c := f.Client(t, "tok")
			n := len(f.Requests())
			_, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, &tc.filter)
			lists := 0
			for _, r := range routes(f, n) {
				if r != "GET /meta" {
					lists++
				}
			}
			switch {
			case tc.served && (err != nil || lists != 1):
				t.Errorf("= %v after %d lists, want the list sent", err, lists)
			case !tc.served && (asError(t, err).Code != forgeapi.CodeCapabilityUnsupported || lists != 0):
				t.Errorf("= %v after %d lists, want capability_unsupported with none", err, lists)
			}
		})
	}
}

func TestAContinuationOfAnotherFilterIsRefused(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
	for _, r := range numbered(records(t, "code-scanning-alert-items.json")[0], 3) {
		f.Security.Add(repoName, githubtest.AlertCode, r)
	}
	c := f.Client(t, "tok")
	mine := security.Filter{Assignee: "ada"}
	first, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, nil, forgeapi.WithPageBound(2))
	if err != nil || first.Next == "" {
		t.Fatalf("first page = %q, %v; want a continuation", first.Next, err)
	}
	n := len(f.Requests())
	_, err = security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, &mine, forgeapi.WithPageBound(2), forgeapi.WithAfter(first.Next))
	if e := asError(t, err); e.Code != forgeapi.CodeCursorInvalid {
		t.Errorf("another filter's continuation = %q, want cursor_invalid", e.Code)
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}

func TestListInstancesListsEveryPlaceAnAlertStands(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom, roleWrite)
	f.Security.AddInstance(repoName, 4, map[string]any{
		"ref": "refs/pull/5/merge", "analysis_key": "k", "environment": "{}", "category": "c", "state": "open",
		"commit_sha": "abc", "message": map[string]any{"text": "here too"}, "classifications": []any{"library"},
		"location": map[string]any{"path": "lib/x.ts", "start_line": 3, "end_line": 4, "start_column": 1, "end_column": 9},
	})
	c := f.Client(t, "tok")
	all, err := security.ListInstances(t.Context(), c, widgetRef, "4", security.InstanceFilter{})
	if err != nil || len(all.Items) != 2 {
		t.Fatalf("ListInstances = %d, %v; want both", len(all.Items), err)
	}
	if got := all.Items[1]; got.Ref != "refs/pull/5/merge" || got.Message != "here too" || got.Location.Path != "lib/x.ts" ||
		got.Location.EndColumn != 9 || !slices.Equal(got.Classifications, []security.Classification{security.ClassificationLibrary}) {
		t.Errorf("second instance = %+v, want the pull request's", got)
	}
	n := len(f.Requests())
	pr, err := security.ListInstances(t.Context(), c, widgetRef, "4", security.InstanceFilter{PR: 5})
	if err != nil || len(pr.Items) != 1 || pr.Items[0].CommitSHA != "abc" {
		t.Errorf("ListInstances(PR 5) = %+v, %v; want the one", pr.Items, err)
	}
	if q := sent(f, n)[0].Query; !slices.Contains(strings.Split(q, "&"), "pr=5") {
		t.Errorf("query = %q, want pr=5", q)
	}
}

func TestListLocationsListsEveryPlaceASecretWasFound(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	f.Security.AddLocation(repoName, 2, map[string]any{"type": "issue_comment", "details": map[string]any{
		"issue_comment_url": "https://api.github.com/repos/octocat/Hello-World/issues/comments/1081119451",
		"html_url":          "https://github.com/octocat/Hello-World/issues/1#issuecomment-1081119451",
	}})
	page, err := security.ListLocations(t.Context(), f.Client(t, "tok"), widgetRef, "2")
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("ListLocations = %d, %v; want both", len(page.Items), err)
	}
	if got := page.Items[0]; got.Kind != security.LocationCommit || got.Path != "/example/secrets.txt" || got.EndColumn != 64 {
		t.Errorf("first = %+v, want the commit", got)
	}
	if got := page.Items[1]; got.Kind != security.LocationIssueComment ||
		got.URL != "https://api.github.com/repos/octocat/Hello-World/issues/comments/1081119451" ||
		got.WebURL != "https://github.com/octocat/Hello-World/issues/1#issuecomment-1081119451" {
		t.Errorf("second = %+v, want the issue comment", got)
	}
}
