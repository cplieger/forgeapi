package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
)

// The expected values in this file are GitHub's REST description for API
// version 2026-03-10 (github/rest-api-description, api.github.com.2026-03-10.json:
// the issue schema's state_reason enum, the lock route's lock_reason enum and
// components/examples/issue) and the GraphQL schema's Actor implementations
// (https://docs.github.com/public/fpt/schema.docs.graphql).

const (
	githubIssuesRoute = "GET /api/v3/repos/example/example/issues"
	githubIssueRoute  = "GET /api/v3/repos/example/example/issues/1347"
)

// githubExampleIssue is the REST description's issue example, cut to the
// keys the decoder reads.
const githubExampleIssue = `{"id":1,"number":1347,"state":"open","state_reason":"completed","title":"Found a bug",
"body":"I'm having a problem with this.","user":{"login":"octocat","id":1,"type":"User"},
"labels":[{"id":208045946,"name":"bug","description":"Something isn't working","color":"f29513"}],
"locked":true,"active_lock_reason":"too heated","comments":0,"closed_at":null,
"created_at":"2011-04-22T13:33:48Z","updated_at":"2011-04-22T13:33:48Z",
"html_url":"https://github.com/octocat/Hello-World/issues/1347","type":{"id":410,"name":"Task"}}`

func TestGitHubReadIssueAnswersEveryFieldTheRecordSends(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, githubIssueRoute: githubExampleIssue})
	got, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 1347})
	if err != nil {
		t.Fatalf("ReadIssue = %v, want the issue", err)
	}
	created := time.Date(2011, 4, 22, 13, 33, 48, 0, time.UTC)
	want := Issue{
		Ref: IssueRef{Number: 1347}, Repo: githubTestRef(), ForgeID: 1, Title: "Found a bug",
		Body: "I'm having a problem with this.", Author: "octocat", AuthorKind: AccountKindUser,
		WebURL:   "https://github.com/octocat/Hello-World/issues/1347",
		Labels:   []Label{{Name: "bug", Color: "#f29513", Description: "Something isn't working", OpenIssues: CountUnknown, ClosedIssues: CountUnknown, OpenPullRequests: CountUnknown}},
		Comments: 0, CreatedAt: created, UpdatedAt: created, State: IssueStateOpen,
		CloseReason: CloseCompleted, TypeName: "Task", Locked: true, LockReason: LockTooHeated,
	}
	if got.Ref != want.Ref || got.ForgeID != want.ForgeID || got.Title != want.Title || got.Body != want.Body ||
		got.Author != want.Author || got.AuthorKind != want.AuthorKind || got.WebURL != want.WebURL ||
		!slices.Equal(got.Labels, want.Labels) || got.Comments != want.Comments || !got.CreatedAt.Equal(created) ||
		!got.UpdatedAt.Equal(created) || !got.ClosedAt.IsZero() || got.State != want.State ||
		got.CloseReason != want.CloseReason || got.TypeName != want.TypeName || got.Locked != want.Locked ||
		got.LockReason != want.LockReason || got.Repo != want.Repo {
		t.Errorf("ReadIssue = %+v, want %+v", got, want)
	}
}

func TestGitHubMapsEveryStateReasonLockReasonAndAuthorType(t *testing.T) {
	for _, test := range []struct {
		name, field, value string
		check              func(Issue) bool
	}{
		{name: "completed", field: "state_reason", value: "completed", check: func(i Issue) bool { return i.CloseReason == CloseCompleted }},
		{name: "reopened", field: "state_reason", value: "reopened", check: func(i Issue) bool { return i.CloseReason == CloseReopened }},
		{name: "not_planned", field: "state_reason", value: "not_planned", check: func(i Issue) bool { return i.CloseReason == CloseNotPlanned }},
		{name: "duplicate", field: "state_reason", value: "duplicate", check: func(i Issue) bool { return i.CloseReason == CloseDuplicate }},
		{name: "off_topic", field: "active_lock_reason", value: "off-topic", check: func(i Issue) bool { return i.LockReason == LockOffTopic }},
		{name: "too_heated", field: "active_lock_reason", value: "too heated", check: func(i Issue) bool { return i.LockReason == LockTooHeated }},
		{name: "resolved", field: "active_lock_reason", value: "resolved", check: func(i Issue) bool { return i.LockReason == LockResolved }},
		{name: "spam", field: "active_lock_reason", value: "spam", check: func(i Issue) bool { return i.LockReason == LockSpam }},
		{name: "user", field: "type", value: "User", check: func(i Issue) bool { return i.AuthorKind == AccountKindUser }},
		{name: "bot", field: "type", value: "Bot", check: func(i Issue) bool { return i.AuthorKind == AccountKindBot }},
		{name: "organization", field: "type", value: "Organization", check: func(i Issue) bool { return i.AuthorKind == AccountKindOrganization }},
		{name: "mannequin", field: "type", value: "Mannequin", check: func(i Issue) bool { return i.AuthorKind == AccountKindMannequin }},
		{name: "enterprise_user", field: "type", value: "EnterpriseUserAccount", check: func(i Issue) bool { return i.AuthorKind == AccountKindEnterpriseUser }},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `{"id":1,"number":1347,"state":"closed","` + test.field + `":"` + test.value + `","user":{"login":"octocat"}}`
			if test.field == "type" {
				body = `{"id":1,"number":1347,"state":"closed","user":{"login":"octocat","type":"` + test.value + `"}}`
			}
			h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, githubIssueRoute: body})
			got, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 1347})
			if err != nil {
				t.Fatalf("ReadIssue = %v, want the issue", err)
			}
			if !test.check(got) || got.State != IssueStateClosed {
				t.Errorf("ReadIssue of %s %q = %+v, want its member", test.field, test.value, got)
			}
			if n := h.spy.times("UnknownEnumValue:issue state reason (rest)") + h.spy.times("UnknownEnumValue:issue lock reason (rest)") + h.spy.times("UnknownEnumValue:author type (rest)"); n != 0 {
				t.Errorf("a mapped member counted %d unknown value(s), want 0", n)
			}
		})
	}
}

func TestGitHubAnUnknownIssueMemberIsCountedAndReadUnknown(t *testing.T) {
	body := `{"id":1,"number":1347,"state":"archived","state_reason":"abandoned","active_lock_reason":"stale"}`
	h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, githubIssueRoute: body})
	got, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 1347})
	if err != nil {
		t.Fatalf("ReadIssue = %v, want the issue", err)
	}
	if got.State != IssueStateUnknown || got.CloseReason != CloseReasonUnknown || got.LockReason != LockReasonUnknown {
		t.Errorf("ReadIssue of unknown members = %v %v %v, want each unknown", got.State, got.CloseReason, got.LockReason)
	}
	for _, field := range []string{"issue state (rest)", "issue state reason (rest)", "issue lock reason (rest)"} {
		if n := h.spy.times("UnknownEnumValue:" + field); n != 1 {
			t.Errorf("the unknown-value counter for %s fired %d time(s), want 1", field, n)
		}
	}
}

func TestGitHubReadIssueOfAPullRequestsNumberIsNotFound(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{
		githubVersionsRoute:                          githubServedVersions,
		"GET /api/v3/repos/example/example/issues/2": recorded.raw(t, "rest_issue_that_is_a_pull_request"),
	})
	_, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 2})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Kind != KindNotFound || fe.Code != "" {
		t.Fatalf("ReadIssue of a pull request's number = %v, want KindNotFound with no code", err)
	}
}

// githubServedHarness is a harness over handler, which answers every
// request and whose requests the instance records.
func githubServedHarness(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *githubHarness {
	t.Helper()
	in := githubNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+r.URL.EscapedPath())
		in.queries[r.Method+" "+r.URL.EscapedPath()] = r.URL.Query()
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.EscapedPath() == "/api/v3/versions" {
			_, _ = w.Write([]byte(githubServedVersions))
			return
		}
		handler(w, r)
	}))
	t.Cleanup(in.server.Close)
	return githubNewHarnessOver(t, in)
}

// githubWrite writes body, failing the test where the write fails.
func githubWrite(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("Setup: writing an answer: %v", err)
	}
}

// GitHub answers a transferred issue's old address with a redirect to its
// name-addressed home, /repos/{owner}/{repo}/issues/{number}, where a renamed
// repository's redirect is id-addressed.
func TestGitHubReadIssueReadsATransferredIssueWhereItNowLives(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v3/repos/example/example/issues/1":
			http.Redirect(w, r, "/api/v3/repos/example/elsewhere/issues/7", http.StatusMovedPermanently)
		case "/api/v3/repos/example/elsewhere/issues/7":
			githubWrite(t, w, `{"id":9,"number":7,"state":"open","title":"moved"}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	got, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 1})
	if err != nil {
		t.Fatalf("ReadIssue of a transferred issue = %v, want it read where it lives", err)
	}
	if got.Repo != githubRepoRef("example/elsewhere") || got.Ref.Number != 7 {
		t.Errorf("ReadIssue of a transferred issue = #%d in %s, want #7 in example/elsewhere", got.Ref.Number, got.Repo.Selector)
	}
}

func TestGitHubAMovedRepositorysIssueReadRefusesWithItsNewHome(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v3/repos/example/example/issues/1":
			http.Redirect(w, r, "/api/v3/repositories/77/issues/1", http.StatusMovedPermanently)
		case "/api/v3/repositories/77/issues/1":
			githubWrite(t, w, `{"id":9,"number":1,"state":"open"}`)
		case "/api/v3/repositories/77":
			githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	_, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 1})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != 77 ||
		fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
		t.Fatalf("ReadIssue on a renamed repository = %v, want %s naming example/renamed", err, CodeRepoRefStale)
	}
}

func TestGitHubListIssuesDropsPullRequestsAndSendsItsFilters(t *testing.T) {
	recorded := githubReadCaptures(t)
	rows := `[` + recorded.raw(t, "rest_issue") + `,` + recorded.raw(t, "rest_issue_that_is_a_pull_request") + `]`
	for _, test := range []struct {
		name        string
		opts        []ListOption
		state, lbls string
	}{
		{name: "no_option", state: "open"},
		{name: "closed", opts: []ListOption{WithState(ListStateClosed)}, state: "closed"},
		{name: "all", opts: []ListOption{WithState(ListStateAll)}, state: "all"},
		{name: "open_with_labels", opts: []ListOption{WithState(ListStateOpen), WithLabels("bug", "ui")}, state: "open", lbls: "bug,ui"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, githubIssuesRoute: rows})
			page, err := h.client.ListIssues(t.Context(), githubTestRef(), test.opts...)
			if err != nil {
				t.Fatalf("ListIssues = %v, want the page", err)
			}
			if len(page.Items) != 1 || page.Items[0].Ref.Number != 1 || page.Moved != nil {
				t.Errorf("ListIssues = %+v, want issue #1 alone: the pull request row is dropped", page.Items)
			}
			q := h.instance.queries[githubIssuesRoute]
			if q.Get("state") != test.state || q.Get("labels") != test.lbls {
				t.Errorf("ListIssues sent state=%q labels=%q, want %q and %q", q.Get("state"), q.Get("labels"), test.state, test.lbls)
			}
		})
	}
}

func TestGitHubListIssuesOnAMovedRepositoryNamesItsNewHome(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v3/repos/example/example/issues":
			http.Redirect(w, r, "/api/v3/repositories/77/issues?"+r.URL.RawQuery, http.StatusMovedPermanently)
		case "/api/v3/repositories/77/issues":
			githubWrite(t, w, `[{"id":9,"number":1,"state":"open"}]`)
		case "/api/v3/repositories/77":
			githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	page, err := h.client.ListIssues(t.Context(), githubTestRef())
	if err != nil {
		t.Fatalf("ListIssues on a renamed repository = %v, want its new home's rows", err)
	}
	if page.Moved == nil || page.Moved.ForgeID != 77 || page.Moved.To == nil || page.Moved.To.Ref.Selector != "example/renamed" {
		t.Fatalf("ListIssues on a renamed repository = moved %+v, want example/renamed", page.Moved)
	}
	if len(page.Items) != 1 || page.Items[0].Repo.Selector != "example/renamed" {
		t.Errorf("ListIssues on a renamed repository = %+v, want one row of example/renamed", page.Items)
	}
}

// "Create an issue" documents a 410 Gone where the repository has its issues
// turned off, echoing the version it served the refusal under.
func TestGitHubCreateIssueAnswering410IsUnsupported(t *testing.T) {
	const route = "POST /api/v3/repos/example/example/issues"
	h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, route: `{"message":"Issues are disabled for this repo"}`})
	h.instance.status(route, http.StatusGone)
	h.instance.answerHeaders(route, http.Header{githubwire.HeaderVersionSelected: {githubwire.APIVersion}})
	_, err := h.client.CreateIssue(t.Context(), githubTestRef(), NewIssue{Title: "t"})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeCapabilityUnsupported || fe.Kind != KindUnsupported || fe.Status != http.StatusGone {
		t.Fatalf("CreateIssue answered 410 = %v, want %s at %v with the status", err, CodeCapabilityUnsupported, KindUnsupported)
	}
}

// "Get an issue" documents a 410 for an issue deleted from a repository the
// caller reads; a repository with its issues turned off answers the read 404.
func TestGitHubReadIssueAnswering410IsGone(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, githubIssueRoute: `{"message":"gone"}`})
	h.instance.status(githubIssueRoute, http.StatusGone)
	h.instance.answerHeaders(githubIssueRoute, http.Header{githubwire.HeaderVersionSelected: {githubwire.APIVersion}})
	_, err := h.client.ReadIssue(t.Context(), githubTestRef(), IssueRef{Number: 1347})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeGone || fe.Kind != KindNotFound || fe.Status != http.StatusGone {
		t.Fatalf("ReadIssue answered 410 = %v, want %s at %v with the status", err, CodeGone, KindNotFound)
	}
}

// The issue list documents no 410, and answers 200 with an empty page where
// the repository has its issues turned off, so a 410 there is no capability's.
func TestGitHubListIssuesAnswering410IsNoCapabilityRefusal(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubVersionsRoute: githubServedVersions, githubIssuesRoute: `{"message":"gone"}`})
	h.instance.status(githubIssuesRoute, http.StatusGone)
	h.instance.answerHeaders(githubIssuesRoute, http.Header{githubwire.HeaderVersionSelected: {githubwire.APIVersion}})
	_, err := h.client.ListIssues(t.Context(), githubTestRef())
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != "" || fe.Kind != KindNotFound || fe.Status != http.StatusGone {
		t.Fatalf("ListIssues answered 410 = %v, want %v with no code and the status", err, KindNotFound)
	}
}
