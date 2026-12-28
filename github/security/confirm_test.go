package security_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/security"
)

const (
	codeList   = "GET /repos/octo/widgets/code-scanning/alerts"
	secretList = "GET /repos/octo/widgets/secret-scanning/alerts"
	depList    = "GET /repos/octo/widgets/dependabot/alerts"
	repoRead   = "GET /repos/octo/widgets"
)

// tierBody is a 403 in the words GitHub's description gives the code
// scanning list's 403: "Response if GitHub Advanced Security is not enabled
// for this repository".
const tierBody = `{"message":"GitHub Advanced Security is not enabled for this repository","documentation_url":"https://docs.github.com/rest"}`

func TestAFindingsRefusalNamesItsCause(t *testing.T) {
	cases := []struct {
		name   string
		route  string
		body   string
		code   string
		needs  []string
		reads  []string
		class  security.Class
		status int
		role   role
	}{
		{
			name: "code_scanning_below_the_write_role", class: security.ClassCode, role: roleRead, route: codeList, status: http.StatusForbidden,
			body: tierBody, code: forgeapi.CodeRoleRequired, needs: []string{"push"}, reads: []string{codeList, repoRead},
		},
		{
			name: "secret_scanning_below_an_administrator", class: security.ClassSecret, role: roleWrite, route: secretList, status: http.StatusForbidden,
			body: `{"message":"Forbidden"}`, code: forgeapi.CodeRoleRequired, needs: []string{"admin"}, reads: []string{secretList, repoRead},
		},
		{
			name: "the_plan_lacks_advanced_security", class: security.ClassCode, role: roleWrite, route: codeList, status: http.StatusForbidden,
			body: tierBody, code: forgeapi.CodeTierRequired, reads: []string{codeList, repoRead},
		},
		{
			name: "code_scanning_with_no_analysis", class: security.ClassCode, role: roleWrite, route: codeList, status: http.StatusNotFound,
			body: `{"message":"no analysis found"}`, code: forgeapi.CodeFeatureOff, reads: []string{codeList},
		},
		{
			name: "code_scannings_unexplained_404", class: security.ClassCode, role: roleWrite, route: codeList, status: http.StatusNotFound,
			body: `{"message":"Not Found"}`, code: forgeapi.CodeAnswerAmbiguous, reads: []string{codeList, repoRead},
		},
		{
			name: "the_words_under_another_status", class: security.ClassSecret, role: roleWrite, route: secretList, status: http.StatusForbidden,
			body: `{"message":"Secret scanning is disabled on this repository."}`, code: forgeapi.CodeRoleRequired, needs: []string{"admin"}, reads: []string{secretList, repoRead},
		},
		{
			name: "code_scanning_switched_off", class: security.ClassCode, role: roleWrite, route: codeList, status: http.StatusForbidden,
			body: `{"message":"Code scanning is not enabled for this repository. Please enable code scanning in the repository settings."}`,
			code: forgeapi.CodeFeatureOff, reads: []string{codeList},
		},
		{
			name: "dependabot_switched_off", class: security.ClassDependency, role: roleWrite, route: "GET /repos/" + repoName + "/dependabot/alerts", status: http.StatusForbidden,
			body: `{"message":"Dependabot alerts are disabled for this repository."}`,
			code: forgeapi.CodeFeatureOff, reads: []string{"GET /repos/" + repoName + "/dependabot/alerts"},
		},
		{
			name: "secret_scanning_switched_off", class: security.ClassSecret, role: roleAdmin, route: secretList, status: http.StatusNotFound,
			body: `{"message":"Secret scanning is disabled on this repository."}`, code: forgeapi.CodeFeatureOff, reads: []string{secretList},
		},
		{
			name: "secret_scannings_ambiguous_404", class: security.ClassSecret, role: roleAdmin, route: secretList, status: http.StatusNotFound,
			body: `{"message":"Not Found"}`, code: forgeapi.CodeAnswerAmbiguous, reads: []string{secretList},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, tc.role)
			f.Answer(tc.route, tc.status, nil, tc.body)
			c := f.Client(t, "tok")
			n := len(f.Requests())
			_, err := security.ListFindings(t.Context(), c, widgetRef, tc.class, nil)
			e := asError(t, err)
			if e.Code != tc.code || e.Status != tc.status || !slices.Equal(e.Needs, tc.needs) {
				t.Errorf("err = (%q, %d, needs %v), want (%q, %d, needs %v)", e.Code, e.Status, e.Needs, tc.code, tc.status, tc.needs)
			}
			if got := routes(f, n); !slices.Equal(got, tc.reads) {
				t.Errorf("sent %v, want %v", got, tc.reads)
			}
		})
	}
}

func TestAFindingsRefusalOutsideItsCausesIsTheBases(t *testing.T) {
	t.Run("a_403_naming_no_plan_with_the_role_held", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
		f.Answer(codeList, http.StatusForbidden, nil, `{"message":"Resource not accessible by personal access token"}`)
		_, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, nil)
		if e := asError(t, err); e.Kind != forgeapi.KindForbidden || e.Code == forgeapi.CodeRoleRequired || e.Code == forgeapi.CodeTierRequired {
			t.Errorf("err = (%v, %q), want the base's forbidden mapping", e.Kind, e.Code)
		}
	})
	t.Run("dependabots_404_sends_no_role_read", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
		f.Answer(depList, http.StatusNotFound, nil, `{"message":"Not Found"}`)
		c := f.Client(t, "tok")
		n := len(f.Requests())
		_, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code == forgeapi.CodeFeatureOff {
			t.Errorf("err = (%v, %q), want the base's not-found mapping", e.Kind, e.Code)
		}
		if got := routes(f, n); !slices.Equal(got, []string{depList}) {
			t.Errorf("sent %v, want the list alone", got)
		}
	})
	t.Run("a_limit_is_never_read_as_a_role", func(t *testing.T) {
		var limit githubtest.LimitCase
		for _, lc := range githubtest.LimitCases(time.Now()) {
			if lc.Name == "a_secondary_limit_by_its_message_alone" {
				limit = lc
			}
		}
		f := estate(t, forgeapi.ProductGitHubCom, roleRead)
		f.Answer(codeList, limit.Status, nil, string(limit.Body))
		c := f.Client(t, "tok")
		n := len(f.Requests())
		_, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, nil)
		if e := asError(t, err); e.Kind != forgeapi.KindRateLimited {
			t.Errorf("err kind = %v, want rate_limited: %+v", e.Kind, e)
		}
		if got := routes(f, n); !slices.Equal(got, []string{codeList}) {
			t.Errorf("sent %v, want the list alone", got)
		}
	})
}

func TestConfirmFindingAnswersEachPresence(t *testing.T) {
	code := records(t, "code-scanning-alert-items.json")
	cases := []struct {
		name  string
		setup func(f *githubtest.Fake)
		id    string
		reads []string
		want  security.Presence
		role  role
	}{
		{name: "open", id: "4", role: roleWrite, want: security.PresenceOpen, reads: []string{codeList + "/4"}},
		{name: "dismissed", id: "3", role: roleWrite, want: security.PresenceClosed, reads: []string{codeList + "/3"}},
		{
			name: "fixed", id: "4", role: roleWrite, want: security.PresenceClosed, reads: []string{codeList + "/4"},
			setup: func(f *githubtest.Fake) { f.Security.SetState(repoName, githubtest.AlertCode, 4, "fixed") },
		},
		{
			name: "a_state_outside_the_schema", id: "4", role: roleWrite, want: security.PresenceUnknown, reads: []string{codeList + "/4"},
			setup: func(f *githubtest.Fake) { f.Security.SetState(repoName, githubtest.AlertCode, 4, "archived") },
		},
		{name: "gone_with_the_role_held", id: "9", role: roleWrite, want: security.PresenceGone, reads: []string{codeList + "/9", repoRead}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, tc.role)
			for _, r := range code {
				f.Security.Add(repoName, githubtest.AlertCode, r)
			}
			if tc.setup != nil {
				tc.setup(f)
			}
			c := f.Client(t, "tok")
			n := len(f.Requests())
			got, err := security.ConfirmFinding(t.Context(), c, widgetRef, security.ClassCode, tc.id)
			if err != nil || got != tc.want {
				t.Errorf("ConfirmFinding = %v, %v; want %v", got, err, tc.want)
			}
			if r := routes(f, n); !slices.Equal(r, tc.reads) {
				t.Errorf("sent %v, want %v", r, tc.reads)
			}
		})
	}
}

func TestConfirmFindingNeverReadsALostPermissionAsADeparture(t *testing.T) {
	t.Run("a_404_with_the_role_lost", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleRead)
		_, err := security.ConfirmFinding(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassDependency, "7")
		if e := asError(t, err); e.Code != forgeapi.CodeRoleRequired || !slices.Equal(e.Needs, []string{"push"}) {
			t.Errorf("err = (%q, %v), want role_required naming push", e.Code, e.Needs)
		}
	})
	t.Run("a_404_on_a_repository_gone", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
		gone := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octo/gone"}
		presence, err := security.ConfirmFinding(t.Context(), f.Client(t, "tok"), gone, security.ClassCode, "7")
		if e := asError(t, err); presence != security.PresenceUnknown || e.Kind != forgeapi.KindNotFound {
			t.Errorf("ConfirmFinding = %v, (%v, %q); want unknown and the repository read's not_found", presence, e.Kind, e.Code)
		}
	})
	t.Run("a_secret_404", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
		c := f.Client(t, "tok")
		n := len(f.Requests())
		_, err := security.ConfirmFinding(t.Context(), c, widgetRef, security.ClassSecret, "42")
		if e := asError(t, err); e.Code != forgeapi.CodeAnswerAmbiguous {
			t.Errorf("err = %q, want answer_ambiguous", e.Code)
		}
		if r := routes(f, n); !slices.Equal(r, []string{secretList + "/42"}) {
			t.Errorf("sent %v, want the alert read alone", r)
		}
	})
	t.Run("a_502", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
		f.Answer(codeList+"/4", http.StatusBadGateway, nil, `{"message":"Bad Gateway"}`)
		presence, err := security.ConfirmFinding(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, "4")
		if presence != security.PresenceUnknown || asError(t, err).Status != http.StatusBadGateway {
			t.Errorf("ConfirmFinding = %v, %v; want unknown and the 502", presence, err)
		}
	})
}

func TestConfirmFindingReadsTheSecretAlertWithoutItsSecret(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleAdmin)
	f.Security.Add(repoName, githubtest.AlertSecret, records(t, "secret-scanning-alert-open.json")[0])
	c := f.Client(t, "tok")
	n := len(f.Requests())
	got, err := security.ConfirmFinding(t.Context(), c, widgetRef, security.ClassSecret, "42")
	if err != nil || got != security.PresenceOpen {
		t.Fatalf("ConfirmFinding = %v, %v; want open", got, err)
	}
	if r := sent(f, n); len(r) != 1 || r[0].Query != "hide_secret=true" {
		t.Errorf("sent %v, want the alert read with hide_secret=true", r)
	}
}

func TestStoredAlertReopenedBehindTheWalkIsConfirmedOpen(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	rows := numbered(records(t, "code-scanning-alert-items.json")[0], 101)
	rows[100]["state"] = "dismissed" // alert 101, newest, on page one
	for _, r := range rows {
		f.Security.Add(repoName, githubtest.AlertCode, r)
	}
	c := f.Client(t, "tok")
	first, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, nil, forgeapi.WithPageBound(50))
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	// Alert 101 reopens and alert 100 is fixed, both on page one, so the
	// second page holds no repeat and the walk lacks 101.
	f.Security.SetState(repoName, githubtest.AlertCode, 101, "open")
	f.Security.SetState(repoName, githubtest.AlertCode, 100, "fixed")
	seen := map[string]bool{}
	for page, after := first, first.Next; ; {
		for _, x := range page.Items {
			if seen[x.ID] {
				t.Fatalf("alert %s answered twice", x.ID)
			}
			seen[x.ID] = true
		}
		if after == "" {
			break
		}
		if page, err = security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, nil, forgeapi.WithPageBound(50), forgeapi.WithAfter(after)); err != nil {
			t.Fatalf("later page: %v", err)
		}
		after = page.Next
	}
	if seen["101"] {
		t.Fatalf("the walk answered alert 101; want it missing")
	}
	if got, err := security.ConfirmFinding(t.Context(), c, widgetRef, security.ClassCode, "101"); err != nil || got != security.PresenceOpen {
		t.Errorf("ConfirmFinding(101) = %v, %v; want open", got, err)
	}
}

func TestConfirmFindingRefusesAnIDThatIsNoAlertNumber(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
	c := f.Client(t, "tok")
	n := len(f.Requests())
	for _, id := range []string{"", "0", "-3", "01", "+4", "4a", "4/../5"} {
		if _, err := security.ConfirmFinding(t.Context(), c, widgetRef, security.ClassCode, id); asError(t, err).Code != forgeapi.CodeRequestInvalid {
			t.Errorf("ConfirmFinding(%q) = %v, want request_invalid", id, err)
		}
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}
