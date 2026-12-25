package forgeapi

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Expected values come from each forge's commit status sources at its pin:
// GitHub's GraphQL schema (StatusState, CheckStatusState, CheckConclusionState,
// the rollup's per-state counts) and "Create a commit status" at 2026-03-10;
// GitLab v19.6.3-ee lib/api/commit_statuses.rb (:59, :98-100),
// lib/api/entities/commit_status.rb (:19, :22, :25) and has_status.rb:9-23;
// Gitea v1.27.3 and Forgejo v17.0.3 modules/structs/status.go and
// routers/api/v1/repo/status.go, and Gitea main's running status.

const githubTestSHA = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"

// githubTestCommitID is the node id of githubTestSHA in the repository of id
// 7, in the GitHub fake's spelling.
const githubTestCommitID = "C_7_" + githubTestSHA

// githubRollupAnswer is a CommitRollup answer of one page whose contexts are
// nodes, with the per-state count arrays counts, and a next page at end where
// end is not empty.
func githubRollupAnswer(counts, end string, nodes ...string) string {
	return `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":{"__typename":"Commit","id":"` + githubTestCommitID + `","oid":"` + githubTestSHA + `",` +
		`"statusCheckRollup":{"contexts":{"totalCount":446,` + counts + `,"pageInfo":{"hasNextPage":` + strconv.FormatBool(end != "") + `,"endCursor":"` + end + `"},` +
		`"nodes":[` + strings.Join(nodes, ",") + `]}}}}}}`
}

func TestGitHubCommitStatusFoldsTheCommitItsRefNames(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubRollupAnswer(
		`"checkRunCountsByState":[{"state":"NEUTRAL","count":1}],"statusContextCountsByState":[{"state":"SUCCESS","count":1}]`, "",
		`{"__typename":"StatusContext","context":"ci/build","state":"SUCCESS","createdAt":"2026-01-01T00:00:00Z"}`,
		`{"__typename":"CheckRun","name":"lint","status":"COMPLETED","conclusion":"NEUTRAL","startedAt":"2026-01-01T00:01:00Z","completedAt":"2026-01-01T00:02:00Z"}`,
	)})
	got, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main")
	if err != nil {
		t.Fatalf("CommitStatus(main) = %v, want the fold", err)
	}
	if got.Ref != githubTestSHA || got.State != CheckPassing || got.Passing != 1 || got.Neutral != 1 || got.Total != 2 {
		t.Errorf("CommitStatus(main) = %+v, want the resolved commit, passing over one passing and one neutral check", got)
	}
	if len(got.Contexts) != 2 || got.Contexts[0].CreatedAt.IsZero() || got.Contexts[1].StartedAt.IsZero() || got.Contexts[1].FinishedAt.IsZero() {
		t.Errorf("CommitStatus contexts = %+v, want the status's createdAt and the check run's startedAt and completedAt", got.Contexts)
	}
	if vars := githubSearchSent(t, h); vars["ref"] != "main" || vars["first"] != float64(100) {
		t.Errorf("CommitStatus sent %v, want the ref as its expression and 100 a page", vars)
	}
}

func TestGitHubCommitStatusStopsAtItsPageBoundWithTheVerdictExact(t *testing.T) {
	h := githubNewHarness(t, nil)
	var afters []any
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent struct {
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Errorf("Setup: decoding the document: %v", err)
		}
		afters = append(afters, sent.Variables["after"])
		n := strconv.Itoa(len(afters))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(githubRollupAnswer(`"checkRunCountsByState":[],"statusContextCountsByState":[{"state":"SUCCESS","count":446}]`, "c"+n,
			`{"__typename":"StatusContext","context":"ci/`+n+`","state":"SUCCESS"}`)))
	})
	got, err := h.client.CommitStatus(t.Context(), githubTestRef(), githubTestSHA)
	if err != nil {
		t.Fatalf("CommitStatus = %v, want the fold", err)
	}
	if len(afters) != DefaultStatusPages || afters[0] != nil || afters[1] != "c1" {
		t.Errorf("CommitStatus read pages after %v, want %d pages, each after the last one's cursor", afters, DefaultStatusPages)
	}
	if got.Partial == nil || got.Partial.Reason != PartialPaginationCap || len(got.Contexts) != DefaultStatusPages {
		t.Errorf("CommitStatus at the bound = partial %+v with %d contexts, want the page cap and one name per page", got.Partial, len(got.Contexts))
	}
	if got.State != CheckPassing || got.Passing != 446 || got.Total != 446 {
		t.Errorf("CommitStatus at the bound = %v, %d of %d passing, want the whole collection's counts", got.State, got.Passing, got.Total)
	}
}

func TestGitHubCommitStatusMarksWhatItsErrorsLeftOut(t *testing.T) {
	answer := strings.TrimSuffix(githubRollupAnswer(`"checkRunCountsByState":[{"state":"SUCCESS","count":1}],"statusContextCountsByState":[]`, ""), "}")
	for _, test := range []struct {
		name, kind string
		path, data string
		want       PartialReason
	}{
		{name: "forbidden_at_the_rate_limit", kind: "FORBIDDEN", path: `["rateLimit"]`, data: strings.Replace(answer, `"rateLimit":{"cost":1}`, `"rateLimit":null`, 1)},
		{name: "refused_checks", kind: "FORBIDDEN", path: `["repository","object","statusCheckRollup","contexts","nodes"]`, data: answer, want: PartialForbidden},
		{name: "refused_at_the_rollup", kind: "FORBIDDEN", path: `["repository","object","statusCheckRollup"]`, data: answer, want: PartialForbidden},
		{name: "a_failed_resolver", kind: "INTERNAL", path: `["repository","object","statusCheckRollup","contexts","nodes"]`, data: answer, want: PartialGraphQLPartial},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: test.data + `,"errors":[{"type":"` + test.kind + `","message":"Resource not accessible by personal access token","path":` + test.path + `}]}`})
			got, err := h.client.CommitStatus(t.Context(), githubTestRef(), githubTestSHA)
			if err != nil {
				t.Fatalf("CommitStatus beside a %s error = %v, want the answer", test.kind, err)
			}
			switch {
			case test.want == PartialUnknown && (got.Partial != nil || got.State != CheckPassing || got.Total != 1):
				t.Errorf("CommitStatus beside a %s error at %s = %+v, want the verdict whole", test.kind, test.path, got)
			case test.want != PartialUnknown && (got.Partial == nil || got.Partial.Reason != test.want || got.State != CheckUnknown || got.Total != 0 || got.Passing != 0):
				t.Errorf("CommitStatus beside a %s error = %+v, want %v with no verdict and no count", test.kind, got, test.want)
			}
		})
	}
}

func TestGitHubCommitStatusAtAnObjectThatIsNoCommitIsRefused(t *testing.T) {
	for _, object := range []string{`{"__typename":"Tree"}`, `{"__typename":"Blob"}`, `{"__typename":"Tag"}`, `null`} {
		t.Run(object, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":` + object + `}}}`})
			_, err := h.client.CommitStatus(t.Context(), githubTestRef(), "bc57e2925a714c5f5696def079e395507a19424e")
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeRefInvalid || fe.Kind != KindNotFound {
				t.Errorf("CommitStatus at %s = %v, want %s, not found", object, err, CodeRefInvalid)
			}
		})
	}
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":{"__typename":"Commit","oid":"` + githubTestSHA + `","statusCheckRollup":null}}}}`})
	got, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main")
	if err != nil || got.State != CheckUnknown || got.Total != 0 || got.Ref != githubTestSHA || got.Partial != nil {
		t.Errorf("CommitStatus at a commit with no checks = (%+v, %v), want unknown over nothing, naming the commit", got, err)
	}
}

func TestGitHubCommitStatusRefusesARepositoryAnsweredWithoutItsNameOrID(t *testing.T) {
	answer := githubRollupAnswer(`"checkRunCountsByState":[],"statusContextCountsByState":[]`, "")
	for name, broken := range map[string]string{
		"no_id":   strings.Replace(answer, `"databaseId":7`, `"databaseId":0`, 1),
		"no_name": strings.Replace(answer, `"nameWithOwner":"example/example"`, `"nameWithOwner":""`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: broken})
			var fe *Error
			if _, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main"); !githubAsError(err, &fe) || fe.Code != CodeValidation || fe.Kind != KindUpstream {
				t.Errorf("CommitStatus answered %s = %v, want %s, KindUpstream", name, err, CodeValidation)
			}
		})
	}
}

func TestACommitStatusBoundOfZeroSendsNothing(t *testing.T) {
	h := githubNewHarness(t, nil, WithStatusPages(0))
	got, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main")
	if err != nil || got.Partial == nil || got.Partial.Reason != PartialPaginationCap || got.State != CheckUnknown || h.instance.count() != 0 {
		t.Errorf("CommitStatus under WithStatusPages(0) = (%+v, %v) after %d request(s), want the page cap and nothing sent", got, err, h.instance.count())
	}
}

func TestGitHubMapsEveryCheckStateItsSchemaDeclares(t *testing.T) {
	for _, test := range []struct {
		table   map[string]CheckState
		members []string
	}{
		{githubStatusStates, []string{"ERROR", "EXPECTED", "FAILURE", "PENDING", "SUCCESS"}},
		{githubCheckRunStates, []string{
			"ACTION_REQUIRED", "CANCELLED", "COMPLETED", "FAILURE", "IN_PROGRESS", "NEUTRAL", "PENDING", "QUEUED",
			"SKIPPED", "STALE", "STARTUP_FAILURE", "SUCCESS", "TIMED_OUT", "WAITING", "REQUESTED",
		}},
	} {
		for _, m := range test.members {
			if _, ok := test.table[githubMember(m)]; !ok {
				t.Errorf("%s, a member of GitHub's schema, is not mapped", m)
			}
		}
	}
	for raw, want := range map[string]CheckState{
		"SUCCESS": CheckPassing, "FAILURE": CheckFailing, "TIMED_OUT": CheckFailing, "ACTION_REQUIRED": CheckFailing,
		"NEUTRAL": CheckNeutral, "SKIPPED": CheckSkipped, "CANCELLED": CheckCancelled, "STALE": CheckNeutral,
		"QUEUED": CheckPending, "IN_PROGRESS": CheckPending,
	} {
		if got := githubCheckRunStates[githubMember(raw)]; got != want {
			t.Errorf("check run %s = %v, want %v", raw, got, want)
		}
	}
}

func TestGitLabCommitStatusReadsTheFullCommitItsRefNames(t *testing.T) {
	commit := "GET /api/v4/projects/" + gitlabTestEncoded + "/repository/commits/feature%2Fx"
	statuses := "GET /api/v4/projects/" + gitlabTestEncoded + "/repository/commits/" + githubTestSHA + "/statuses"
	h := gitlabNewHarness(t, map[string]string{
		commit: `{"id":"` + githubTestSHA + `"}`,
		statuses: `[{"id":1,"name":"test","status":"failed","created_at":"2026-01-01T00:00:00Z"},` +
			`{"id":2,"name":"build","status":"success","created_at":"2026-01-01T00:00:00Z","started_at":"2026-01-01T00:01:00Z","finished_at":"2026-01-01T00:02:00Z"},` +
			`{"id":3,"name":"test","status":"success","created_at":"2026-01-01T00:00:00Z"}]`,
	})
	got, err := h.client.CommitStatus(t.Context(), gitlabRepoRef(gitlabTestSelector), "feature/x")
	if err != nil {
		t.Fatalf("CommitStatus(feature/x) = %v, want the fold", err)
	}
	if got.Ref != githubTestSHA || got.State != CheckPassing || got.Total != 2 || len(got.Contexts) != 2 || got.Contexts[0].Name != "test" {
		t.Errorf("CommitStatus = %+v, want the commit read's id and each name once at its latest status", got)
	}
	if b := got.Contexts[1]; b.StartedAt.IsZero() || b.FinishedAt.IsZero() || b.CreatedAt.IsZero() {
		t.Errorf("CommitStatus build = %+v, want its three times", b)
	}
	if q := h.instance.queries[commit]; q.Get("stats") != "false" {
		t.Errorf("the commit read sent %v, want stats=false", q)
	}
	if q := h.instance.queries[statuses]; q.Get("per_page") != "100" || q.Get("page") != "1" {
		t.Errorf("the status read sent %v, want page 1 of 100", q)
	}
	for _, test := range fullIDSpellings {
		h = gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/" + gitlabTestEncoded + "/repository/commits/" + test.id + "/statuses": `[]`})
		if got, err := h.client.CommitStatus(t.Context(), gitlabRepoRef(gitlabTestSelector), test.asked); err != nil || got.Ref != test.id || len(h.instance.arrived()) != 1 {
			t.Errorf("CommitStatus at the full commit id %s = (%+v, %v) after %v, want the status read alone at %s", test.asked, got, err, h.instance.arrived(), test.id)
		}
	}
	h = gitlabNewHarness(t, map[string]string{commit: `{"id":"1f0e7b3"}`})
	_, err = h.client.CommitStatus(t.Context(), gitlabRepoRef(gitlabTestSelector), "feature/x")
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || len(h.instance.arrived()) != 1 {
		t.Errorf("CommitStatus whose commit read names no full id = %v after %v, want answer_mismatch with no status read", err, h.instance.arrived())
	}
}

func TestGitLabCommitStatusAtItsPageBoundHasNoVerdict(t *testing.T) {
	h := gitlabNewHarness(t, nil)
	pages := 0
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Next-Page", strconv.Itoa(pages+1))
		_, _ = w.Write([]byte(`[{"id":` + strconv.Itoa(pages) + `,"name":"job` + strconv.Itoa(pages) + `","status":"success"}]`))
	})
	got, err := h.client.CommitStatus(t.Context(), gitlabRepoRef(gitlabTestSelector), githubTestSHA)
	if err != nil {
		t.Fatalf("CommitStatus = %v, want the partial fold", err)
	}
	if pages != DefaultStatusPages || got.Partial == nil || got.Partial.Reason != PartialPaginationCap || got.State != CheckUnknown || got.Total != 0 || len(got.Contexts) != pages {
		t.Errorf("CommitStatus after %d page(s) = %+v, want %d pages, the page cap and no verdict over part of the statuses", pages, got, DefaultStatusPages)
	}
}

func TestGitLabMapsEveryStatusItsModelDeclares(t *testing.T) {
	for _, s := range []string{
		"created", "waiting_for_resource", "preparing", "waiting_for_callback", "pending", "running",
		"success", "failed", "canceling", "canceled", "skipped", "manual", "scheduled",
	} {
		if _, ok := gitlabCheckStates[s]; !ok {
			t.Errorf("%s, a status of GitLab's AVAILABLE_STATUSES, is not mapped", s)
		}
	}
}

func TestGiteaCommitStatusFoldsEveryPageOfTheLatestStatuses(t *testing.T) {
	const route = "GET /api/v1/repos/example/example/commits/feature%2Fx/status"
	h := giteaNewHarness(t, map[string]string{route: `{"sha":"` + githubTestSHA + `","state":"success","statuses":[` +
		`{"context":"build","status":"running","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"},{"context":"lint","status":"warning"}]}`})
	h.instance.answerHeader("X-Total-Count", "2")
	got, err := h.client.CommitStatus(t.Context(), giteaTestRef(), "feature/x")
	if err != nil {
		t.Fatalf("CommitStatus = %v, want the fold", err)
	}
	if got.Ref != githubTestSHA || got.State != CheckPending || got.Pending != 1 || got.Neutral != 1 || got.Unknown != 0 {
		t.Errorf("CommitStatus = %+v, want running read pending and the combined state never trusted", got)
	}
	if c := got.Contexts[0]; c.CreatedAt.IsZero() || c.UpdatedAt.IsZero() {
		t.Errorf("CommitStatus build = %+v, want both its times", c)
	}
	if q := h.instance.queries[route]; q.Get("limit") != strconv.Itoa(giteaTestMaxItems) || q.Get("page") != "1" {
		t.Errorf("CommitStatus sent %v, want page 1 at the stated maximum", q)
	}
	h = giteaNewHarness(t, nil)
	pages := 0
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		rows := make([]string, giteaTestMaxItems)
		for i := range rows {
			rows[i] = `{"context":"c` + strconv.Itoa(pages*100+i) + `","status":"success"}`
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Total-Count", "500")
		_, _ = w.Write([]byte(`{"sha":"` + githubTestSHA + `","statuses":[` + strings.Join(rows, ",") + `]}`))
	})
	got, err = h.client.CommitStatus(t.Context(), giteaTestRef(), githubTestSHA)
	if err != nil || pages != DefaultStatusPages || got.Partial == nil || got.Partial.Reason != PartialPaginationCap || got.State != CheckUnknown {
		t.Errorf("CommitStatus over 500 statuses = (%+v, %v) after %d page(s), want the page cap at %d pages and no verdict", got.Partial, err, pages, DefaultStatusPages)
	}
}

func TestGiteaCommitStatusReadsEveryLaterPageAtTheCommitTheFirstAnswered(t *testing.T) {
	const pushed = "9d3c5e7a1f2b4068ce91d0a7b3f5e2c4a6b8d0f1"
	for name, second := range map[string]string{"the_same_commit": githubTestSHA, "another_commit": pushed} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, nil)
			var paths giteaPaths
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := paths.add(r.URL.EscapedPath())
				sha, rows := githubTestSHA, make([]string, giteaTestMaxItems)
				if n > 1 {
					sha, rows = second, rows[:1]
				}
				for i := range rows {
					rows[i] = `{"context":"c` + strconv.Itoa(n*100+i) + `","status":"success"}`
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Total-Count", strconv.Itoa(giteaTestMaxItems+1))
				_, _ = w.Write([]byte(`{"sha":"` + sha + `","statuses":[` + strings.Join(rows, ",") + `]}`))
			})
			got, err := h.client.CommitStatus(t.Context(), giteaTestRef(), "feature/x")
			var fe *Error
			if refused := errors.As(err, &fe) && fe.Code == CodeAnswerMismatch; refused != (second == pushed) || !refused && (err != nil || len(got.Contexts) != giteaTestMaxItems+1 || got.Ref != githubTestSHA) {
				t.Errorf("CommitStatus whose second page answers %s = (%d contexts at %s, %v), want answer_mismatch %t", name, len(got.Contexts), got.Ref, err, second == pushed)
			}
			if got, want := paths.all(), "/api/v1/repos/example/example/commits/"+githubTestSHA+"/status"; len(got) != 2 || got[1] != want {
				t.Errorf("CommitStatus asked %v, want the second page at %s", got, want)
			}
		})
	}
}

// giteaZeroStatus is the combined status Forgejo and Gitea before 1.25
// answer for a page holding no status, every field zero, with no
// X-Total-Count (routers/api/v1/repo/status.go GetCombinedCommitStatusByRef
// at Forgejo v15.0.9, v16.0.7 and v17.0.1 and Gitea v1.24.0).
const giteaZeroStatus = `{"state":"","sha":"","total_count":0,"statuses":null,"repository":null,"commit_url":"","url":""}`

// A commit with no status reads as no check at a branch, a tag and a full
// commit id alike, its Ref as asked, in one request.
func TestGiteaCommitStatusReadsTheZeroAnswerAsNoCheck(t *testing.T) {
	for _, ref := range []string{"feature/x", "v1.0.0", githubTestSHA} {
		t.Run(ref, func(t *testing.T) {
			h := giteaNewHarness(t, nil)
			var paths giteaPaths
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths.add(r.URL.EscapedPath())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(giteaZeroStatus))
			})
			got, err := h.client.CommitStatus(t.Context(), giteaTestRef(), ref)
			if err != nil || got.Ref != ref || got.State != CheckUnknown || got.Total != 0 || got.Partial != nil || len(paths.all()) != 1 {
				t.Errorf("CommitStatus(%s) answered the zero status = (%+v, %v) after %d request(s), want no check at %s after one", ref, got, err, len(paths.all()), ref)
			}
		})
	}
}

// Forgejo answers every page holding no status with the zero answer, so a
// later page answering it ends the fold at the first page's commit with the
// statuses read so far.
func TestGiteaCommitStatusEndsTheFoldAtALaterZeroAnswer(t *testing.T) {
	h := giteaNewHarness(t, nil)
	var paths giteaPaths
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if paths.add(r.URL.EscapedPath()) > 1 {
			_, _ = w.Write([]byte(giteaZeroStatus))
			return
		}
		rows := make([]string, giteaTestMaxItems)
		for i := range rows {
			rows[i] = `{"context":"c` + strconv.Itoa(i) + `","status":"success"}`
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(giteaTestMaxItems+1))
		_, _ = w.Write([]byte(`{"sha":"` + githubTestSHA + `","statuses":[` + strings.Join(rows, ",") + `]}`))
	})
	got, err := h.client.CommitStatus(t.Context(), giteaTestRef(), "feature/x")
	if err != nil || got.Ref != githubTestSHA || got.Passing != giteaTestMaxItems || got.State != CheckPassing || got.Partial != nil {
		t.Errorf("CommitStatus whose second page is the zero answer = (%+v, %v), want the first page's %d passing checks at %s", got, err, giteaTestMaxItems, githubTestSHA)
	}
	if got, want := paths.all(), "/api/v1/repos/example/example/commits/"+githubTestSHA+"/status"; len(got) != 2 || got[1] != want {
		t.Errorf("CommitStatus asked %v, want the second page at %s", got, want)
	}
}

// A moved repository's later reads answer from its new home, so each page
// of a check fold and each row's status read is judged by its own answer,
// not by the one that named the move.
func TestGiteaChecksOnAMovedRepositoryReadEachPageByItsOwnAnswer(t *testing.T) {
	const (
		old     = "/api/v1/repos/example/example"
		renamed = "/api/v1/repos/example/renamed"
	)
	rows := make([]string, giteaTestMaxItems)
	for i := range rows {
		rows[i] = `{"context":"c` + strconv.Itoa(i) + `","status":"success"}`
	}
	pull := strings.NewReplacer(`"state":"closed"`, `"state":"open"`, `"example/example"`, `"example/renamed"`).Replace(giteaPullRow(1, 9, false))
	h := giteaNewHarness(t, nil)
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path := r.URL.EscapedPath(); {
		case strings.HasPrefix(path, old+"/"):
			http.Redirect(w, r, renamed+strings.TrimPrefix(path, old)+"?"+r.URL.RawQuery, http.StatusMovedPermanently)
		case path == renamed+"/commits/feature%2Fx/status":
			w.Header().Set("X-Total-Count", strconv.Itoa(giteaTestMaxItems+1))
			_, _ = w.Write([]byte(`{"sha":"` + githubTestSHA + `","statuses":[` + strings.Join(rows, ",") + `]}`))
		case path == renamed+"/commits/"+githubTestSHA+"/status":
			_, _ = w.Write([]byte(giteaZeroStatus))
		case path == renamed+"/pulls":
			w.Header().Set("X-Total-Count", "1")
			_, _ = w.Write([]byte(`[` + pull + `]`))
		case path == renamed:
			_, _ = w.Write([]byte(`{"id":9,"full_name":"example/renamed","owner":{"id":7,"login":"example"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	checks, err := h.client.CommitStatus(t.Context(), giteaTestRef(), "feature/x")
	if err != nil || checks.Passing != giteaTestMaxItems || checks.Partial != nil || checks.Moved == nil {
		t.Errorf("CommitStatus on a moved repository whose second page is the zero answer = (%+v, %v), want the first page's %d passing checks and the move", checks, err, giteaTestMaxItems)
	}
	page, err := h.client.ListPRs(t.Context(), giteaTestRef(), WithReviews(false), WithMergeState(false))
	if err != nil || len(page.Items) != 1 || page.Items[0].Action.Checks != CheckUnknown || page.Items[0].Partial != nil || page.Moved == nil {
		t.Errorf("ListPRs on a moved repository whose head has no status = (%+v, %v), want its one row with no check and the move", page, err)
	}
}

// A move met after the pull request's own read is reported with the 200
// that named it, whatever the target branch's read at the new home then
// answered: refused, throttled, or held before it was sent. Each leaves the
// block unknown, so the call reaches the stale check.
func TestGiteaReadPRReportsAMoveMetMidCallWithTheAnswerThatNamedIt(t *testing.T) {
	const (
		old     = "/api/v1/repos/example/example"
		renamed = "/api/v1/repos/example/renamed"
	)
	for name, branch := range map[string]struct {
		status int
		hold   bool
		asked  bool
	}{
		"a_refused_branch_read":   {status: http.StatusNotFound, asked: true},
		"a_throttled_branch_read": {status: http.StatusTooManyRequests, asked: true},
		"a_held_branch_read":      {status: http.StatusNotFound, hold: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, nil)
			var paths giteaPaths
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch path := r.URL.EscapedPath(); path {
				case old + "/pulls/4":
					_, _ = w.Write([]byte(strings.Replace(giteaPullRow(4, 9, false), `"state":"closed"`, `"state":"open"`, 1)))
				case old + "/commits/" + githubTestSHA + "/status":
					http.Redirect(w, r, renamed+"/commits/"+githubTestSHA+"/status?"+r.URL.RawQuery, http.StatusMovedPermanently)
				case renamed + "/commits/" + githubTestSHA + "/status":
					if branch.hold {
						w.Header().Set("Ratelimit", "r=0;t=60")
					}
					_, _ = w.Write([]byte(giteaZeroStatus))
				default:
					paths.add(path)
					w.WriteHeader(branch.status)
					_, _ = w.Write([]byte(`{"message":"refused"}`))
				}
			})
			_, err := h.client.ReadPR(t.Context(), giteaTestRef(), PRRef{Number: 4}, WithReviews(false))
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRepoRefStale || fe.Status != http.StatusOK || fe.Retryable {
				t.Errorf("ReadPR whose status read met a move = %v, want %s reported with the 200 that named the move, not retryable", err, CodeRepoRefStale)
			}
			want := []string{renamed + "/branches/main"}
			if !branch.asked {
				want = nil
			}
			if got := paths.all(); !slices.Equal(got, want) {
				t.Errorf("ReadPR whose status read met a move asked %q besides its reads, want %q", got, want)
			}
			if held, want := h.spy.times("Deferred"), map[bool]int{true: 1}[branch.hold]; held != want {
				t.Errorf("ReadPR whose status read met a move held %d reads, want %d", held, want)
			}
		})
	}
}

// A combined status naming no commit that [giteaNoStatus] does not read as
// the zero answer is no release's answer (routers/api/v1/repo/status.go at
// Forgejo v17.0.1 and Gitea v1.24.0, v1.25.0 and v1.27.3), whether or not it
// says more follow, and the read stops there.
func TestGiteaCommitStatusRefusesAFirstPageThatNamesNoCommit(t *testing.T) {
	for name, page := range map[string]struct {
		header     http.Header
		rows       int
		totalCount string
	}{
		"more_follow":         {header: http.Header{"X-Total-Count": {strconv.Itoa(giteaTestMaxItems + 1)}}, rows: giteaTestMaxItems},
		"the_last":            {header: http.Header{"X-Total-Count": {strconv.Itoa(giteaTestMaxItems + 1)}}, rows: 1},
		"rows_and_no_count":   {header: http.Header{}, rows: 1},
		"a_count_of_none":     {header: http.Header{"X-Total-Count": {"0"}}},
		"a_count_of_some":     {header: http.Header{"X-Total-Count": {"3"}}},
		"a_blank_count":       {header: http.Header{"X-Total-Count": {""}}},
		"a_next_link":         {header: http.Header{"Link": {`<https://forge.example/api/v1/repos/example/example/commits/feature%2Fx/status?page=2>; rel="next"`}}},
		"a_last_link":         {header: http.Header{"Link": {`<https://forge.example/api/v1/repos/example/example/commits/feature%2Fx/status?page=1>; rel="last"`}}},
		"a_total_in_the_body": {header: http.Header{}, totalCount: "3"},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, nil)
			var paths giteaPaths
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths.add(r.URL.EscapedPath())
				served := make([]string, page.rows)
				for i := range served {
					served[i] = `{"context":"c` + strconv.Itoa(i) + `","status":"success"}`
				}
				maps.Copy(w.Header(), page.header)
				w.Header().Set("Content-Type", "application/json")
				total := page.totalCount
				if total == "" {
					total = "0"
				}
				_, _ = w.Write([]byte(`{"sha":"","total_count":` + total + `,"statuses":[` + strings.Join(served, ",") + `]}`))
			})
			_, err := h.client.CommitStatus(t.Context(), giteaTestRef(), "feature/x")
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch || len(paths.all()) != 1 {
				t.Errorf("CommitStatus whose first page names no commit = %v after %d request(s), want answer_mismatch after one", err, len(paths.all()))
			}
		})
	}
}

// A pull request's checks are read at its head, a full commit id, so a
// first page naming another commit is refused before its statuses fold.
func TestGiteaCommitStatusRefusesAFirstPageNamingAnotherCommitThanAsked(t *testing.T) {
	const other = "9d3c5e7a1f2b4068ce91d0a7b3f5e2c4a6b8d0f1"
	for name, served := range map[string]string{"the_one_asked": githubTestSHA, "another": other, "none": ""} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, nil)
			var paths giteaPaths
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths.add(r.URL.EscapedPath())
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Total-Count", "1")
				_, _ = w.Write([]byte(`{"sha":"` + served + `","statuses":[{"context":"c","status":"success"}]}`))
			})
			got, err := h.client.CommitStatus(t.Context(), giteaTestRef(), githubTestSHA)
			var fe *Error
			if refused := errors.As(err, &fe) && fe.Code == CodeAnswerMismatch; refused != (served != githubTestSHA) || len(paths.all()) != 1 || !refused && (err != nil || got.State != CheckPassing) {
				t.Errorf("CommitStatus at %s answered %q = (%v, %v) after %d request(s), want answer_mismatch %t", githubTestSHA, served, got.State, err, len(paths.all()), served != githubTestSHA)
			}
		})
	}
}

func TestSetCommitStatusSendsEachForgesStateOrRefusesIt(t *testing.T) {
	takes := map[string]map[StatusState]string{
		"github": {StatusError: "error", StatusFailure: "failure", StatusPending: "pending", StatusSuccess: "success"},
		"gitlab": {StatusPending: "pending", StatusRunning: "running", StatusSuccess: "success", StatusFailure: "failed", StatusCanceled: "canceled", StatusSkipped: "skipped"},
		"gitea":  {StatusPending: "pending", StatusSuccess: "success", StatusError: "error", StatusFailure: "failure", StatusWarning: "warning", StatusSkipped: "skipped"},
	}
	const (
		githubRoute = "POST /api/v3/repos/example/example/statuses/" + githubTestSHA
		gitlabRoute = "POST /api/v4/projects/" + gitlabTestEncoded + "/statuses/" + githubTestSHA
		giteaRoute  = "POST /api/v1/repos/example/example/statuses/" + githubTestSHA
	)
	for forge, states := range takes {
		for s := StatusUnknown; s <= StatusSkipped; s++ {
			t.Run(forge+"_"+s.String(), func(t *testing.T) {
				req := NewCommitStatus{Context: "ci/build", State: s}
				var sent func() (string, int)
				var err error
				switch forge {
				case "github":
					h := githubNewHarness(t, map[string]string{githubRoute: `{"state":"success","context":"ci/build"}`, githubVersionsRoute: githubServedVersions})
					_, err = h.client.SetCommitStatus(t.Context(), githubTestRef(), githubTestSHA, req)
					sent = func() (string, int) { return h.instance.bodies[githubRoute], h.instance.count() }
				case "gitlab":
					h := gitlabNewHarness(t, map[string]string{gitlabRoute: `{"status":"success","name":"ci/build"}`})
					_, err = h.client.SetCommitStatus(t.Context(), gitlabRepoRef(gitlabTestSelector), githubTestSHA, req)
					sent = func() (string, int) { return h.instance.bodies[gitlabRoute], h.instance.count() }
				default:
					h := giteaNewHarness(t, map[string]string{giteaRoute: `{"status":"success","context":"ci/build"}`})
					_, err = h.client.SetCommitStatus(t.Context(), giteaTestRef(), githubTestSHA, req)
					sent = func() (string, int) { return h.instance.bodies[giteaRoute], len(h.instance.arrived()) }
				}
				body, requests := sent()
				want, ok := states[s]
				var fe *Error
				switch {
				case !ok && (!githubAsError(err, &fe) || fe.Code != CodeRequestInvalid || requests != 0):
					t.Errorf("SetCommitStatus(%v) = %v after %d request(s), want refused %s with nothing sent", s, err, requests, CodeRequestInvalid)
				case ok && err != nil:
					t.Errorf("SetCommitStatus(%v) = %v, want the status set", s, err)
				case ok:
					got := sentJSON(t, body)
					if got["state"] != want || (got["context"] != "ci/build" && got["name"] != "ci/build") {
						t.Errorf("SetCommitStatus(%v) sent %v, want state %q and the context", s, got, want)
					}
				}
			})
		}
	}
}

// A commit id a status read states must be a full one: the rollup document's
// oid on GitHub and the combined status's sha on Gitea and Forgejo.
func TestCommitStatusRefusesAStatedCommitIDThatIsNoFullID(t *testing.T) {
	mismatch := func(t *testing.T, err error) {
		t.Helper()
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
			t.Errorf("CommitStatus = %v, want answer_mismatch, KindUpstream", err)
		}
	}
	for _, oid := range []string{"bc57e29", ""} {
		t.Run("github oid "+oid, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":{"__typename":"Commit","oid":"` + oid + `","statusCheckRollup":null}}}}`})
			_, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main")
			mismatch(t, err)
		})
	}
	t.Run("gitea", func(t *testing.T) {
		const route = "GET /api/v1/repos/example/example/commits/main/status"
		h := giteaNewHarness(t, map[string]string{route: `{"sha":"` + strings.ToUpper(githubTestSHA) + `","statuses":[]}`})
		h.instance.answerHeader("X-Total-Count", "0")
		_, err := h.client.CommitStatus(t.Context(), giteaTestRef(), "main")
		mismatch(t, err)
	})
}

// giteaPaths records the paths a test server's handler was asked, read
// under the lock the handler appends under.
type giteaPaths struct {
	mu   sync.Mutex
	seen []string
}

func (p *giteaPaths) add(path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, path)
	return len(p.seen)
}

func (p *giteaPaths) all() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen)
}
