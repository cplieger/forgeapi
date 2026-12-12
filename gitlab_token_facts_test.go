package forgeapi

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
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
				LastUsedIPs: newTokenAddresses([]netip.Addr{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::1")}),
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
				LastUsedIPs: newTokenAddresses([]netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3"), netip.MustParseAddr("192.0.2.4"), netip.MustParseAddr("192.0.2.5")}),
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
				t.Fatalf("Account.TokenFacts = %s, want nil", factsText(got))
			case tc.want == nil:
				return
			case got == nil:
				t.Fatalf("Account.TokenFacts = nil, want %s", factsText(tc.want))
			}
			if !got.Created.Equal(tc.want.Created) || !got.LastUsed.Equal(tc.want.LastUsed) || !got.Expires.Equal(tc.want.Expires) || !slices.Equal(got.LastUsedIPs.Addrs(), tc.want.LastUsedIPs.Addrs()) {
				t.Errorf("Account.TokenFacts = %s, want %s", factsText(got), factsText(tc.want))
			}
		})
	}
}

// factsText spells f's addresses out, which its own renderings never do.
func factsText(f *TokenFacts) string {
	return fmt.Sprintf("{%v %v %v %v}", f.Created, f.LastUsed, f.Expires, f.LastUsedIPs.Addrs())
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
			t.Errorf("Whoami = (%v, %v), want no token facts", account.TokenFacts != nil, err)
		}
	})
	t.Run("an_unprefixed_token", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: user, gitlabTokenRoute: record})
		gitlabReopen(t, h, tokens("oauth-placeholder"))
		if account, err := h.client.Whoami(t.Context()); err != nil || account.TokenFacts != nil {
			t.Errorf("Whoami = (%v, %v), want no token facts", account.TokenFacts != nil, err)
		}
	})
}

// TestTokenFactsLogNoAddress holds every rendering of a token's addresses to
// no form of an address, at any depth: fmt under any verb, slog's text and
// JSON handlers and encoding/json, of the addresses, a TokenFacts, an Account
// and structs holding one in an exported or an unexported field. The
// addresses and a TokenFacts print the placeholder; fmt prints an Account's
// TokenFacts as a pointer.
func TestTokenFactsLogNoAddress(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.10")
	b := addr.As16()
	low := binary.BigEndian.Uint64(b[8:])
	forms := []string{addr.String(), strconv.FormatUint(low, 10), strconv.FormatUint(low, 16), strings.ToUpper(strconv.FormatUint(low, 16)), strconv.FormatUint(low, 8), strconv.FormatUint(low, 2)}
	facts := TokenFacts{Created: time.Date(2020, 7, 23, 0, 0, 0, 0, time.UTC), LastUsedIPs: newTokenAddresses([]netip.Addr{addr})}
	account := Account{Login: "example-user", TokenFacts: &facts}
	withPlaceholder := map[string]any{
		"addresses": facts.LastUsedIPs, "*addresses": &facts.LastUsedIPs,
		"facts": facts, "*facts": &facts,
	}
	withoutPlaceholder := map[string]any{
		"account": account, "*account": &account, "holder": struct{ Account Account }{account},
		"unexported_account": struct{ account Account }{account},
		"unexported_facts":   struct{ facts TokenFacts }{facts},
	}
	render := func(name string, v any) map[string]string {
		out := map[string]string{}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x", "%X", "%o", "%b", "%q"} {
			out["fmt "+verb+" "+name] = fmt.Sprintf(verb, v)
		}
		var text, js strings.Builder
		slog.New(slog.NewTextHandler(&text, nil)).Info("checked", "v", v)
		slog.New(slog.NewJSONHandler(&js, nil)).Info("checked", "v", v)
		out["slog text "+name] = text.String()
		out["slog json "+name] = js.String()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal(%s) = %v", name, err)
		}
		out["json "+name] = string(b)
		return out
	}
	check := func(values map[string]any, wantPlaceholder bool) {
		for name, v := range values {
			for what, got := range render(name, v) {
				for _, form := range forms {
					if strings.Contains(got, form) {
						t.Errorf("%s = %q, holds the address as %q", what, got, form)
					}
				}
				if wantPlaceholder && !strings.Contains(got, tokenAddressesText) {
					t.Errorf("%s = %q, want the placeholder", what, got)
				}
			}
		}
	}
	check(withPlaceholder, true)
	check(withoutPlaceholder, false)
	if v := slog.AnyValue(facts.LastUsedIPs).Resolve(); v.Kind() != slog.KindString || v.String() != tokenAddressesText {
		t.Errorf("resolved slog value = %v %q, want the placeholder string", v.Kind(), v.String())
	}
	if got := facts.LastUsedIPs.Addrs(); !slices.Equal(got, []netip.Addr{addr}) {
		t.Errorf("Addrs() = %v, want [%v]", got, addr)
	}
}
