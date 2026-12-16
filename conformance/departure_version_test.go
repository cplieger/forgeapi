package conformance

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

func TestABoundedDepartureHoldsOnlyOnTheVersionsItNames(t *testing.T) {
	e := spec.Entry{Departures: []spec.Departure{
		{Field: "Kind, before 28", Kind: spec.CannotSupply},
		{Field: "RerunScope(), from 17", Kind: spec.CannotSupply},
		{Field: "error, owner unresolved", Kind: spec.CannotSupply},
		{Field: "Items[].CloneURL, under an owner scope", Kind: spec.CannotSupply},
	}}
	literal := []string{"error, owner unresolved", "Items[].CloneURL, under an owner scope"}
	for _, test := range []struct {
		name  string
		major int
		want  []string
	}{
		{name: "unknown_version_is_the_oldest", major: 0, want: append([]string{"Kind"}, literal...)},
		{name: "gitea_1", major: 1, want: append([]string{"Kind"}, literal...)},
		{name: "gitea_28", major: 28, want: append([]string{"RerunScope()"}, literal...)},
		{name: "forgejo_16", major: 16, want: append([]string{"Kind"}, literal...)},
		{name: "forgejo_17", major: 17, want: append([]string{"Kind", "RerunScope()"}, literal...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got []string
			for _, d := range atVersion(e, test.major).Departures {
				got = append(got, d.Field)
			}
			slices.Sort(got)
			slices.Sort(test.want)
			if !slices.Equal(got, test.want) {
				t.Errorf("atVersion at %d holds %q, want %q", test.major, got, test.want)
			}
		})
	}
	if len(e.Departures) != 4 || e.Departures[0].Field != "Kind, before 28" {
		t.Errorf("atVersion rewrote the entry it was handed: %v", e.Departures)
	}
}

func TestAGiteaFamilyVersionReadsAsItsMajor(t *testing.T) {
	for version, want := range map[string]int{
		"28.0.0": 28, "1.27.0": 1, "16.0.5+gitea-1.22.0": 16, "17.0.0-100-2254cb0+gitea-1.22.0": 17,
		"": 0, "dev": 0, "-1.0": 0,
	} {
		if got := versionMajor(version); got != want {
			t.Errorf("versionMajor(%q) = %d, want %d", version, got, want)
		}
	}
}

// Gitea 28's user record carries its type, so a Whoami naming the kind is
// held there and refused on a Gitea before 28, whose record carries none
// (modules/structs/user.go at v28.0.0 and v1.27.3).
func TestALiveWhoamiNamingItsKindPassesOnlyFromGitea28(t *testing.T) {
	e := requireEntry(t, spec.Gitea, "Client.Whoami")
	op, ok := operationFor(e.Method)
	if !ok {
		t.Fatalf("Setup: the contract declares no case for %s", e.Method)
	}
	f, err := loadFixture(spec.Gitea, e.Method)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	client, _ := fixtureClient(t, spec.Gitea, f)
	got, err := op.invoke(t.Context(), client, canonicalSubject(spec.Gitea))
	if err != nil {
		t.Fatalf("Setup: Whoami on the Gitea fixture: %v", err)
	}
	account := got.(forgeapi.Account)
	account.Kind = forgeapi.AccountKindUser
	for major, want := range map[int]bool{28: false, 1: true} {
		failures := liveCellFailures(atVersion(e, major), op, account, nil, nil)
		if failed := slices.ContainsFunc(failures, func(f string) bool { return strings.Contains(f, "Kind") }); failed != want {
			t.Errorf("liveCellFailures at Gitea %d over a Whoami of kind user = %q, want a Kind failure %t", major, failures, want)
		}
	}
}

// Forgejo's API document declares the whole-run re-run from 17 only, read on
// its v15.0, v16.0 and v17.0 branches, so a Forgejo 16 connection answers the
// re-run unsupported with its scope unknown, which the table holds at 16 and
// refuses at 17.
func TestALiveForgejo16OpenAnswersTheReRunUnsupported(t *testing.T) {
	e := requireEntry(t, spec.Forgejo, "Open")
	op, ok := operationFor(e.Method)
	if !ok {
		t.Fatalf("Setup: the contract declares no case for %s", e.Method)
	}
	f, err := loadFixture(spec.Forgejo, e.Method)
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
	srv, _ := newFixtureServer(t, spec.Forgejo, f)
	conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(spec.Forgejo)}
	opts := offlineOptions(srv)
	if conn, err = static(conn, placeholderToken, opts...); err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	got, err := op.open(t.Context(), conn, opts)
	if err != nil {
		t.Fatalf("Setup: Open on the Forgejo 16 fixture: %v", err)
	}
	if failures := liveCellFailures(atVersion(e, 16), op, got, nil, nil); len(failures) > 0 {
		t.Errorf("liveCellFailures at Forgejo 16 = %q, want none", failures)
	}
	failures := liveCellFailures(atVersion(e, 17), op, got, nil, nil)
	if !slices.ContainsFunc(failures, func(f string) bool { return strings.Contains(f, "RerunScope()") }) {
		t.Errorf("liveCellFailures at Forgejo 17 over a connection answering no re-run = %q, want a RerunScope() failure", failures)
	}
}
