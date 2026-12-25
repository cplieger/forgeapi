package actions_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// recordedMeta is github.com's GET /meta answer of 11 December 2026 cut to
// the first entries of its domains.actions_inbound lists; GitHub's
// documented example carries no such member
// (https://docs.github.com/en/rest/meta/meta#get-github-meta-information).
const recordedMeta = `{"verifiable_password_authentication":false,"domains":{"website":["*.github.com"],` +
	`"actions_inbound":{"full_domains":["github.com","api.github.com","codeload.github.com"],` +
	`"wildcard_domains":["*.githubusercontent.com","*.core.windows.net"]}}}`

func TestInboundDomainsAnswersBothListsToAnAnonymousClient(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.Answer("GET /meta", http.StatusOK, nil, recordedMeta)
	got, err := actions.InboundDomains(t.Context(), f.Client(t, ""))
	if err != nil || !slices.Equal(got.Full, []string{"github.com", "api.github.com", "codeload.github.com"}) ||
		!slices.Equal(got.Wildcard, []string{"*.githubusercontent.com", "*.core.windows.net"}) {
		t.Errorf("InboundDomains = (%+v, %v), want the recorded lists", got, err)
	}
}

func TestInboundDomainsAnswersAnAbsentListEmpty(t *testing.T) {
	c, f := dotCom(t)
	f.Answer("GET /meta", http.StatusOK, nil, `{"domains":{"actions_inbound":{"full_domains":["github.com"]}}}`)
	got, err := actions.InboundDomains(t.Context(), c)
	if err != nil || !slices.Equal(got.Full, []string{"github.com"}) || got.Wildcard == nil || len(got.Wildcard) != 0 {
		t.Errorf("InboundDomains = (%#v, %v), want one full domain and an empty wildcard list", got, err)
	}
}

func TestInboundDomainsRefusesMetadataNamingNeither(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	_, err := actions.InboundDomains(t.Context(), f.Client(t, token))
	if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Status != http.StatusOK {
		t.Errorf("InboundDomains = (%v, %q, %d), want unsupported on the 200", e.Kind, e.Code, e.Status)
	}
}
