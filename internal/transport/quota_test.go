package transport

import (
	"net/url"
	"testing"
)

// TestAnInstanceIsItsOriginAndMount holds Quota.Instance to FA §4.5 "How a
// client learns its quota": one installation's spellings name one instance,
// sibling mounts on one host name two.
func TestAnInstanceIsItsOriginAndMount(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"host_lowercased_default_port_dropped", "HTTPS://Git.Example.COM:443/", "https://git.example.com"},
		{"another_port_kept", "https://git.example.com:8443/a", "https://git.example.com:8443/a"},
		{"plain_http_default_port_dropped", "http://git.example.com:80/a", "http://git.example.com/a"},
		{"mount_kept_trailing_slash_trimmed", "https://host/a/", "https://host/a"},
		{"unreserved_escape_decoded", "https://host/%61%7E", "https://host/a~"},
		{"other_escape_upper_cased", "https://host/caf%c3%a9", "https://host/caf%C3%A9"},
		{"ipv6_bracketed", "https://[::1]:443/x", "https://[::1]/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatalf("Setup: url.Parse(%q): %v", tc.raw, err)
			}
			if got := instanceOf(u); got != tc.want {
				t.Errorf("instanceOf(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
	a, _ := url.Parse("https://host/a")
	b, _ := url.Parse("https://host/b")
	if instanceOf(a) == instanceOf(b) {
		t.Errorf("two sibling mounts both read %q, want two instances", instanceOf(a))
	}
}

// TestEachClientStartsOnAPendingQuotaOfItsOwn holds a client whose account is
// unknown to an account no other client shares.
func TestEachClientStartsOnAPendingQuotaOfItsOwn(t *testing.T) {
	u, _ := url.Parse("https://host/a")
	first, second := pendingQuota(u), pendingQuota(u)
	if first.Kind != QuotaPending || first.Instance != "https://host/a" || first.ID == 0 {
		t.Errorf("pendingQuota = %+v, want QuotaPending on https://host/a with a serial", first)
	}
	if first == second {
		t.Errorf("two clients' pending quotas are both %+v, want two", first)
	}
}
