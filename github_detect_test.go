package forgeapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/githubwire"
)

// The routes connection setup and the grant read reach, which are the only requests
// the three capability accessors can make.
const (
	githubMetaRoute     = "GET /api/v3/meta"
	githubUserRoute     = "GET /api/v3/user"
	githubVersionsRoute = "GET /api/v3" + githubVersionsPath
)

// servedVersions and unservedVersions are the two answers the version set can give a
// connection: an instance serving the version this family pins, which is what the
// hosted product answers, and one serving only the older version it supersedes, which
// is the appliance case the omit arm exists for.
const (
	githubServedVersions   = `["` + githubwire.APIVersion + `","2022-11-28"]`
	githubUnservedVersions = `["2022-11-28"]`
)

// githubWithWitness is the header this product names itself with, which is the family
// evidence and rides every response including a refusal.
func githubWithWitness(in *githubInstance) {
	in.answerHeader(githubHeaderRequestID, "EXAMPLE:REQUEST:ID")
}

// TestGitHubTheConnectionReadEstablishesTheFamilyFromTheHeader holds connection setup's own
// price and its evidence: TWO requests on a connection that has sent nothing, the
// metadata read that carries the header and the version set the pin turns on, the
// family taken from the header rather than from the body, and the capability answered
// unknown with its reason, because the runner this product gates the re-run on is
// enabled per REPOSITORY and no connection-scope read names it.
func TestGitHubTheConnectionReadEstablishesTheFamilyFromTheHeader(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		githubMetaRoute:     `{"installed_version":"3.20.0"}`,
		githubVersionsRoute: githubServedVersions,
	})
	githubWithWitness(h.instance)

	caps, err := h.client.ConnectionCaps(t.Context())
	if err != nil {
		t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
	}
	if got := h.instance.count(); got != 2 {
		t.Errorf("ConnectionCaps sent %d request(s), want 2: the metadata read carries the header on a connection that has sent nothing and the version set is what the pin turns on: %v",
			got, h.instance.arrived())
	}
	if got := caps.Caps[CapRerunChecks]; got != SupportUnknown {
		t.Errorf("ConnectionCaps = re-run %v, want %v: this product enables the runner per repository and the read that answers it for one needs admin",
			got, SupportUnknown)
	}
	ev := caps.Ev[CapRerunChecks]
	if ev.Source != EvidenceMetadata {
		t.Errorf("ConnectionCaps = evidence source %q, want %q: the metadata endpoint is what answered", ev.Source, EvidenceMetadata)
	}
	if !strings.Contains(ev.Detail, "3.20.0") {
		t.Errorf("ConnectionCaps = evidence %q, want the appliance version it read named", ev.Detail)
	}
	if !strings.Contains(ev.Detail, "per repository") {
		t.Errorf("ConnectionCaps = evidence %q, want the reason the verdict is unknown: an unknown with no cause is what a consumer cannot render", ev.Detail)
	}
}

// TestGitHubTheConnectionReadCostsNothingTwice holds the cached arm of the price: the answer
// is held with the client, so every later call spends nothing whatever it is asked.
func TestGitHubTheConnectionReadCostsNothingTwice(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		githubMetaRoute:     `{"installed_version":"3.20.0"}`,
		githubVersionsRoute: githubServedVersions,
	})
	githubWithWitness(h.instance)
	if _, err := h.client.ConnectionCaps(t.Context()); err != nil {
		t.Fatalf("Setup: ConnectionCaps = %v", err)
	}
	before := h.instance.count()
	if _, err := h.client.ConnectionCaps(t.Context()); err != nil {
		t.Fatalf("ConnectionCaps on a warm connection = %v, want the held answer", err)
	}
	if got := h.instance.count() - before; got != 0 {
		t.Errorf("ConnectionCaps on a warm connection sent %d request(s), want 0", got)
	}
}

// TestGitHubTheConnectionReadCostsNothingAfterOtherTraffic holds the lower arm of the
// published range, which is what makes it a range at all: the family witness rides
// every response, so a connection that has already read anything spends nothing on that
// half and the one request left is the version set, which no response carries.
func TestGitHubTheConnectionReadCostsNothingAfterOtherTraffic(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{
		githubUserRoute:     recorded.raw(t, "rest_user"),
		githubVersionsRoute: githubServedVersions,
	})
	githubWithWitness(h.instance)
	if _, err := h.client.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: Whoami = %v", err)
	}
	before := h.instance.count()
	caps, err := h.client.ConnectionCaps(t.Context())
	if err != nil {
		t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
	}
	if got := h.instance.count() - before; got != 1 {
		t.Errorf("ConnectionCaps after other traffic sent %d request(s), want 1: the witness already arrived and the version set is the half no response carries: %v",
			got, h.instance.arrived())
	}
	if arrived := h.instance.arrived(); arrived[len(arrived)-1] != githubVersionsRoute {
		t.Errorf("ConnectionCaps after other traffic reached %q, want %q: the metadata read is what the witness makes unnecessary", arrived[len(arrived)-1], githubVersionsRoute)
	}
	if got := caps.Ev[CapRerunChecks].Source; got != EvidenceResponseHeader {
		t.Errorf("ConnectionCaps = evidence source %q, want %q: what established the family was a header on traffic already sent", got, EvidenceResponseHeader)
	}
}

// TestGitHubAnInstanceWithNoWitnessIsRefused holds the refusal every route below detection
// depends on: a response carrying no header of this product's own and no prior witness
// cannot establish a family, and every route, enumeration table and error mapping under
// this point is one family's.
func TestGitHubAnInstanceWithNoWitnessIsRefused(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubMetaRoute: `{"installed_version":"3.20.0"}`})
	_, err := h.client.ConnectionCaps(t.Context())
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeFamilyUndetected {
		t.Fatalf("ConnectionCaps against an instance with no witness = %v, want code %q", err, CodeFamilyUndetected)
	}
	if fe.DiagID == "" {
		t.Error("the refusal carries no diagnostic id, want one: a request was made and identified no family")
	}
}

// TestGitHubAMetadataReadTheCredentialCannotMakeStillEstablishesTheFamily holds the decision
// rather than the swallow: the header names the product on a refusal too, so the family
// IS established and what could not be read was a version this scope's verdict does not
// turn on. An error here would make every other operation unreachable on a connection
// whose public reads work.
func TestGitHubAMetadataReadTheCredentialCannotMakeStillEstablishesTheFamily(t *testing.T) {
	header := http.Header{}
	header.Set(githubHeaderRequestID, "EXAMPLE:REQUEST:ID")
	h := githubNewRefusingHarness(t, http.StatusUnauthorized, header)
	caps, err := h.client.ConnectionCaps(t.Context())
	if err != nil {
		t.Fatalf("ConnectionCaps against a refused metadata read = %v, want the capabilities", err)
	}
	ev := caps.Ev[CapRerunChecks]
	if ev.Source != EvidenceResponseHeader {
		t.Errorf("ConnectionCaps = evidence source %q, want %q", ev.Source, EvidenceResponseHeader)
	}
	if !strings.Contains(ev.Detail, http.StatusText(http.StatusUnauthorized)) {
		t.Errorf("ConnectionCaps = evidence %q, want the status the metadata endpoint answered", ev.Detail)
	}
}

// This product's re-run is sent whatever the per-repository runner state, and its
// route re-runs a run's failed jobs, so the scope is failed jobs on every connection
// while the re-run verdict itself stays unknown.
func TestGitHubTheRerunScopeIsTheFailedJobsRouteOnEveryConnection(t *testing.T) {
	for _, test := range []struct {
		name    string
		harness func(t *testing.T) *githubHarness
		source  EvidenceSource
	}{
		{"metadata_read", func(t *testing.T) *githubHarness {
			h := githubNewHarness(t, map[string]string{githubMetaRoute: `{"installed_version":"3.20.0"}`, githubVersionsRoute: githubServedVersions})
			githubWithWitness(h.instance)
			return h
		}, EvidenceMetadata},
		{"metadata_refused", func(t *testing.T) *githubHarness {
			header := http.Header{}
			header.Set(githubHeaderRequestID, "EXAMPLE:REQUEST:ID")
			return githubNewRefusingHarness(t, http.StatusUnauthorized, header)
		}, EvidenceResponseHeader},
	} {
		t.Run(test.name, func(t *testing.T) {
			caps, err := test.harness(t).client.ConnectionCaps(t.Context())
			if err != nil {
				t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
			}
			if caps.RerunScope != RerunScopeFailedJobs {
				t.Errorf("RerunScope = %s, want %s: the re-run posts to rerun-failed-jobs", caps.RerunScope, RerunScopeFailedJobs)
			}
			if caps.RerunScopeEv.Source != test.source {
				t.Errorf("RerunScopeEv.Source = %q, want %q: what established the family", caps.RerunScopeEv.Source, test.source)
			}
			if !strings.Contains(caps.RerunScopeEv.Detail, "rerun-failed-jobs") {
				t.Errorf("RerunScopeEv.Detail = %q, want the route that decides the scope named", caps.RerunScopeEv.Detail)
			}
		})
	}
}

// TestGitHubTheGrantReadAnswersFromTheScopeHeader holds the grant accessor's price and its
// evidence. The verdict is yes whatever the grant, measured: one document answered the
// merge state beside a viewer permission of READ, so routing it through an unknown
// would render a disabled control with a reason that is not true. What the header adds
// is what the credential actually holds.
func TestGitHubTheGrantReadAnswersFromTheScopeHeader(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{githubUserRoute: recorded.raw(t, "rest_user")})
	h.instance.answerHeaders(githubUserRoute, http.Header{"X-Oauth-Scopes": []string{"repo, workflow"}})

	grant, err := h.client.GrantCaps(t.Context())
	if err != nil {
		t.Fatalf("GrantCaps = %v, want the capabilities", err)
	}
	if got := h.instance.count(); got != 1 {
		t.Errorf("GrantCaps sent %d request(s), want 1", got)
	}
	if got := grant.Caps[CapReadMergeState]; got != SupportYes {
		t.Errorf("GrantCaps = read-merge-state %v, want %v", got, SupportYes)
	}
	ev := grant.Ev[CapReadMergeState]
	if ev.Source != EvidenceResponseHeader || !strings.Contains(ev.Detail, "repo, workflow") {
		t.Errorf("GrantCaps = evidence %q from %q, want the scope pair the header carried", ev.Detail, ev.Source)
	}
	before := h.instance.count()
	if _, err := h.client.GrantCaps(t.Context()); err != nil {
		t.Fatalf("GrantCaps on a warm connection = %v", err)
	}
	if got := h.instance.count() - before; got != 0 {
		t.Errorf("GrantCaps on a warm connection sent %d request(s), want 0", got)
	}
}

// TestGitHubACredentialReportingNoScopesIsNamedRatherThanInferredFrom holds the evidence on
// the credential kind this product reports an EMPTY scope set for: a fine-grained token
// is documented to do so, so the detail says what was read rather than treating the
// absence as a grant fact.
func TestGitHubACredentialReportingNoScopesIsNamedRatherThanInferredFrom(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{githubUserRoute: recorded.raw(t, "rest_user")})
	grant, err := h.client.GrantCaps(t.Context())
	if err != nil {
		t.Fatalf("GrantCaps = %v, want the capabilities", err)
	}
	if got := grant.Caps[CapReadMergeState]; got != SupportYes {
		t.Errorf("GrantCaps = read-merge-state %v, want %v: the scope set says nothing about a field readable by any credential", got, SupportYes)
	}
	if detail := grant.Ev[CapReadMergeState].Detail; !strings.Contains(detail, "fine-grained") {
		t.Errorf("GrantCaps = evidence %q, want the credential kind an empty scope set names", detail)
	}
}

// TestGitHubTheIdentityReadFillsTheGrantAtNoFurtherRequest holds the sharing that prices the
// grant accessor at nothing on a used connection: the scope header the identity read
// already carried is what the grant answers from, so a consumer that read the account
// pays once for both.
func TestGitHubTheIdentityReadFillsTheGrantAtNoFurtherRequest(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{githubUserRoute: recorded.raw(t, "rest_user")})
	h.instance.answerHeaders(githubUserRoute, http.Header{"X-Oauth-Scopes": []string{"repo, workflow"}})

	account, err := h.client.Whoami(t.Context())
	if err != nil {
		t.Fatalf("Whoami = %v, want the account", err)
	}
	if want := []string{"repo", "workflow"}; strings.Join(account.Scopes, ",") != strings.Join(want, ",") {
		t.Errorf("Whoami = scopes %v, want %v: this product reports them in a header rather than in the body", account.Scopes, want)
	}
	before := h.instance.count()
	if _, err := h.client.GrantCaps(t.Context()); err != nil {
		t.Fatalf("GrantCaps after the identity read = %v", err)
	}
	if got := h.instance.count() - before; got != 0 {
		t.Errorf("GrantCaps after the identity read sent %d request(s), want 0", got)
	}
}

// TestGitHubTheAffordanceReadIsSentEveryCall holds that each call sends its read: the
// record is revalidated, never served unasked.
func TestGitHubTheAffordanceReadIsSentEveryCall(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example": recorded.raw(t, "rest_repo"),
	})
	for i := range 2 {
		if _, err := h.client.RepoAffordances(t.Context(), githubTestRef()); err != nil {
			t.Fatalf("RepoAffordances call %d = %v, want the affordances", i+1, err)
		}
	}
	if got := h.instance.count(); got != 2 {
		t.Errorf("two affordance reads sent %d request(s), want 2: every call revalidates the record", got)
	}
}

// TestGitHubTheGrantEvidenceCarriesNoPartOfTheCredential holds the grant evidence, which
// spells the scope header the instance answered, free of the token the identity
// read carried, on both reads that record it.
func TestGitHubTheGrantEvidenceCarriesNoPartOfTheCredential(t *testing.T) {
	for _, test := range []struct {
		read func(t *testing.T, c *Client)
		name string
	}{
		{name: "the_grant_read", read: func(t *testing.T, c *Client) {
			if _, err := c.GrantCaps(t.Context()); err != nil {
				t.Fatalf("GrantCaps = %v, want the capabilities", err)
			}
		}},
		{name: "the_identity_read", read: func(t *testing.T, c *Client) {
			if _, err := c.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v, want the account", err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorded := githubReadCaptures(t)
			h := githubNewHarness(t, map[string]string{githubUserRoute: recorded.raw(t, "rest_user")})
			h.instance.answerHeaders(githubUserRoute, http.Header{"X-Oauth-Scopes": []string{"repo, " + githubTestToken}})
			test.read(t, h.client)
			grant, err := h.client.GrantCaps(t.Context())
			if err != nil {
				t.Fatalf("GrantCaps = %v, want the capabilities", err)
			}
			detail := grant.Ev[CapReadMergeState].Detail
			if strings.Contains(detail, githubTestToken) {
				t.Errorf("GrantCaps = evidence %q, want no %q: the scope header is the instance's text", detail, githubTestToken)
			}
			if !strings.Contains(detail, "repo, ") {
				t.Errorf("GrantCaps = evidence %q, want the scopes the header carried", detail)
			}
		})
	}
}

// TestGitHubTheVersionEvidenceCarriesNoPartOfTheCredential holds the metadata endpoint's
// installed version, the instance's text, to the evidence it is quoted into: an
// instance echoing the credential there reaches neither detail with it.
func TestGitHubTheVersionEvidenceCarriesNoPartOfTheCredential(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		githubMetaRoute:     `{"installed_version":"3.20.0 ` + githubTestToken + `"}`,
		githubVersionsRoute: githubServedVersions,
	})
	githubWithWitness(h.instance)
	caps, err := h.client.ConnectionCaps(t.Context())
	if err != nil {
		t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
	}
	for name, detail := range map[string]string{
		"Ev[rerun_checks]": caps.Ev[CapRerunChecks].Detail,
		"RerunScopeEv":     caps.RerunScopeEv.Detail,
	} {
		if strings.Contains(detail, githubTestToken) {
			t.Errorf("ConnectionCaps = %s detail %q, want no %q: the version is the instance's text", name, detail, githubTestToken)
		}
		if !strings.Contains(detail, "an appliance at 3.20.0") {
			t.Errorf("ConnectionCaps = %s detail %q, want the version the instance reported", name, detail)
		}
	}
}
