package forgeapi

import (
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
)

// Unicode case folding reads U+0130 as "i" (strings.ToLower), and U+212A as
// "k" and U+017F as "s" (strings.EqualFold); every value below equals an
// ASCII member, name or host only under that folding.

func TestGitLabAPipelineStatusOrSourceOutsideASCIIIsUnmapped(t *testing.T) {
	h := gitlabNewHarness(t, nil)
	for _, status := range []string{"fa\u0130led", "runn\u0130ng"} {
		if run := h.driver.normalizeRun(&gitlabwire.RestPipeline{ID: 1, Status: status}, gitlabTestRepo()); run.State != RunUnknown {
			t.Errorf("pipeline status %q = %v, want unknown", status, run.State)
		}
	}
	if run := h.driver.normalizeRun(&gitlabwire.RestPipeline{ID: 1, Status: "success", Source: "p\u0130peline"}, gitlabTestRepo()); run.Trigger != TriggerUnknown {
		t.Errorf("pipeline source %q = %v, want unknown", "p\u0130peline", run.Trigger)
	}
}

func TestGiteaARunStatusConclusionOrEventOutsideASCIIIsUnmapped(t *testing.T) {
	for _, test := range []struct {
		body   string
		state  RunState
		result CheckState
		event  RunTrigger
	}{
		{body: `"status":"runn\u0130ng"`, state: RunUnknown},
		{body: `"status":"completed","conclusion":"fa\u0130lure"`, state: RunCompleted, result: CheckUnknown},
		{body: `"status":"success","event":"workflow_d\u0130spatch"`, state: RunCompleted, result: CheckPassing, event: TriggerUnknown},
	} {
		t.Run(test.body, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/actions/runs/1": `{"id":1,` + test.body + `}`})
			run, err := h.client.ReadRun(t.Context(), giteaTestRef(), RunRef{ID: 1})
			if err != nil || run.State != test.state || run.Conclusion != test.result || run.Trigger != test.event {
				t.Errorf("ReadRun = %v, %v, %v, %v, want %v, %v, %v", run.State, run.Conclusion, run.Trigger, err, test.state, test.result, test.event)
			}
		})
	}
}

// A GitHub owner and repository name are ASCII, so an answer naming the
// asked repository only under Unicode folding answers from another home.
func TestGitHubAnAnswerNamingTheRepositoryOutsideASCIIIsAMove(t *testing.T) {
	ref := githubRepoRef("kiro/tools")
	const renamed = `{"id":7,"full_name":"kiro/tools-renamed","owner":{"login":"kiro","id":1,"type":"User"},"visibility":"public"}`
	t.Run("labels", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{
			githubGraphQLRoute: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"\u212Airo/tool\u017F","labels":{"totalCount":0,` +
				`"pageInfo":{"hasNextPage":false},"nodes":[]}}}}`,
			"GET /api/v3/repositories/7": renamed,
		})
		if page, err := h.client.ListLabels(t.Context(), ref); err != nil || page.Moved == nil {
			t.Errorf("ListLabels = (%+v, %v), want a move", page, err)
		}
	})
	t.Run("checks", func(t *testing.T) {
		answer := strings.Replace(githubRollupAnswer(`"checkRunCountsByState":[],"statusContextCountsByState":[]`, ""),
			`"nameWithOwner":"example/example"`, `"nameWithOwner":"\u212Airo/tool\u017F"`, 1)
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer, "GET /api/v3/repositories/7": renamed})
		if got, err := h.client.CommitStatus(t.Context(), ref, "main"); err != nil || got.Moved == nil {
			t.Errorf("CommitStatus = (%+v, %v), want a move", got, err)
		}
	})
}

func TestAnUploadAddressOnANonASCIIHostIsAnotherOrigin(t *testing.T) {
	for _, pair := range [][2]string{
		{"https://uploads.g\u0130thub.com/repos/o/r/releases/1/assets", "https://uploads.github.com"},
		{"https://uploads.bitbuc\u212Aet.org/x", "https://uploads.bitbucket.org"},
		{"https://uploads.github.com/x", "https://uploads.g\u0130thub.com"},
	} {
		a, errA := url.Parse(pair[0])
		b, errB := url.Parse(pair[1])
		if errA != nil || errB != nil {
			t.Fatalf("Setup: parsing %q and %q: %v, %v", pair[0], pair[1], errA, errB)
		}
		if sameOrigin(a, b) {
			t.Errorf("sameOrigin(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}

func TestALabelEqualOnlyUnderUnicodeFoldingWasNotApplied(t *testing.T) {
	got := []Label{{Name: "\u212Aind/bug"}, {Name: "\u017Fecurity"}}
	if p := labelsNotApplied([]string{"kind/bug", "security"}, got); p == nil || p.OmittedAtLeast != 2 {
		t.Errorf("labelsNotApplied = %+v, want both names missing", p)
	}
}
