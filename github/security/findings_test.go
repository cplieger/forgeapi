package security_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/security"
)

// The expected values below are GitHub's own examples from its REST
// description (github/rest-api-description, api.github.com 2026-03-10),
// held in testdata as GitHub published them.

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestListFindingsReadsGitHubsCodeScanningExample(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	for _, r := range records(t, "code-scanning-alert-items.json") {
		f.Security.Add(repoName, githubtest.AlertCode, r)
	}
	n := len(f.Requests())
	page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings: %v", err)
	}
	if len(page.Items) != 1 || page.Next != "" {
		t.Fatalf("items = %d, next %q; want the one open alert, number 4, and no continuation", len(page.Items), page.Next)
	}
	got := page.Items[0]
	checks := []struct {
		name      string
		got, want any
	}{
		{"ID", got.ID, "4"},
		{"Class", got.Class, security.ClassCode},
		{"State", got.State, security.StateOpen},
		{"Severity, from the rule's error", got.Severity, security.SeverityHigh},
		{"SecurityRated, for the rule's error", got.SecurityRated, false},
		{"CreatedAt", got.CreatedAt, at("2020-02-13T12:29:18Z")},
		{"WebURL", got.WebURL, "https://github.com/octocat/hello-world/code-scanning/4"},
		{"Tool", got.Tool, security.Tool{Name: "CodeQL", Version: "2.4.0"}},
		{"Rule.ID", got.Rule.ID, "js/zipslip"},
		{"Rule.Summary", got.Rule.Summary, "Arbitrary file write during zip extraction"},
		{"Rule.Name", got.Rule.Name, "js/zipslip"},
		{"Rule.Tags", strings.Join(got.Rule.Tags, ","), "security,external/cwe/cwe-022"},
		{"Instance.Ref", got.Instance.Ref, "refs/heads/main"},
		{"Instance.AnalysisKey", got.Instance.AnalysisKey, ".github/workflows/codeql-analysis.yml:CodeQL-Build"},
		{"Instance.Category", got.Instance.Category, ".github/workflows/codeql-analysis.yml:CodeQL-Build"},
		{"Instance.Environment", got.Instance.Environment, "{}"},
		{"Instance.CommitSHA", got.Instance.CommitSHA, "39406e42cb832f683daa691dd652a8dc36ee8930"},
		{"Instance.Message", got.Instance.Message, "This path depends on a user-provided value."},
		{"Instance.State", got.Instance.State, security.StateOpen},
		{"Instance.Classifications", slices.Equal(got.Instance.Classifications, []security.Classification{security.ClassificationTest}), true},
		{"Location", got.Location, security.Location{
			Path: "spec-main/api-session-spec.ts", CommitSHA: "39406e42cb832f683daa691dd652a8dc36ee8930",
			StartLine: 917, EndLine: 917, StartColumn: 7, EndColumn: 18,
		}},
		{"Repo", got.Repo.Selector, repoName},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	reqs := sent(f, n)
	if len(reqs) != 1 || reqs[0].Route != "GET /repos/octo/widgets/code-scanning/alerts" {
		t.Fatalf("sent %v, want the one list read", routes(f, n))
	}
	q, _ := url.ParseQuery(reqs[0].Query)
	if q.Get("state") != "open" || q.Get("page") != "1" || q.Get("per_page") == "" || q.Has("hide_secret") {
		t.Errorf("query = %q, want state=open, page 1 and per_page, no hide_secret", reqs[0].Query)
	}
}

// The level GitHub gives a rule goes before the tool's own rating, and only it
// is a security severity.
func TestACodeScanningAlertSaysWhoseItsSeverityIs(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	r := records(t, "code-scanning-alert-items.json")[0]
	r["rule"].(map[string]any)["severity"], r["rule"].(map[string]any)["security_severity_level"] = "note", "critical"
	f.Security.Add(repoName, githubtest.AlertCode, r)
	page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, nil)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListFindings = %d items, %v, want the one open alert", len(page.Items), err)
	}
	if got := page.Items[0]; got.Severity != security.SeverityCritical || !got.SecurityRated {
		t.Errorf("severity %v, a security one %v, want critical and true", got.Severity, got.SecurityRated)
	}
}

// GitHub publishes no example carrying an alert's linked items, so
// code-scanning-alert-linked-items.json is the schemas'
// pull-requests-on-alerts and code-scanning-alert-linked-issue members
// filled from the description's own pull-request, issue, issue-type and
// simple-repository examples.
func TestListFindingsReadsACodeScanningAlertsLinkedItems(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	r := records(t, "code-scanning-alert-items.json")[0]
	maps.Copy(r, records(t, "code-scanning-alert-linked-items.json")[0])
	f.Security.Add(repoName, githubtest.AlertCode, r)
	page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %d, want the one open alert", len(page.Items))
	}
	got := page.Items[0]
	wantPRs := []security.LinkedPR{{
		MergedAt: at("2011-01-26T19:01:12Z"), Repo: "octocat/Hello-World", Title: "Amazing new feature",
		WebURL: "https://github.com/octocat/Hello-World/pull/1347", Number: 1347, State: forgeapi.PRStateOpen,
	}}
	wantIssues := []security.LinkedIssue{{
		Repo: "octocat/Hello-World", Title: "Found a bug", WebURL: "https://github.com/octocat/Hello-World/issues/1347",
		State: "open", Type: "Task", Number: 1347,
	}}
	if !slices.Equal(got.LinkedPRs, wantPRs) {
		t.Errorf("LinkedPRs = %+v, want %+v", got.LinkedPRs, wantPRs)
	}
	if !slices.Equal(got.LinkedIssues, wantIssues) {
		t.Errorf("LinkedIssues = %+v, want %+v", got.LinkedIssues, wantIssues)
	}
}

func TestListFindingsReadsGitHubsDependabotExample(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	rs := records(t, "dependabot-alerts-for-repository.json")
	for _, r := range rs {
		f.Security.Add(repoName, githubtest.AlertDependabot, r)
	}
	c := f.Client(t, "tok")
	t.Run("the_open_alert", func(t *testing.T) {
		page, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil)
		if err != nil {
			t.Fatalf("ListFindings: %v", err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("items = %d, want the one open alert, number 1", len(page.Items))
		}
		got := page.Items[0]
		checks := []struct {
			name      string
			got, want any
		}{
			{"ID", got.ID, "1"},
			{"Severity", got.Severity, security.SeverityMedium},
			{"SecurityRated", got.SecurityRated, true},
			{"Tool", got.Tool.Name, "Dependabot"},
			{"Rule.ID", got.Rule.ID, "GHSA-8f4m-hccc-8qph"},
			{"Rule.Summary", got.Rule.Summary, "Insertion of Sensitive Information into Log File in ansible"},
			{"Package", got.Package, security.Package{
				Ecosystem: "pip", Name: "ansible", Manifest: "path/to/requirements.txt", VersionRequirement: "= 2.8.18",
				VulnerableRange: "< 2.8.19", PatchedVersion: "2.8.19", Scope: security.ScopeRuntime, Relationship: security.RelationshipDirect,
			}},
			{"Advisory.CVE", got.Advisory.CVE, "CVE-2021-20191"},
			{"Advisory.Class, which the example leaves out", got.Advisory.Class, security.AdvisoryUnknown},
			{"Advisory.CVSSv3", *got.Advisory.CVSSv3, security.CVSS{Vector: "CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:N/A:N", Score: 5.5}},
			{"Advisory.CVSSv4", *got.Advisory.CVSSv4, security.CVSS{Vector: "CVSS:4.0/AV:L/AC:L/AT:N/PR:N/UI:P/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N", Score: 8.5}},
			{"Advisory.EPSS", got.Advisory.EPSSPercentage == nil && got.Advisory.EPSSPercentile == nil, true},
			{"Advisory.Weaknesses", slices.Equal(got.Advisory.Weaknesses, []security.Weakness{{ID: "CWE-532", Name: "Insertion of Sensitive Information into Log File"}}), true},
			{"Advisory.Identifiers", slices.Equal(got.Advisory.Identifiers, []security.Identifier{{Type: "GHSA", Value: "GHSA-8f4m-hccc-8qph"}, {Type: "CVE", Value: "CVE-2021-20191"}}), true},
			{"Advisory.References", len(got.Advisory.References) == 3 && got.Advisory.References[0] == "https://nvd.nist.gov/vuln/detail/CVE-2021-20191", true},
			{"Advisory.PublishedAt", got.Advisory.PublishedAt, at("2021-06-01T17:38:00Z")},
			{"Advisory.UpdatedAt", got.Advisory.UpdatedAt, at("2021-08-12T23:06:00Z")},
			{"Advisory.WithdrawnAt", got.Advisory.WithdrawnAt.IsZero(), true},
			{"Advisory.Vulnerabilities", len(got.Advisory.Vulnerabilities), 3},
			{"Advisory.Vulnerabilities[1]", got.Advisory.Vulnerabilities[1], security.Vulnerability{
				Ecosystem: "pip", Name: "ansible", VulnerableRange: "< 2.8.19", PatchedVersion: "2.8.19", Severity: security.SeverityMedium,
			}},
			{"CreatedAt", got.CreatedAt, at("2022-06-14T15:21:52Z")},
			{"UpdatedAt", got.UpdatedAt, at("2022-06-14T15:21:52Z")},
			{"WebURL", got.WebURL, "https://github.com/octocat/hello-world/security/dependabot/1"},
		}
		for _, c := range checks {
			if c.got != c.want {
				t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
			}
		}
	})
	t.Run("the_dismissed_alert_reopened", func(t *testing.T) {
		f.Security.SetState(repoName, githubtest.AlertDependabot, 2, "open")
		page, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil)
		if err != nil || len(page.Items) != 2 {
			t.Fatalf("ListFindings = %d items, %v; want both", len(page.Items), err)
		}
		got := page.Items[0]
		if got.ID != "2" || got.Severity != security.SeverityHigh {
			t.Fatalf("first = %s at %v, want alert 2, high", got.ID, got.Severity)
		}
		// The description's example sends the percentile as a string.
		if p := got.Advisory.EPSSPercentage; p == nil || *p != 0.00045 {
			t.Errorf("EPSSPercentage = %v, want 0.00045", p)
		}
		if p := got.Advisory.EPSSPercentile; p == nil || *p != 0.16001 {
			t.Errorf("EPSSPercentile = %v, want 0.16001", p)
		}
		if got.Package.VersionRequirement != ">= 2.0.0, < 2.0.2" || got.Package.PatchedVersion != "2.0.2" {
			t.Errorf("Package = %+v, want >= 2.0.0, < 2.0.2 fixed in 2.0.2", got.Package)
		}
	})
}

func TestListFindingsReadsGitHubsSecretScanningExampleWithoutTheSecret(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
	r := records(t, "secret-scanning-alert-list.json")[0]
	r["state"] = "open"
	f.Security.Add(repoName, githubtest.AlertSecret, r)
	n := len(f.Requests())
	page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassSecret, nil)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListFindings = %d items, %v; want the one alert", len(page.Items), err)
	}
	got := page.Items[0]
	bypasser := &security.Person{Login: "monalisa", ID: 2, Kind: forgeapi.AccountKindUser}
	reviewer := &security.Person{Login: "octocat", ID: 3, Kind: forgeapi.AccountKindUser}
	checks := []struct {
		name      string
		got, want any
	}{
		{"ID", got.ID, "2"},
		{"Severity", got.Severity, security.SeverityUnknown},
		{"SecurityRated", got.SecurityRated, false},
		{"Tool", got.Tool.Name, "Secret scanning"},
		{"Rule", got.Rule.ID + "|" + got.Rule.Summary, "adafruit_io_key|Adafruit IO Key"},
		{"Secret.Kind", got.Secret.Kind, "Adafruit IO Key"},
		{"Secret.Validity", got.Secret.Validity, security.ValidityInactive},
		{"Secret.PubliclyLeaked", got.Secret.PubliclyLeaked, security.FlagNo},
		{"Secret.MultiRepo", got.Secret.MultiRepo, security.FlagNo},
		{"Secret.Base64", got.Secret.Base64, security.FlagNo},
		{"Secret.MoreLocations", got.Secret.MoreLocations, true},
		{"Bypass.Bypassed", got.Secret.Bypass.Bypassed, security.FlagYes},
		{"Bypass.At", got.Secret.Bypass.At, at("2020-11-06T21:48:51Z")},
		{"Bypass.By", *got.Secret.Bypass.By, *bypasser},
		{"Bypass.Reviewer", *got.Secret.Bypass.Reviewer, *reviewer},
		{"Bypass.ReviewerComment", got.Secret.Bypass.ReviewerComment, "Example response"},
		{"Bypass.RequestComment", got.Secret.Bypass.RequestComment, "Example comment"},
		{"Bypass.RequestURL", got.Secret.Bypass.RequestURL, "https://github.com/owner/repo/secret_scanning_exemptions/1"},
		{"Location", got.Location, security.Location{
			Kind: security.LocationCommit, Path: "/example/secrets.txt",
			StartLine: 1, EndLine: 1, StartColumn: 1, EndColumn: 64,
			BlobSHA:   "af5626b4a114abcb82d63db7c8082c3c4756e51b",
			CommitSHA: "f14d7debf9775f957cf4f1e8176da0786431f72b",
			URL:       "https://api.github.com/repos/octocat/hello-world/git/commits/f14d7debf9775f957cf4f1e8176da0786431f72b",
		}},
		{"CreatedAt", got.CreatedAt, at("2020-11-06T18:48:51Z")},
		{"WebURL", got.WebURL, "https://github.com/owner/private-repo/security/secret-scanning/2"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	reqs := sent(f, n)
	q, _ := url.ParseQuery(reqs[0].Query)
	if q.Get("hide_secret") != "true" || q.Get("state") != "open" {
		t.Errorf("query = %q, want hide_secret=true and state=open", reqs[0].Query)
	}
}

// planted is a value no alert record GitHub publishes holds, put in each
// record's secret member to prove it reaches nothing a caller sees.
const planted = "planted-not-a-real-credential-6f1d"

func TestAPlantedSecretReachesNoFindingLogOrError(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cases := []struct {
		file  string
		alert githubtest.AlertClass
		class security.Class
	}{
		{"code-scanning-alert-items.json", githubtest.AlertCode, security.ClassCode},
		{"dependabot-alerts-for-repository.json", githubtest.AlertDependabot, security.ClassDependency},
		{"secret-scanning-alert-list.json", githubtest.AlertSecret, security.ClassSecret},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
			c := f.Client(t, "tok", forgeapi.WithLogger(logger))
			for _, r := range records(t, tc.file) {
				r["state"], r["secret"] = "open", planted
				f.Security.Add(repoName, tc.alert, r)
			}
			page, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, nil)
			if err != nil || len(page.Items) == 0 {
				t.Fatalf("ListFindings = %d items, %v; want the alerts", len(page.Items), err)
			}
			if s := strings.Join(texts(page.Items), "\n"); strings.Contains(s, planted) {
				t.Errorf("a finding holds the planted secret")
			}
			presence, err := security.ConfirmFinding(t.Context(), c, widgetRef, tc.class, page.Items[0].ID)
			if presence != security.PresenceOpen || err != nil {
				t.Errorf("ConfirmFinding = %v, %v; want open", presence, err)
			}
			f.Answer("GET /repos/octo/widgets/"+string(tc.alert)+"/alerts", http.StatusForbidden, nil, `{"message":"`+planted+`"}`)
			if _, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, nil); err == nil || strings.Contains(err.Error(), planted) {
				t.Errorf("a refusal quoting the secret = %v, want an error that leaves it out", err)
			}
		})
	}
	if strings.Contains(logs.String(), planted) {
		t.Errorf("a log line holds the planted secret")
	}
}

// texts is every string a finding holds, at any depth.
func texts(items []security.Finding) []string {
	var out []string
	for i := range items {
		f := &items[i]
		out = append(out, f.ID, f.WebURL, f.Tool.Name, f.Tool.Version, f.Tool.GUID, f.Rule.ID, f.Rule.Summary, f.Rule.Name,
			f.Rule.Description, f.Rule.Help, f.Rule.HelpURI, f.Instance.Message, f.Instance.Ref, f.Location.Path, f.Location.URL,
			f.Location.WebURL, f.Secret.Kind, f.Secret.Provider, f.Secret.ProviderSlug, f.Secret.Bypass.ReviewerComment,
			f.Secret.Bypass.RequestComment, f.Secret.Bypass.RequestURL, f.Advisory.Description, f.Package.Name)
	}
	return out
}

func TestListFindingsPagesEachClassAsGitHubDoes(t *testing.T) {
	cases := []struct {
		file   string
		alert  githubtest.AlertClass
		class  security.Class
		cursor string
	}{
		{"code-scanning-alert-items.json", githubtest.AlertCode, security.ClassCode, "page"},
		{"dependabot-alerts-for-repository.json", githubtest.AlertDependabot, security.ClassDependency, "after"},
		{"secret-scanning-alert-list.json", githubtest.AlertSecret, security.ClassSecret, "page"},
	}
	for _, tc := range cases {
		t.Run(string(tc.alert), func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
			for _, r := range numbered(records(t, tc.file)[0], 101) {
				f.Security.Add(repoName, tc.alert, r)
			}
			c := f.Client(t, "tok")
			n := len(f.Requests())
			first, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, nil, forgeapi.WithPageBound(100))
			if err != nil || len(first.Items) != 100 || first.Next == "" {
				t.Fatalf("first page = %d items, next %q, %v; want 100 and a continuation", len(first.Items), first.Next, err)
			}
			second, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, nil, forgeapi.WithPageBound(100), forgeapi.WithAfter(first.Next))
			if err != nil || len(second.Items) != 1 || second.Next != "" {
				t.Fatalf("second page = %d items, next %q, %v; want the 101st and no continuation", len(second.Items), second.Next, err)
			}
			if second.Items[0].ID != "1" {
				t.Errorf("the second page holds %s, want alert 1, the oldest", second.Items[0].ID)
			}
			q, _ := url.ParseQuery(f.Requests()[len(f.Requests())-1].Query)
			if !q.Has(tc.cursor) || tc.cursor == "after" && q.Has("page") {
				t.Errorf("the second page's query %v, want it to carry %s", q, tc.cursor)
			}
			if got := len(sent(f, n)); got != 2 {
				t.Errorf("sent %d requests, want 2: %v", got, routes(f, n))
			}
		})
	}
}

// A Dependabot page is a keyset page: its next link carries the after
// cursor, so a link field the reader cannot read, a next link with no
// after cursor or the one the page was read at, and a cursor too long for
// a continuation each name no position a resume could read.
func TestADependabotPageWhoseNextLinkNamesNoUsableCursorIsRefused(t *testing.T) {
	row, err := json.Marshal([]map[string]any{records(t, "dependabot-alerts-for-repository.json")[0]})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for _, link := range []string{
		`rel="next"`,
		`https://api.github.com/repositories/4242/dependabot/alerts?after=b; rel="next"`,
		`<https://api.github.com/repositories/4242/dependabot/alerts?after=b>; rel="next"; title="open`,
		`<https://api.github.com/repositories/4242/dependabot/alerts?per_page=100>; rel="next"`,
		`<https://api.github.com/repositories/4242/dependabot/alerts?after=` + strings.Repeat("a", 3100) + `>; rel="next"`,
	} {
		f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
		f.Answer(depList, http.StatusOK, http.Header{"Link": {link}}, string(row))
		c := f.Client(t, "tok")
		page, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil)
		if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || e.Kind != forgeapi.KindUpstream || page.Items != nil || page.Next != "" {
			t.Errorf("ListFindings under the link %q = (%+v, %v), want %s and no page", link, page, err, forgeapi.CodeAnswerMismatch)
		}
	}
	f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
	f.Answer(depList, http.StatusOK, http.Header{"Link": {`<https://api.github.com/repositories/4242/dependabot/alerts?after=b>; rel="next"`}}, string(row))
	c := f.Client(t, "tok")
	first, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil)
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListFindings = (%+v, %v), want a continuation", first, err)
	}
	again, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil, forgeapi.WithAfter(first.Next))
	if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || again.Items != nil {
		t.Errorf("ListFindings at after=b under a next link naming after=b again = (%+v, %v), want %s and no page", again, err, forgeapi.CodeAnswerMismatch)
	}
}

func TestAWalkWhoseSecondPageFailsAnswersThatPagesError(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	for _, r := range numbered(records(t, "code-scanning-alert-items.json")[0], 101) {
		f.Security.Add(repoName, githubtest.AlertCode, r)
	}
	f.Security.FailPage(repoName, githubtest.AlertCode, 2, http.StatusBadGateway)
	c := f.Client(t, "tok")
	_, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[security.Finding], error) {
		return security.ListFindings(ctx, c, widgetRef, security.ClassCode, nil, opts...)
	}, func(x security.Finding) string { return x.ID }, forgeapi.WithPageBound(100))
	if e := asError(t, err); e.Status != http.StatusBadGateway {
		t.Errorf("ListAll = %v, want the second page's 502", err)
	}
}

func TestListFindingsRefusesAnUnknownClassBeforeAnyRequest(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	c := f.Client(t, "tok")
	n := len(f.Requests())
	if e := asError(t, func() error {
		_, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassUnknown, nil)
		return err
	}()); e.Code != forgeapi.CodeRequestInvalid {
		t.Errorf("ListFindings(ClassUnknown) = %q, want request_invalid", e.Code)
	}
	if e := asError(t, func() error {
		_, err := security.ConfirmFinding(t.Context(), c, widgetRef, security.ClassUnknown, "1")
		return err
	}()); e.Code != forgeapi.CodeRequestInvalid {
		t.Errorf("ConfirmFinding(ClassUnknown) = %q, want request_invalid", e.Code)
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}

func TestASecretsPlaceIsToldByTheMemberItsShapeRequires(t *testing.T) {
	// Each shape's required member, from the secret-scanning-location-*
	// schemas of GitHub's REST description.
	lines := map[string]any{"path": "a.txt", "start_line": 2, "end_line": 3, "start_column": 4, "end_column": 5}
	with := func(extra map[string]any) map[string]any {
		out := maps.Clone(lines)
		maps.Copy(out, extra)
		return out
	}
	cases := []struct {
		place map[string]any
		url   string
		kind  security.LocationKind
	}{
		{with(map[string]any{"blob_sha": "b", "blob_url": "https://api.example/blob", "commit_sha": "c", "commit_url": "https://api.example/commit"}), "https://api.example/commit", security.LocationCommit},
		{with(map[string]any{"blob_sha": "b", "page_url": "https://example/wiki", "commit_sha": "c", "commit_url": "https://api.example/commit"}), "https://example/wiki", security.LocationWikiCommit},
		{map[string]any{"issue_title_url": "u1"}, "u1", security.LocationIssueTitle},
		{map[string]any{"issue_body_url": "u2"}, "u2", security.LocationIssueBody},
		{map[string]any{"issue_comment_url": "u3"}, "u3", security.LocationIssueComment},
		{map[string]any{"discussion_title_url": "u4"}, "u4", security.LocationDiscussionTitle},
		{map[string]any{"discussion_body_url": "u5"}, "u5", security.LocationDiscussionBody},
		{map[string]any{"discussion_comment_url": "u6"}, "u6", security.LocationDiscussionComment},
		{map[string]any{"pull_request_title_url": "u7"}, "u7", security.LocationPullRequestTitle},
		{map[string]any{"pull_request_body_url": "u8"}, "u8", security.LocationPullRequestBody},
		{map[string]any{"pull_request_comment_url": "u9"}, "u9", security.LocationPullRequestComment},
		{map[string]any{"pull_request_review_url": "u10"}, "u10", security.LocationPullRequestReview},
		{map[string]any{"pull_request_review_comment_url": "u11"}, "u11", security.LocationPullRequestReviewComment},
		{with(map[string]any{"workflow_run_id": 77, "job_id": 78}), "", security.LocationActionsLog},
		{map[string]any{"a_shape_no_schema_names": "x"}, "", security.LocationUnknown},
	}
	f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
	base := records(t, "secret-scanning-alert-open.json")[0]
	for i, tc := range cases {
		r := maps.Clone(base)
		r["number"], r["first_location_detected"] = i+1, tc.place
		f.Security.Add(repoName, githubtest.AlertSecret, r)
	}
	page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassSecret, nil)
	if err != nil || len(page.Items) != len(cases) {
		t.Fatalf("ListFindings = %d items, %v; want %d", len(page.Items), err, len(cases))
	}
	byID := map[string]security.Location{}
	for _, got := range page.Items {
		byID[got.ID] = got.Location
	}
	for i, tc := range cases {
		if got := byID[itoa(i+1)]; got.Kind != tc.kind || got.URL != tc.url {
			t.Errorf("alert %d: (%v, %q), want (%v, %q)", i+1, got.Kind, got.URL, tc.kind, tc.url)
		}
	}
	if l := byID["14"]; l.Path != "a.txt" || l.StartLine != 2 || l.EndColumn != 5 || l.WorkflowRunID != 77 || l.JobID != 78 {
		t.Errorf("the Actions log place = %+v, want its path, lines, run and job", l)
	}
}

func TestAMemberOutsideTheSchemaOrNullIsUnknown(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	r := records(t, "code-scanning-alert-items.json")[0]
	r["state"] = "open"
	inst := r["most_recent_instance"].(map[string]any)
	inst["classifications"] = []any{"source", "generated", "library", "vendored"}
	f.Security.Add(repoName, githubtest.AlertCode, r)
	page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, nil)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListFindings = %d items, %v", len(page.Items), err)
	}
	want := []security.Classification{security.ClassificationSource, security.ClassificationGenerated, security.ClassificationLibrary, security.ClassificationUnknown}
	if got := page.Items[0].Instance.Classifications; !slices.Equal(got, want) {
		t.Errorf("Classifications = %v, want %v", got, want)
	}
	inst["state"] = "archived"
	f.Security.Add(repoName, githubtest.AlertCode, r)
	page, err = security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, nil)
	if err != nil || len(page.Items) != 1 || page.Items[0].Instance.State != security.StateUnknown {
		t.Errorf("an instance state outside the schema = %+v, %v; want unknown", page.Items, err)
	}
	d := records(t, "dependabot-alerts-for-repository.json")[1]
	d["dependency"].(map[string]any)["scope"] = nil
	f.Security.Add(repoName, githubtest.AlertDependabot, d)
	deps, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassDependency, nil)
	if err != nil || len(deps.Items) != 1 || deps.Items[0].Package.Scope != security.ScopeUnknown {
		t.Errorf("a null scope = %+v, %v; want unknown", deps.Items, err)
	}
}

func TestAContinuationOfAnotherClassIsRefused(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
	for _, alert := range []githubtest.AlertClass{githubtest.AlertCode, githubtest.AlertDependabot} {
		for _, r := range numbered(records(t, "code-scanning-alert-items.json")[0], 3) {
			f.Security.Add(repoName, alert, r)
		}
	}
	c := f.Client(t, "tok")
	code, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, nil, forgeapi.WithPageBound(2))
	if err != nil || code.Next == "" {
		t.Fatalf("code page = %v, %v; want a continuation", code.Next, err)
	}
	dep, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil, forgeapi.WithPageBound(2))
	if err != nil || dep.Next == "" {
		t.Fatalf("Dependabot page = %v, %v; want a continuation", dep.Next, err)
	}
	n := len(f.Requests())
	for _, tc := range []struct {
		after forgeapi.Cursor
		class security.Class
	}{{code.Next, security.ClassDependency}, {code.Next, security.ClassSecret}, {dep.Next, security.ClassCode}, {dep.Next, security.ClassSecret}} {
		_, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, nil, forgeapi.WithPageBound(2), forgeapi.WithAfter(tc.after))
		if e := asError(t, err); e.Code != forgeapi.CodeCursorInvalid {
			t.Errorf("ListFindings(%d) with another class's continuation = %q, want cursor_invalid", tc.class, e.Code)
		}
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}
