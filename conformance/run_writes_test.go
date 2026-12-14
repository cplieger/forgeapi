package conformance

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The table's fields for what a re-run starts again beyond its answer and
// what a verb Forgejo serves from 17 answers on an earlier Forgejo.
const (
	rerunJobs          = "jobs re-run"
	verbAbsentBefore17 = "error, verb absent, before 17"
)

// rerunSuffix is the last segment of the route each product's re-run posts
// to, which is what decides the jobs it starts again: the failed jobs and
// their dependents on GitHub, the failed and canceled jobs on GitLab, the
// failed jobs on Gitea and the whole finished run on Forgejo, as each API
// description states.
var rerunSuffix = map[spec.Product]string{
	spec.GitHub:  "/rerun-failed-jobs",
	spec.GitLab:  "/retry",
	spec.Gitea:   "/rerun-failed-jobs",
	spec.Forgejo: "/rerun",
}

// fixtureClient is a mutating client on an instance serving f, with what
// that instance records.
func fixtureClient(t *testing.T, p spec.Product, f fixture) (*forgeapi.Client, *recorder) {
	t.Helper()
	srv, rec := newFixtureServer(t, p, f)
	conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(p)}
	client, err := newClient(p, conn, offlineOptions(srv)...)
	if err != nil {
		t.Fatalf("Setup: %s client: %v", p, err)
	}
	return client, rec
}

func TestEachProductReRunsTheJobsItsRouteDocuments(t *testing.T) {
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			f, err := loadFixture(p, "Client.RerunFailedRun")
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			client, rec := fixtureClient(t, p, f)
			before := rec.count()
			if err := client.RerunFailedRun(t.Context(), repoRef(p), forgeapi.RunRef{ID: runID}); err != nil {
				t.Fatalf("RerunFailedRun on %s = %v, want nil", p, err)
			}
			sent := rec.since(before)
			if len(sent) == 0 {
				t.Fatalf("RerunFailedRun on %s sent nothing, want the re-run", p)
			}
			last := sent[len(sent)-1]
			if last.method != http.MethodPost || !strings.HasSuffix(last.path, rerunSuffix[p]) {
				t.Errorf("RerunFailedRun on %s ended with %s, want a POST ending %s: %s", p, last, rerunSuffix[p], rerunJobs)
			}
		})
	}
}

// A Forgejo before 17 declares no re-run route, measured on the API
// documents of its tags v14.0.0, v15.0.0 and v16.0.5, so the re-run is
// refused on the capability once the document is read, with no request of
// its own.
func TestAForgejoBefore17RefusesTheReRunWithNoRequestOfItsOwn(t *testing.T) {
	f, err := loadFixture(spec.Forgejo, "Client.RerunFailedRun")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for i := range f.Routes {
		switch f.Routes[i].Path {
		case "/api/v1/version":
			f.Routes[i].Body = json.RawMessage(`{"version":"16.0.5+gitea-1.22.0"}`)
		case "/swagger.v1.json":
			f.Routes[i].Body = json.RawMessage(`{"swagger":"2.0","basePath":"/api/v1","info":{"title":"Forgejo API","version":"16.0.5+gitea-1.22.0"},"paths":{"/repos/{owner}/{repo}/actions/runs":{"get":{}}}}`)
		}
	}
	client, rec := fixtureClient(t, spec.Forgejo, f)
	before := rec.count()
	err = client.RerunFailedRun(t.Context(), repoRef(spec.Forgejo), forgeapi.RunRef{ID: runID})
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeCapabilityUnsupported || fe.Capability != forgeapi.CapRerunChecks || fe.Status != 0 {
		t.Errorf("RerunFailedRun on Forgejo 16 = %v, want code %s on capability %s with no status: %s",
			err, forgeapi.CodeCapabilityUnsupported, forgeapi.CapRerunChecks, verbAbsentBefore17)
	}
	for _, s := range rec.since(before) {
		if s.path != "/swagger.v1.json" {
			t.Errorf("RerunFailedRun on Forgejo 16 sent %s, want the API document read alone", s)
		}
	}
}
