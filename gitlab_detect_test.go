package forgeapi

import (
	"net/http"
	"strings"
	"testing"
)

// TestGitLabTheFamilyIsEstablishedFromAMarkerRatherThanFromAVersionKey holds what detection
// has to prove before this package serves a connection at all.
//
// Every route, every enumeration table and every error mapping below detection is one
// family's, so a server identified on nothing but the presence of a version string is a
// server whose answers are then read as this family's. Any service can answer a metadata
// route with a version key, and one of the cases below is a body this product's own
// sibling family sends.
//
// What this product DOES name itself with is the header, and the name is what makes it a
// witness: it is called after the product. Measured on gitlab.com it rides every
// response including a 401, which is the case that lets a connection whose credential
// cannot read the metadata endpoint still be served.
func TestGitLabTheFamilyIsEstablishedFromAMarkerRatherThanFromAVersionKey(t *testing.T) {
	for _, test := range []struct {
		name     string
		body     string
		header   string
		status   int
		detected bool
		support  Support
		scope    RerunScope
	}{
		{
			name:     "the_header_names_the_product",
			body:     gitlabMetadataBody,
			header:   gitlabHeaderMeta,
			detected: true,
			support:  SupportYes,
			scope:    RerunScopeFailedJobs,
		},
		{
			name:     "the_header_rides_a_refusal_too_so_the_family_is_established_and_the_capability_is_not",
			body:     `{"message":"401 Unauthorized"}`,
			header:   gitlabHeaderMeta,
			status:   http.StatusUnauthorized,
			detected: true,
			support:  SupportUnknown,
		},
		{
			name:     "a_body_carrying_a_version_and_no_header_establishes_nothing",
			body:     gitlabMetadataBody,
			detected: false,
		},
		{
			// The case this assertion exists for: a body the sibling family
			// sends, whose own version key would satisfy any check that read the
			// body rather than the mark.
			name:     "a_foreign_family_s_own_version_body_is_no_witness",
			body:     `{"version":"1.27.0+dev-954-g1f3981a301"}`,
			detected: false,
		},
		{
			name:     "a_body_that_is_not_json_at_all_is_no_witness",
			body:     `<html><title>Some other service</title></html>`,
			detected: false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabMetadataRoute: test.body})
			if test.header != "" {
				h.instance.answerHeader(test.header, `{"correlation_id":"example","version":"1"}`)
			}
			if test.status != 0 {
				h.instance.status(gitlabMetadataRoute, test.status)
			}
			caps, err := detect(t.Context(), h.client)
			if !test.detected {
				var fe *Error
				if !gitlabAsError(err, &fe) {
					t.Fatalf("ConnectionCaps = %+v, %v, want a refusal: nothing here identifies the family", caps, err)
				}
				if fe.Code != CodeFamilyUndetected {
					t.Errorf("ConnectionCaps = code %q, want %q", fe.Code, CodeFamilyUndetected)
				}
				if fe.Status == 0 {
					t.Error("ConnectionCaps = status 0, want the real one: this refusal made a request and identified no family, which is what separates it from the refusals reached before anything was sent")
				}
				// A refusal that cached capability state would answer the second
				// caller as if the family had been established.
				if _, again := detect(t.Context(), h.client); again == nil {
					t.Error("a second ConnectionCaps = nil, want the same refusal: nothing is cached for a family that was never established")
				}
				return
			}
			if err != nil {
				t.Fatalf("ConnectionCaps = %v, want the capabilities: this instance carries this product's own mark", err)
			}
			if got := verdictOf(caps.Support(CapRerunChecks)); got != test.support {
				t.Errorf("ConnectionCaps = re-run %v, want %v", got, test.support)
			}
			if evidenceOf(caps.Support(CapRerunChecks)).Source != EvidenceMetadata {
				t.Errorf("ConnectionCaps = evidence source %q, want %q: an unknown renders a disabled control with its REASON, so the source is what a consumer shows",
					evidenceOf(caps.Support(CapRerunChecks)).Source, EvidenceMetadata)
			}
			if evidenceOf(caps.Support(CapRerunChecks)).Detail == "" {
				t.Error("ConnectionCaps = empty evidence detail, want the version or the status: an unknown with no cause is an unexplained disabled control")
			}
			// The re-run is refused unless its verdict is yes, so only a yes carries
			// the pipeline retry's scope.
			if verdictOf(caps.RerunScope()) != test.scope {
				t.Errorf("ConnectionCaps = re-run scope %s, want %s", verdictOf(caps.RerunScope()), test.scope)
			}
			if evidenceOf(caps.RerunScope()).Source != EvidenceMetadata || evidenceOf(caps.RerunScope()).Detail == "" {
				t.Errorf("ConnectionCaps = re-run scope evidence %+v, want the metadata endpoint's with its detail", evidenceOf(caps.RerunScope()))
			}
			if scopeDetail := evidenceOf(caps.RerunScope()).Detail; test.scope == RerunScopeFailedJobs && !strings.Contains(scopeDetail, "failed and canceled jobs") {
				t.Errorf("ConnectionCaps = re-run scope detail %q, want the scope's own evidence naming what a retry re-runs", scopeDetail)
			}
		})
	}
}

// TestGitLabTheGovernorPublishesTheSignalThisProductSends holds what the budget accessor
// answers after one ordinary read, which is what makes the figure cost-free: it rides
// the response the operation already received.
func TestGitLabTheGovernorPublishesTheSignalThisProductSends(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabProjectsListRoute: "[" + gitlabProjectBody + "]"})
	h.instance.answerHeader("RateLimit-Remaining", "4990")
	h.instance.answerHeader("RateLimit-Reset", "1790000000")
	before := h.client.BudgetState()
	if before.Remaining != BudgetRemainingUnknown {
		t.Errorf("BudgetState before any call = remaining %d, want %d: a connection that has sent nothing has no figure",
			before.Remaining, BudgetRemainingUnknown)
	}
	if _, err := h.client.ListRepos(t.Context()); err != nil {
		t.Fatalf("ListRepos = %v", err)
	}
	got := h.client.BudgetState()
	if got.Remaining != 4990 {
		t.Errorf("BudgetState = remaining %d, want 4990 from the header the response carried", got.Remaining)
	}
	if got.Reset.IsZero() {
		t.Error("BudgetState = a zero reset, want the instant the window renews")
	}
	if got.LastCost != 1 {
		t.Errorf("BudgetState = last cost %d, want 1: a REST request costs one on this product, where a document costs its complexity", got.LastCost)
	}
	if got.RotationCursor != "" {
		t.Errorf("BudgetState = rotation cursor %q, want empty: nothing rotates on this family, because the folded verdict is a scalar the list document already selected",
			got.RotationCursor)
	}
}

// TestGitLabTheCapabilityEvidenceCarriesNoPartOfTheCredential holds the re-run evidence,
// which spells the version the metadata endpoint answered, free of the token the
// read carried while it keeps the version's other words.
func TestGitLabTheCapabilityEvidenceCarriesNoPartOfTheCredential(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabMetadataRoute: `{"version":"18.4.0 ` + gitlabTestToken + `"}`})
	h.instance.answerHeader(gitlabHeaderMeta, `{"correlation_id":"example","version":"1"}`)
	caps, err := detect(t.Context(), h.client)
	if err != nil {
		t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
	}
	for name, detail := range map[string]string{
		"re-run":       evidenceOf(caps.Support(CapRerunChecks)).Detail,
		"re-run scope": evidenceOf(caps.RerunScope()).Detail,
	} {
		if strings.Contains(detail, gitlabTestToken) {
			t.Errorf("ConnectionCaps = %s evidence %q, want no %q: the version is the instance's text", name, detail, gitlabTestToken)
		}
		if !strings.Contains(detail, "gitlab 18.4.0 ") {
			t.Errorf("ConnectionCaps = %s evidence %q, want the version the instance answered", name, detail)
		}
	}
}
