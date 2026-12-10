package forgeapi

import (
	"sync"
	"testing"
)

// giteaUserBody is the user record these tests serve, trimmed to the fields the case reads.
const giteaUserBody = `{"id":42,"login":"example-user","full_name":"Example User"}`

// giteaRepoRow is one repository record, trimmed to what a listing case reads,
// and giteaOrgRoute and giteaOrgBody the organization read its owner's kind is
// read from on a release whose record states none.
const (
	giteaRepoRow = `{"id":3,"full_name":"example/example","name":"example","owner":{"id":7,"login":"example"},` +
		`"html_url":"https://forge.example/example/example","default_branch":"main"}`
	giteaOrgRoute = "GET /api/v1/orgs/example"
	giteaOrgBody  = `{"id":7,"name":"example"}`
)

// giteaAnonymousDoc is an API document naming no product, which is no witness at all,
// spelled here so a case can serve one.
const giteaAnonymousDoc = `{"paths":{}}`

// TestGiteaTheLastCostIsOneCallsPriceRatherThanAnAccumulation holds the figure a poller
// repeating one operation reads.
//
// A cost accumulated per operation NAME grows without bound under exactly that
// poller: the second identity read of a cycle reported two, the third three, and the
// figure a consumer renders as this call's price became a count of how long the
// process had been running.
func TestGiteaTheLastCostIsOneCallsPriceRatherThanAnAccumulation(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{"GET /api/v1/user": giteaUserBody})
	for call := 1; call <= 3; call++ {
		if _, err := h.client.Whoami(t.Context()); err != nil {
			t.Fatalf("Whoami call %d = %v, want nil", call, err)
		}
		if got := h.client.BudgetState().LastCost; got != 1 {
			t.Errorf("after Whoami call %d, BudgetState().LastCost = %d, want 1: this operation sends one request per call", call, got)
		}
	}
}

// TestGiteaTheSwaggerDocumentIsFetchedOncePerConnection holds the price of the one read
// that is legitimately large. Two concurrent FIRST callers are the case a mutex
// around the cache checks does not cover: both pass the check before either writes,
// so both fetch a near-megabyte document.
func TestGiteaTheSwaggerDocumentIsFetchedOncePerConnection(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		"GET /api/v1/version": `{"version":"1.27.0+dev"}`,
		"GET /swagger.v1.json": `{"info":{"title":"Gitea API"},` +
			`"paths":{"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs":` +
			`{"post":{"operationId":"rerun"}}}}`,
	})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := detect(t.Context(), h.client); err != nil {
				t.Errorf("ConnectionCaps = %v, want nil", err)
			}
		})
	}
	wg.Wait()
	fetched := 0
	for _, request := range h.instance.arrived() {
		if request == "GET /swagger.v1.json" {
			fetched++
		}
	}
	if fetched != 1 {
		t.Errorf("four concurrent first callers fetched the swagger document %d time(s), want 1: its published price is one fetch per connection, and race freedom alone does not enforce a price", fetched)
	}
}
