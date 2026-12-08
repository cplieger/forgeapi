package owners_test

import (
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/github/githubtest"
	"github.com/cplieger/forgeapi/v4/github/owners"
)

// Expected values: FA §4.12 "The four states" (a refused version read held 10
// minutes, its Evidence naming "the version endpoint refused this credential"
// and its Needs never empty) and "The carrier".

const refusedDetail = "the version endpoint refused this credential"

// features is every Feature this package names, read through Offered until
// it answers "no feature named".
func features(c *forgeapi.Client) []owners.Feature {
	var out []owners.Feature
	for f := owners.FeatureUnknown + 1; ; f++ {
		if _, ev := owners.Offered(c, f); ev.Detail == "no feature named" {
			return out
		}
		out = append(out, f)
	}
}

// TestAVersionHeldAnswerCarriesItsState lets a refresh succeed between an
// Offered answer and a Caps read: the answer keeps naming the refusal and its
// Needs, though Caps has moved on to a read version.
func TestAVersionHeldAnswerCarriesItsState(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion("3.10.0")
	f.Owners.Add(renamed)
	f.SetMetaStatus(http.StatusUnauthorized)
	synctest.Test(t, func(t *testing.T) {
		// The fake's server runs outside the bubble; a connection kept alive
		// would park a bubble goroutine on its socket and stop the clock.
		c := f.Client(t, token, forgeapi.WithWireTransport(&http.Transport{DisableKeepAlives: true}))
		if _, err := owners.ReadByID(t.Context(), c, 42); asError(t, err).Kind != forgeapi.KindUnauthorized {
			t.Fatalf("ReadByID = %v, want the version read's refusal", err)
		}
		s, ev := owners.Offered(c, owners.FeatureByID)

		f.SetMetaStatus(http.StatusOK)
		time.Sleep(10 * time.Minute)
		if _, err := owners.ReadByID(t.Context(), c, 42); err != nil {
			t.Fatalf("ReadByID after the held window = %v, want the refreshed read to answer", err)
		}
		if caps := c.Caps(); caps.VersionState != forgeapi.VersionRead || caps.Version != "3.10.0" {
			t.Fatalf("Caps = (%v, %q), want the refresh read 3.10.0", caps.VersionState, caps.Version)
		}

		if s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata || ev.Detail != refusedDetail ||
			!slices.Equal(ev.Needs, []string{"sign-in"}) {
			t.Errorf("the first answer = (%v, %+v), want unknown from the refused read, needing a sign-in", s, ev)
		}
		if now, ev := owners.Offered(c, owners.FeatureByID); now != forgeapi.SupportYes || len(ev.Needs) != 0 {
			t.Errorf("Offered after the refresh = (%v, %+v), want yes needing nothing", now, ev)
		}
	})
}

// TestEverySupportAnswerCarriesEvidenceOnTheFake holds the carrier's per-fake
// half: every SupportUnknown a refused version read holds names what the read
// needs, a sign-in for a 401 and the row's requirement for a 403.
func TestEverySupportAnswerCarriesEvidenceOnTheFake(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			c, f := ghes(t, "3.10.0")
			f.SetMetaStatus(status)
			if _, err := owners.ReadByID(t.Context(), c, 42); err == nil {
				t.Fatal("ReadByID answered with the version read refused")
			}
			if state := c.Caps().VersionState; state != forgeapi.VersionRefused {
				t.Fatalf("VersionState = %v, want refused", state)
			}
			held := features(c)
			if len(held) == 0 {
				t.Fatal("Offered names no feature")
			}
			for _, feature := range held {
				s, ev := owners.Offered(c, feature)
				if s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata || ev.Detail != refusedDetail || len(ev.Needs) == 0 {
					t.Errorf("Offered(%d) = (%v, %+v), want unknown from the refused read with its Needs", feature, s, ev)
				}
			}
		})
	}
}
