package creds_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// TestDigestGrantVectors pins the grant digest, computed apart from this
// package from its encoding: SHA-256 over uvarint-length-prefixed fields, the
// selector's kind and value, "full" or "named", then the permissions, the
// repository names and the repository ids, each list led by its count,
// sorted and without duplicates.
func TestDigestGrantVectors(t *testing.T) {
	cases := []struct {
		name string
		sel  creds.Installation
		g    creds.AppGrant
		want string
	}{
		{"by_id_full", creds.InstallationByID(42), creds.FullGrant(), "be6e02ea313ad59bf16538543a576141c8b98d38dfc7e5bb8f0dc5adfe55e023"},
		{
			"org_named",
			creds.InstallationOfOrg("acme"),
			creds.AppGrant{
				Permissions:  map[string]string{"metadata": "read", "contents": "write"},
				Repositories: []string{"web", "api", "web"}, RepositoryIDs: []int64{7, 3, 7},
			},
			"edc09d08ea16dd066329d0c289c68c5db01332de6ddbee397237148346cb6d33",
		},
		{"enterprise_full", creds.InstallationOfEnterprise("bigco"), creds.FullGrant(), "1615c0812a704e209bff4828afaad8aa832d6e8f814ba4f2ef67c1f5c852d234"},
		{"only_full", creds.OnlyInstallation(), creds.FullGrant(), "a20f582c48c7b6486d296d50922a0b9528386de9eef02363ca80ab9287a4e408"},
		{
			"repo_named",
			creds.InstallationOfRepo("acme/web"),
			creds.AppGrant{Permissions: map[string]string{"issues": "read"}},
			"ac7c45ea14868bfe0dabcf19273c84143ce1f8b9920576f5874725beb0285aa1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum := creds.DigestGrant(tc.sel, tc.g)
			if got := hex.EncodeToString(sum[:]); got != tc.want {
				t.Errorf("DigestGrant = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestDigestGrantIgnoresOrderAndDuplicates(t *testing.T) {
	sel := creds.InstallationOfOrg("acme")
	a := creds.AppGrant{
		Permissions:  map[string]string{"contents": "write", "metadata": "read"},
		Repositories: []string{"api", "web"}, RepositoryIDs: []int64{3, 7},
	}
	b := creds.AppGrant{
		Permissions:  map[string]string{"metadata": "read", "contents": "write"},
		Repositories: []string{"web", "api", "api"}, RepositoryIDs: []int64{7, 7, 3},
	}
	if creds.DigestGrant(sel, a) != creds.DigestGrant(sel, b) {
		t.Error("two spellings of one grant digest apart")
	}
}

func TestDigestGrantCoversEveryPart(t *testing.T) {
	sel := creds.InstallationOfOrg("acme")
	base := creds.AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"web"}}
	want := creds.DigestGrant(sel, base)
	cases := []struct {
		name string
		sel  creds.Installation
		g    creds.AppGrant
	}{
		{"another_selector_kind", creds.InstallationOfUser("acme"), base},
		{"another_selector_value", creds.InstallationOfOrg("other"), base},
		{"another_level", sel, creds.AppGrant{Permissions: map[string]string{"contents": "write"}, Repositories: []string{"web"}}},
		{"another_permission", sel, creds.AppGrant{Permissions: map[string]string{"issues": "read"}, Repositories: []string{"web"}}},
		{"another_repository", sel, creds.AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"api"}}},
		{"no_repository", sel, creds.AppGrant{Permissions: map[string]string{"contents": "read"}}},
		{"a_name_moved_into_the_level", sel, creds.AppGrant{Permissions: map[string]string{"contentsread": ""}, Repositories: []string{"web"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if creds.DigestGrant(tc.sel, tc.g) == want {
				t.Error("the digest did not move")
			}
		})
	}
	if creds.DigestGrant(creds.InstallationByID(1), creds.FullGrant()) == creds.DigestGrant(creds.InstallationByID(1), creds.AppGrant{}) {
		t.Error("the full grant and the zero grant share a digest")
	}
}

func TestTwoGrantsDifferingOnlyInIdsDigestApart(t *testing.T) {
	sel := creds.InstallationOfOrg("acme")
	perms := map[string]string{"contents": "read"}
	a := creds.DigestGrant(sel, creds.AppGrant{Permissions: perms, RepositoryIDs: []int64{1}})
	b := creds.DigestGrant(sel, creds.AppGrant{Permissions: perms, RepositoryIDs: []int64{2}})
	none := creds.DigestGrant(sel, creds.AppGrant{Permissions: perms})
	if a == b || a == none || b == none {
		t.Errorf("grants differing only in ids digest alike: ids 1 %x, ids 2 %x, none %x", a, b, none)
	}
	byName := creds.DigestGrant(sel, creds.AppGrant{Permissions: perms, Repositories: []string{"1"}})
	if byName == a {
		t.Error("a repository named 1 and the repository id 1 digest alike")
	}
}

func TestTheEnterpriseSelectorDigestsAsItsOwnKind(t *testing.T) {
	g := creds.FullGrant()
	ent := creds.DigestGrant(creds.InstallationOfEnterprise("acme"), g)
	for name, sel := range map[string]creds.Installation{
		"user": creds.InstallationOfUser("acme"),
		"org":  creds.InstallationOfOrg("acme"),
		"repo": creds.InstallationOfRepo("acme"),
	} {
		if creds.DigestGrant(sel, g) == ent {
			t.Errorf("the enterprise selector digests as the %s selector of the same name", name)
		}
	}
}

func TestDigestDestinationIsStableAndMasked(t *testing.T) {
	conn := forgeapi.Connection{WebBaseURL: "https://forge.example.com", APIBaseURL: "https://forge.example.com/api/v1"}
	d, err := creds.DigestDestination(conn)
	if err != nil {
		t.Fatalf("DigestDestination = %v", err)
	}
	t.Run("equal_for_one_destination", func(t *testing.T) {
		respelled, err := creds.DigestDestination(forgeapi.Connection{WebBaseURL: "HTTPS://Forge.Example.COM:443/", APIBaseURL: "https://FORGE.example.com/api/v1/"})
		if err != nil {
			t.Fatalf("DigestDestination(respelled) = %v", err)
		}
		if respelled != d {
			t.Error("two spellings of one destination digest apart")
		}
		again, _ := creds.DigestDestination(conn)
		if again != d {
			t.Error("one destination digests apart on a second call")
		}
	})
	t.Run("another_destination", func(t *testing.T) {
		other, err := creds.DigestDestination(forgeapi.Connection{WebBaseURL: "https://forge.example.com"})
		if err != nil {
			t.Fatalf("DigestDestination(derived) = %v", err)
		}
		if other == d || other == (creds.DestinationDigest{}) {
			t.Error("a derived destination digests as the explicit one, or as the zero digest")
		}
		gated := conn
		gated.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("token-a")}}
		withHeader, err := creds.DigestDestination(gated)
		if err != nil {
			t.Fatalf("DigestDestination(header) = %v", err)
		}
		if withHeader == d {
			t.Error("a gateway header leaves the stored digest unchanged")
		}
	})
	t.Run("refuses_what_destination_of_refuses", func(t *testing.T) {
		got, err := creds.DigestDestination(forgeapi.Connection{WebBaseURL: "http://forge.example.com"})
		var fe *forgeapi.Error
		if !errors.As(err, &fe) || fe.Code != forgeapi.CodePlaintextRefused {
			t.Errorf("DigestDestination(plaintext) = %v, want %s", err, forgeapi.CodePlaintextRefused)
		}
		if got != (creds.DestinationDigest{}) {
			t.Error("a refused destination answered a digest")
		}
	})
	t.Run("masked", func(t *testing.T) {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%q"} {
			if got := fmt.Sprintf(verb, d); got != "[redacted]" {
				t.Errorf("Sprintf(%s) = %q, want [redacted]", verb, got)
			}
		}
		if got := fmt.Sprintf("%v", creds.DestinationDigest{}); got != "" {
			t.Errorf("Sprintf(zero) = %q, want empty", got)
		}
		b, err := json.Marshal(d)
		if err != nil || string(b) != `"[redacted]"` {
			t.Errorf("json.Marshal = %s, %v, want \"[redacted]\"", b, err)
		}
		if got := d.LogValue().String(); got != "[redacted]" {
			t.Errorf("LogValue = %q, want [redacted]", got)
		}
	})
}
