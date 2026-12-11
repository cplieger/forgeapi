//go:build !windows

package creds

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func TestStoredIdentityCoversScopeKeyBindingAndDestination(t *testing.T) {
	scope, key, binding, dest := [16]byte{1}, "k", uint64(5), [32]byte{2}
	base := storedIdentity(scope, key, binding, dest)
	if again := storedIdentity(scope, key, binding, dest); again != base {
		t.Errorf("the same inputs answered two identities")
	}
	if len(base) != 32 {
		t.Errorf("the identity is %d bytes, want a SHA-256's 32", len(base))
	}
	for name, got := range map[string]string{
		"another scope":                  storedIdentity([16]byte{3}, key, binding, dest),
		"another key":                    storedIdentity(scope, "j", binding, dest),
		"another binding":                storedIdentity(scope, key, 6, dest),
		"another destination":            storedIdentity(scope, key, binding, [32]byte{4}),
		"a key and binding run together": storedIdentity(scope, "k5", 0, dest),
	} {
		if got == base {
			t.Errorf("%s answered the same identity", name)
		}
	}

	f, _ := rotating(t)
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	a, b := openStore(t, storeDir(t)), openStore(t, storeDir(t))
	ma := mustCreate(t, a, "k", 0, dueRecord(t, conn, opts))
	mb := mustCreate(t, b, "k", 0, dueRecord(t, conn, opts))
	if ma.Binding != mb.Binding {
		t.Fatalf("Setup: the two stores drew bindings %d and %d, want one", ma.Binding, mb.Binding)
	}
	sa := mustSource(t, conn, a, "k", ma.Binding, opts)
	sb := mustSource(t, conn, b, "k", mb.Binding, opts)
	if sa.facts().Identity == sb.facts().Identity {
		t.Errorf("sources over two stores at one key and binding vouch one identity")
	}
	if got := mustSource(t, conn, a, "k", ma.Binding, opts).facts(); got != sa.facts() {
		t.Errorf("a second source over the same record vouches %+v, want %+v", got, sa.facts())
	}
	acq, err := sa.Committed().Acquire(t.Context())
	if err != nil {
		t.Fatalf("Setup: Committed().Acquire = %v", err)
	}
	if acq.Facts() != sa.facts() {
		t.Errorf("the committed source vouches %+v, want its stored source's %+v", acq.Facts(), sa.facts())
	}
}
