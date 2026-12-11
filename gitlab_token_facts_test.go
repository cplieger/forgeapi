package forgeapi

import (
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestGitLabWhoamiStatesTheTokensDatesAndAddresses reads the token route's
// instants, its expiry date and its addresses into Account.TokenFacts.
func TestGitLabWhoamiStatesTheTokensDatesAndAddresses(t *testing.T) {
	const user = `{"id":42,"username":"example-user"}`
	addrs := func(texts ...string) string { return `["` + strings.Join(texts, `","`) + `"]` }
	cases := []struct {
		name, token string
		want        *TokenFacts
	}{
		{
			name:  "every_member",
			token: `{"scopes":["api"],"created_at":"2020-07-23T14:31:47.729Z","last_used_at":"2021-10-06T17:58:37.550Z","expires_at":"2027-01-31","last_used_ips":` + addrs("192.0.2.10", "2001:db8::1") + `}`,
			want: &TokenFacts{
				Created:     time.Date(2020, 7, 23, 14, 31, 47, 729e6, time.UTC),
				LastUsed:    time.Date(2021, 10, 6, 17, 58, 37, 550e6, time.UTC),
				Expires:     time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC),
				LastUsedIPs: []netip.Addr{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::1")},
			},
		},
		{
			name:  "never_used_and_never_expiring",
			token: `{"scopes":["api"],"created_at":"2020-07-23T14:31:47Z","last_used_at":null,"expires_at":null,"last_used_ips":[]}`,
			want:  &TokenFacts{Created: time.Date(2020, 7, 23, 14, 31, 47, 0, time.UTC)},
		},
		{
			name:  "an_address_that_does_not_parse_and_more_than_five",
			token: `{"scopes":["api"],"created_at":"2020-07-23T14:31:47Z","last_used_ips":` + addrs("192.0.2.1", "not an address", "fe80::1%eth0", "192.0.2.2", "192.0.2.3", "192.0.2.4", "192.0.2.5", "192.0.2.6") + `}`,
			want: &TokenFacts{
				Created:     time.Date(2020, 7, 23, 14, 31, 47, 0, time.UTC),
				LastUsedIPs: []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3"), netip.MustParseAddr("192.0.2.4"), netip.MustParseAddr("192.0.2.5")},
			},
		},
		{
			name:  "dates_that_do_not_parse",
			token: `{"scopes":["api"],"created_at":"2020-07-23T14:31:47Z","last_used_at":"yesterday","expires_at":"2027-01-31T00:00:00Z"}`,
			want:  &TokenFacts{Created: time.Date(2020, 7, 23, 14, 31, 47, 0, time.UTC)},
		},
		{name: "no_creation_instant", token: `{"scopes":["api"],"expires_at":"2027-01-31"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: user, gitlabTokenRoute: tc.token})
			gitlabReopen(t, h, tokens("glpat-placeholder"))
			account, err := h.client.Whoami(t.Context())
			if err != nil {
				t.Fatalf("Whoami = %v", err)
			}
			got := account.TokenFacts
			switch {
			case tc.want == nil && got != nil:
				t.Fatalf("Account.TokenFacts = %+v, want nil", got)
			case tc.want == nil:
				return
			case got == nil:
				t.Fatalf("Account.TokenFacts = nil, want %+v", tc.want)
			}
			if !got.Created.Equal(tc.want.Created) || !got.LastUsed.Equal(tc.want.LastUsed) || !got.Expires.Equal(tc.want.Expires) || !slices.Equal(got.LastUsedIPs, tc.want.LastUsedIPs) {
				t.Errorf("Account.TokenFacts = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestGitLabWhoamiStatesNoTokenFactsWithoutARecord holds Account.TokenFacts nil
// for a token the route answers no record for, and for one Whoami never
// reads the route for.
func TestGitLabWhoamiStatesNoTokenFactsWithoutARecord(t *testing.T) {
	const user = `{"id":42,"username":"example-user"}`
	const record = `{"scopes":["api"],"created_at":"2020-07-23T14:31:47Z"}`
	t.Run("a_granular_token_refused_its_own_read", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: user, gitlabTokenRoute: `{"message":"403 Forbidden"}`})
		h.instance.status(gitlabTokenRoute, 403)
		gitlabReopen(t, h, tokens("glpat-placeholder"))
		if account, err := h.client.Whoami(t.Context()); err != nil || account.TokenFacts != nil {
			t.Errorf("Whoami = (%+v, %v), want no token facts", account.TokenFacts, err)
		}
	})
	t.Run("an_unprefixed_token", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: user, gitlabTokenRoute: record})
		gitlabReopen(t, h, tokens("oauth-placeholder"))
		if account, err := h.client.Whoami(t.Context()); err != nil || account.TokenFacts != nil {
			t.Errorf("Whoami = (%+v, %v), want no token facts", account.TokenFacts, err)
		}
	})
}

// TestTokenFactsLogNoAddress holds a logged TokenFacts to its placeholder.
func TestTokenFactsLogNoAddress(t *testing.T) {
	var out strings.Builder
	facts := &TokenFacts{Created: time.Date(2020, 7, 23, 0, 0, 0, 0, time.UTC), LastUsedIPs: []netip.Addr{netip.MustParseAddr("192.0.2.10")}}
	slog.New(slog.NewTextHandler(&out, nil)).Info("checked", "token", facts)
	if got := out.String(); strings.Contains(got, "192.0.2.10") || strings.Contains(got, "2020") || !strings.Contains(got, `token="[token facts]"`) {
		t.Errorf("logged TokenFacts = %q, want the placeholder alone", got)
	}
}
