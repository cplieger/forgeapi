package forgeapi

import (
	"strings"
	"testing"
)

// An envelope error's discriminator holding the token the document carried is
// counted as "other", never as that token.
func TestAnEnvelopeDiscriminatorHoldingTheTokenIsCountedAsOther(t *testing.T) {
	t.Run("github_type", func(t *testing.T) {
		recorded := githubReadCaptures(t)
		h := githubNewHarness(t, map[string]string{
			githubVersionsRoute: githubServedVersions,
			githubUserRoute:     recorded.raw(t, "rest_user"),
			githubDocumentRoute: `{"data":null,"errors":[{"type":"` + githubTestToken + `","message":"refused"}]}`,
		})
		if _, err := h.client.ListRepos(t.Context(), WithOwner("example")); err == nil {
			t.Fatal("ListRepos = nil, want the document's refusal")
		}
		checkCountedAsOther(t, h.spy.times, githubTestToken)
	})
	t.Run("gitlab_extensions_code", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{
			gitlabLookupRoute: `{"data":null,"errors":[{"message":"refused","extensions":{"code":"` + gitlabTestToken + `"}}]}`,
		})
		if _, err := h.client.ListRepos(t.Context(), WithOwner("123")); err == nil {
			t.Fatal("ListRepos = nil, want the document's refusal")
		}
		times := func(name string) int {
			h.spy.mu.Lock()
			defer h.spy.mu.Unlock()
			return h.spy.fired[name]
		}
		checkCountedAsOther(t, times, gitlabTestToken)
	})
}

func checkCountedAsOther(t *testing.T, times func(string) int, token string) {
	t.Helper()
	if n := times("EnvelopeError:" + token); n != 0 {
		t.Errorf("EnvelopeError counted %q %d times, want never", token, n)
	}
	if n := times("EnvelopeError:other"); n == 0 {
		t.Error(`EnvelopeError never counted "other", want the discriminator counted as other`)
	}
}

// An unmapped enumeration value holding the token a request carried is logged
// as "other", never as that token.
func TestAnUnmappedValueHoldingTheTokenIsLoggedAsOther(t *testing.T) {
	recorded := githubReadCaptures(t)
	node := `{"databaseId":3,"nameWithOwner":"example/r3","url":"https://forge.example/example/r3","isPrivate":false,"viewerPermission":"` + githubTestToken + `"}`
	h := githubNewHarness(t, map[string]string{
		githubVersionsRoute: githubServedVersions,
		githubUserRoute:     recorded.raw(t, "rest_user"),
		githubDocumentRoute: githubOwnedPage(node),
	})
	if _, err := h.client.ListRepos(t.Context(), WithOwner("example")); err != nil {
		t.Fatalf("ListRepos = %v, want the listing", err)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "forgeapi unmapped enumeration value") {
		t.Fatalf("logs = %q, want the unmapped value's line", logs)
	}
	if strings.Contains(logs, githubTestToken) {
		t.Errorf("logs = %q, want no %q", logs, githubTestToken)
	}
}
