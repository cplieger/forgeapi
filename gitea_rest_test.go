package forgeapi

import (
	"testing"
)

const (
	giteaUserReposRoute = "GET /api/v1/user/repos"
	giteaPullsRoute     = "GET /api/v1/repos/example/example/pulls"
	giteaIssuesRoute    = "GET /api/v1/repos/example/example/issues"
)

func TestGiteaAListResumesFromItsOwnContinuationAtTheNextPage(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{giteaUserReposRoute: "[" + giteaRepoRow + "]", giteaOrgRoute: giteaOrgBody})
	first, err := h.client.ListRepos(t.Context(), WithPageBound(1))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRepos over a full page = Next %q, %v, want a continuation", first.Next, err)
	}
	if _, err := h.client.ListRepos(t.Context(), WithPageBound(1), WithAfter(first.Next)); err != nil {
		t.Fatalf("ListRepos(WithAfter(%q)) = %v, want the second page", first.Next, err)
	}
	if got := h.instance.query(giteaUserReposRoute, giteaKeyPage); got != "2" {
		t.Errorf("ListRepos(WithAfter(%q)) sent page=%q, want %q", first.Next, got, "2")
	}
	if got := h.instance.query(giteaUserReposRoute, giteaKeyLimit); got != "1" {
		t.Errorf("ListRepos(WithAfter(%q)) sent limit=%q, want %q: every page of a walk is sent at the limit it began at", first.Next, got, "1")
	}
	if !h.logged(" page=2 ") {
		t.Errorf("no request record names page=2, want the resumed read's: %s", h.logs)
	}
}

func TestGiteaAListAtItsPageCapMarksTheAnswerPartialAndCountsIt(t *testing.T) {
	capped := giteaNewHarness(t, map[string]string{giteaUserReposRoute: "[" + giteaRepoRow + "]", giteaOrgRoute: giteaOrgBody}, WithListPages(1))
	page, err := capped.client.ListRepos(t.Context(), WithPageBound(1))
	if err != nil {
		t.Fatalf("ListRepos at its page cap = %v, want nil", err)
	}
	want := Partial{Reason: PartialPaginationCap, Fetched: 1, OmittedAtLeast: 1}
	if page.Partial == nil || *page.Partial != want || page.Next == "" {
		t.Errorf("ListRepos at its page cap = partial %+v, Next %q, want %+v with a continuation", page.Partial, page.Next, want)
	}
	if got := capped.spy.times("PartialResult:" + PartialPaginationCap.String()); got != 1 {
		t.Errorf("the PartialResult counter fired %d time(s) for the page cap, want 1", got)
	}

	under := giteaNewHarness(t, map[string]string{giteaUserReposRoute: "[" + giteaRepoRow + "]", giteaOrgRoute: giteaOrgBody})
	page, err = under.client.ListRepos(t.Context(), WithPageBound(1))
	if err != nil {
		t.Fatalf("ListRepos under its page cap = %v, want nil", err)
	}
	if page.Partial != nil || page.Next == "" {
		t.Errorf("ListRepos under its page cap = partial %+v, Next %q, want no marker and a continuation", page.Partial, page.Next)
	}
}
