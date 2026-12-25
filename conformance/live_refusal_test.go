package conformance

import (
	"errors"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// refusedAtVersion reports err as the capability refusal e states for the
// instance it was sent to: e, held at that instance's version by atVersion,
// departs at its error with the verb absent, and err refuses e's capability
// with no status. A refusal on an instance the bound excludes is no such
// answer, so it stays the case's failure.
func refusedAtVersion(e spec.Entry, err error) bool {
	if e.Needs == "" {
		return false
	}
	absent := bareField(verbAbsentBefore17)
	if !slices.ContainsFunc(e.Departures, func(d spec.Departure) bool { return d.Field == absent && d.Kind == spec.CannotSupply }) {
		return false
	}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Code == forgeapi.CodeCapabilityUnsupported && fe.Capability == forgeapi.ConnectionCap(e.Needs) && fe.Status == 0
}

func TestALiveRefusalPassesOnlyWhereTheTableBoundsItToTheVersion(t *testing.T) {
	entry := func(method string) spec.Entry {
		for _, e := range spec.Table {
			if e.Method == method && e.Product == spec.Forgejo {
				return e
			}
		}
		t.Fatalf("Setup: no Forgejo entry for %s", method)
		return spec.Entry{}
	}
	rerun, closing := entry("Client.RerunFailedRun"), entry("Client.CloseIssue")
	refusal := func(c forgeapi.ConnectionCap, status int) error {
		return &forgeapi.Error{Code: forgeapi.CodeCapabilityUnsupported, Capability: c, Status: status}
	}
	for _, c := range []struct {
		err   error
		name  string
		e     spec.Entry
		major int
		want  bool
	}{
		{name: "forgejo_16_refusing_the_rerun", e: rerun, major: 16, err: refusal(forgeapi.CapRerunChecks, 0), want: true},
		{name: "forgejo_17_refusing_the_rerun", e: rerun, major: 17, err: refusal(forgeapi.CapRerunChecks, 0)},
		{name: "another_capability", e: rerun, major: 16, err: refusal(forgeapi.CapPacing, 0)},
		{name: "a_status", e: rerun, major: 16, err: refusal(forgeapi.CapRerunChecks, 404)},
		{name: "another_code", e: rerun, major: 16, err: &forgeapi.Error{Code: forgeapi.CodeRepoRefInvalid, Capability: forgeapi.CapRerunChecks}},
		{name: "an_entry_with_no_capability", e: closing, major: 16, err: refusal(forgeapi.CapRerunChecks, 0)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := refusedAtVersion(atVersion(c.e, c.major), c.err); got != c.want {
				t.Errorf("refusedAtVersion(%s at %d, %v) = %t, want %t", c.e.Method, c.major, c.err, got, c.want)
			}
		})
	}
}
