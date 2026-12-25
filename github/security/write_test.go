package security_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/security"
)

// The request bodies and their members are the PATCH bodies GitHub's REST
// description gives each class's alert route (api.github.com 2026-03-10);
// the GHES floors are from its enterprise-server 3.19 to 3.23 descriptions.

// seeded is a fake holding every alert of GitHub's examples, the account
// holding r.
func seeded(t *testing.T, p forgeapi.Product, r role) *githubtest.Fake {
	t.Helper()
	f := estate(t, p, r)
	for file, class := range map[string]githubtest.AlertClass{
		"code-scanning-alert-items.json":        githubtest.AlertCode,
		"dependabot-alerts-for-repository.json": githubtest.AlertDependabot,
		"secret-scanning-alert-list.json":       githubtest.AlertSecret,
		"secret-scanning-alert-open.json":       githubtest.AlertSecret,
	} {
		for _, rec := range records(t, file) {
			f.Security.Add(repoName, class, rec)
		}
	}
	return f
}

// patched is the one PATCH f answered after its first n requests, its
// route and body decoded.
func patched(t *testing.T, f *githubtest.Fake, n int) (string, map[string]any) {
	t.Helper()
	var route string
	var body map[string]any
	count := 0
	for _, r := range sent(f, n) {
		if strings.HasPrefix(r.Route, "PATCH ") {
			count++
			route = r.Route
			if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
				t.Fatalf("Setup: a body that does not decode: %v", err)
			}
		}
	}
	if count != 1 {
		t.Fatalf("sent %d writes, want one: %v", count, routes(f, n))
	}
	return route, body
}

func TestSetStateSendsEachClassesBody(t *testing.T) {
	cases := []struct {
		want   map[string]any
		check  func(t *testing.T, got security.Finding)
		name   string
		route  string
		id     string
		change security.StateChange
		class  security.Class
	}{
		{
			name: "dismiss_a_code_alert", class: security.ClassCode, id: "4",
			change: security.StateChange{State: security.StateDismissed, Reason: security.ReasonWontFix, Comment: "vendored"},
			route:  "PATCH /repos/octo/widgets/code-scanning/alerts/4",
			want:   map[string]any{"state": "dismissed", "dismissed_reason": "won't fix", "dismissed_comment": "vendored"},
			check: func(t *testing.T, got security.Finding) {
				if got.State != security.StateDismissed || got.Closure.Reason != security.ReasonWontFix || got.Closure.Comment != "vendored" ||
					got.Closure.By == nil || got.Closure.By.Login != "octo-user" || got.Closure.At.IsZero() {
					t.Errorf("answer = %+v, want the dismissal by octo-user", got.Closure)
				}
			},
		},
		{
			name: "file_a_code_dismissal_request", class: security.ClassCode, id: "4",
			change: security.StateChange{State: security.StateDismissed, Reason: security.ReasonMitigated, DismissalRequest: true},
			route:  "PATCH /repos/octo/widgets/code-scanning/alerts/4",
			want:   map[string]any{"state": "dismissed", "dismissed_reason": "mitigated", "create_request": true},
		},
		{
			name: "reopen_a_code_alert", class: security.ClassCode, id: "3",
			change: security.StateChange{State: security.StateOpen},
			route:  "PATCH /repos/octo/widgets/code-scanning/alerts/3",
			want:   map[string]any{"state": "open"},
			check: func(t *testing.T, got security.Finding) {
				if got.State != security.StateOpen || got.Closure.By != nil || got.Closure.Reason != security.ReasonUnknown {
					t.Errorf("answer = (%v, %+v), want open with no closure", got.State, got.Closure)
				}
			},
		},
		{
			name: "dismiss_a_dependabot_alert", class: security.ClassDependency, id: "1",
			change: security.StateChange{State: security.StateDismissed, Reason: security.ReasonTolerableRisk},
			route:  "PATCH /repos/octo/widgets/dependabot/alerts/1",
			want:   map[string]any{"state": "dismissed", "dismissed_reason": "tolerable_risk"},
		},
		{
			name: "resolve_a_secret_alert", class: security.ClassSecret, id: "42",
			change: security.StateChange{State: security.StateResolved, Reason: security.ReasonRevoked, Comment: "rotated"},
			route:  "PATCH /repos/octo/widgets/secret-scanning/alerts/42",
			want:   map[string]any{"state": "resolved", "resolution": "revoked", "resolution_comment": "rotated"},
			check: func(t *testing.T, got security.Finding) {
				if got.State != security.StateResolved || got.Closure.Reason != security.ReasonRevoked || got.Closure.Comment != "rotated" {
					t.Errorf("answer = (%v, %+v), want resolved, revoked", got.State, got.Closure)
				}
			},
		},
		{
			name: "reopen_a_secret_alert_with_a_comment", class: security.ClassSecret, id: "2",
			change: security.StateChange{State: security.StateOpen, Comment: "still live"},
			route:  "PATCH /repos/octo/widgets/secret-scanning/alerts/2",
			want:   map[string]any{"state": "open", "resolution_comment": "still live"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
			c := f.Client(t, "tok")
			n := len(f.Requests())
			got, err := security.SetState(t.Context(), c, widgetRef, tc.class, tc.id, tc.change)
			if err != nil {
				t.Fatalf("SetState: %v", err)
			}
			route, body := patched(t, f, n)
			if route != tc.route || !maps.Equal(body, tc.want) {
				t.Errorf("sent %s %v, want %s %v", route, body, tc.route, tc.want)
			}
			if got.ID != tc.id || got.Class != tc.class {
				t.Errorf("answer = alert %s of %v, want %s", got.ID, got.Class, tc.id)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestSetStateRefusesWhatTheClassDoesNotTakeBeforeAnyRequest(t *testing.T) {
	cases := []struct {
		name   string
		change security.StateChange
		class  security.Class
	}{
		{"another_classes_reason", security.StateChange{State: security.StateDismissed, Reason: security.ReasonFixStarted}, security.ClassCode},
		{"a_closing_with_no_reason", security.StateChange{State: security.StateDismissed}, security.ClassDependency},
		{"a_secret_dismissal", security.StateChange{State: security.StateDismissed, Reason: security.ReasonRevoked}, security.ClassSecret},
		{"a_code_resolution", security.StateChange{State: security.StateResolved, Reason: security.ReasonFalsePositive}, security.ClassCode},
		{"fixed_which_no_write_sets", security.StateChange{State: security.StateFixed}, security.ClassCode},
		{"a_reopening_with_a_reason", security.StateChange{State: security.StateOpen, Reason: security.ReasonWontFix}, security.ClassCode},
		{"a_code_reopening_with_a_comment", security.StateChange{State: security.StateOpen, Comment: "x"}, security.ClassCode},
		{"a_dependabot_dismissal_request", security.StateChange{State: security.StateDismissed, Reason: security.ReasonInaccurate, DismissalRequest: true}, security.ClassDependency},
		{"no_class", security.StateChange{State: security.StateOpen}, security.ClassUnknown},
	}
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	c := f.Client(t, "tok")
	n := len(f.Requests())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := security.SetState(t.Context(), c, widgetRef, tc.class, "4", tc.change)
			if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("SetState = %q, want request_invalid", e.Code)
			}
		})
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}

func TestAnAlertWriteIsSentOnceAndItsLostAnswerIsUnknown(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	f.Answer("PATCH /repos/octo/widgets/code-scanning/alerts/4", http.StatusBadGateway, nil, `{"message":"Bad Gateway"}`)
	c := f.Client(t, "tok", forgeapi.WithRetries(3))
	n := len(f.Requests())
	_, err := security.SetState(t.Context(), c, widgetRef, security.ClassCode, "4", security.StateChange{State: security.StateDismissed, Reason: security.ReasonMitigated})
	if e := asError(t, err); e.Code != forgeapi.CodeOutcomeUnknown || e.Retryable {
		t.Errorf("err = (%q, retryable %v), want outcome_unknown, not retryable", e.Code, e.Retryable)
	}
	if got := routes(f, n); !slices.Equal(got, []string{"PATCH /repos/octo/widgets/code-scanning/alerts/4"}) {
		t.Errorf("sent %v, want the one write", got)
	}
}

func TestAnAlertWritesRefusalNamesItsCause(t *testing.T) {
	t.Run("below_the_role", func(t *testing.T) {
		f := seeded(t, forgeapi.ProductGitHubCom, roleWrite)
		f.Answer("PATCH /repos/octo/widgets/secret-scanning/alerts/42", http.StatusForbidden, nil, `{"message":"Must have admin rights to Repository."}`)
		c := f.Client(t, "tok")
		n := len(f.Requests())
		_, err := security.SetState(t.Context(), c, widgetRef, security.ClassSecret, "42", security.StateChange{State: security.StateResolved, Reason: security.ReasonRevoked})
		if e := asError(t, err); e.Code != forgeapi.CodeRoleRequired || !slices.Equal(e.Needs, []string{"admin"}) {
			t.Errorf("err = (%q, %v), want role_required naming admin", e.Code, e.Needs)
		}
		want := []string{"PATCH /repos/octo/widgets/secret-scanning/alerts/42", repoRead}
		if got := routes(f, n); !slices.Equal(got, want) {
			t.Errorf("sent %v, want %v", got, want)
		}
	})
	t.Run("the_role_held", func(t *testing.T) {
		f := seeded(t, forgeapi.ProductGitHubCom, roleWrite)
		f.Answer("PATCH /repos/octo/widgets/code-scanning/alerts/4", http.StatusForbidden, nil, `{"message":"Resource not accessible by integration"}`)
		_, err := security.Assign(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassCode, "4", []string{"octo-user"})
		if e := asError(t, err); e.Kind != forgeapi.KindForbidden || e.Code == forgeapi.CodeRoleRequired {
			t.Errorf("err = (%v, %q), want the base's forbidden mapping", e.Kind, e.Code)
		}
	})
}

func TestAssignSendsEachClassesAssignees(t *testing.T) {
	cases := []struct {
		want   map[string]any
		name   string
		route  string
		id     string
		logins []string
		class  security.Class
		count  int
	}{
		{name: "code", class: security.ClassCode, id: "4", logins: []string{"ada", "bo"}, route: "PATCH /repos/octo/widgets/code-scanning/alerts/4", want: map[string]any{"assignees": []any{"ada", "bo"}}, count: 2},
		{name: "dependabot_cleared", class: security.ClassDependency, id: "2", route: "PATCH /repos/octo/widgets/dependabot/alerts/2", want: map[string]any{"assignees": []any{}}},
		{name: "secret", class: security.ClassSecret, id: "42", logins: []string{"ada"}, route: "PATCH /repos/octo/widgets/secret-scanning/alerts/42", want: map[string]any{"assignee": "ada"}, count: 1},
		{name: "secret_cleared", class: security.ClassSecret, id: "2", route: "PATCH /repos/octo/widgets/secret-scanning/alerts/2", want: map[string]any{"assignee": nil}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
			c := f.Client(t, "tok")
			n := len(f.Requests())
			got, err := security.Assign(t.Context(), c, widgetRef, tc.class, tc.id, tc.logins)
			if err != nil {
				t.Fatalf("Assign: %v", err)
			}
			route, body := patched(t, f, n)
			if route != tc.route || !equalJSON(body, tc.want) {
				t.Errorf("sent %s %v, want %s %v", route, body, tc.route, tc.want)
			}
			if len(got.Assignees) != tc.count || tc.count > 0 && got.Assignees[0].Login != tc.logins[0] {
				t.Errorf("Assignees = %+v, want %v", got.Assignees, tc.logins)
			}
		})
	}
	t.Run("two_on_a_secret_alert", func(t *testing.T) {
		f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
		c := f.Client(t, "tok")
		n := len(f.Requests())
		_, err := security.Assign(t.Context(), c, widgetRef, security.ClassSecret, "42", []string{"ada", "bo"})
		if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || len(sent(f, n)) != 0 {
			t.Errorf("Assign = %q after %d requests, want request_invalid with none", e.Code, len(sent(f, n)))
		}
	})
}

func equalJSON(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestSetValiditySendsTheOverride(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	c := f.Client(t, "tok")
	n := len(f.Requests())
	got, err := security.SetValidity(t.Context(), c, widgetRef, "42", security.ValidityActive)
	if err != nil || got.Secret.Validity != security.ValidityActive {
		t.Fatalf("SetValidity = %v, %v; want active", got.Secret.Validity, err)
	}
	if _, body := patched(t, f, n); !equalJSON(body, map[string]any{"validity": "active"}) {
		t.Errorf("sent %v, want validity active", body)
	}
	n = len(f.Requests())
	got, err = security.ClearValidity(t.Context(), c, widgetRef, "42")
	if err != nil || got.Secret.Validity != security.ValidityUnknown {
		t.Fatalf("ClearValidity = %v, %v; want GitHub's unknown", got.Secret.Validity, err)
	}
	if _, body := patched(t, f, n); !equalJSON(body, map[string]any{"validity": nil}) {
		t.Errorf("sent %v, want a null validity", body)
	}
	n = len(f.Requests())
	if _, err := security.SetValidity(t.Context(), c, widgetRef, "42", security.ValidityUnknown); asError(t, err).Code != forgeapi.CodeRequestInvalid {
		t.Errorf("SetValidity(unknown) = %v, want request_invalid", err)
	}
	if got := len(sent(f, n)); got != 0 {
		t.Errorf("sent %d requests, want none", got)
	}
}

func TestAWriteMemberBelowItsGHESFloorIsRefusedBeforeTheWrite(t *testing.T) {
	cases := []struct {
		run     func(c *forgeapi.Client) error
		name    string
		version string
		served  bool
	}{
		{name: "secret_assignee_at_3.19", version: "3.19.0", run: func(c *forgeapi.Client) error {
			_, err := security.Assign(t.Context(), c, widgetRef, security.ClassSecret, "42", []string{"ada"})
			return err
		}},
		{name: "secret_assignee_at_3.20", version: "3.20.0", served: true, run: func(c *forgeapi.Client) error {
			_, err := security.Assign(t.Context(), c, widgetRef, security.ClassSecret, "42", []string{"ada"})
			return err
		}},
		{name: "code_assignees_at_3.19", version: "3.19.0", served: true, run: func(c *forgeapi.Client) error {
			_, err := security.Assign(t.Context(), c, widgetRef, security.ClassCode, "4", []string{"ada"})
			return err
		}},
		{name: "validity_at_3.21", version: "3.21.0", run: func(c *forgeapi.Client) error {
			_, err := security.SetValidity(t.Context(), c, widgetRef, "42", security.ValidityInactive)
			return err
		}},
		{name: "validity_cleared_at_3.21", version: "3.21.0", run: func(c *forgeapi.Client) error {
			_, err := security.ClearValidity(t.Context(), c, widgetRef, "42")
			return err
		}},
		{name: "validity_at_3.22", version: "3.22.0", served: true, run: func(c *forgeapi.Client) error {
			_, err := security.SetValidity(t.Context(), c, widgetRef, "42", security.ValidityInactive)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGHES, roleAdmin)
			f.SetInstalledVersion(tc.version)
			c := f.Client(t, "tok")
			n := len(f.Requests())
			err := tc.run(c)
			writes := 0
			for _, r := range routes(f, n) {
				if strings.HasPrefix(r, "PATCH ") {
					writes++
				}
			}
			switch {
			case tc.served && (err != nil || writes != 1):
				t.Errorf("= %v after %d writes, want the write sent", err, writes)
			case !tc.served && (asError(t, err).Code != forgeapi.CodeCapabilityUnsupported || writes != 0):
				t.Errorf("= %v after %d writes, want capability_unsupported with none", err, writes)
			}
		})
	}
}

func TestASecretWritesAnswerNeverReachesTheFinding(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom, roleAdmin)
	r := records(t, "secret-scanning-alert-open.json")[0]
	r["secret"] = planted
	f.Security.Add(repoName, githubtest.AlertSecret, r)
	got, err := security.SetState(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassSecret, "42",
		security.StateChange{State: security.StateResolved, Reason: security.ReasonUsedInTests})
	if err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if strings.Contains(strings.Join(texts([]security.Finding{got}), "\n"), planted) {
		t.Errorf("the answer's finding holds the planted secret")
	}
}
