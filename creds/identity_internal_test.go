package creds

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func TestStoredIdentityCoversKeyBindingAndDestination(t *testing.T) {
	key, binding, dest := "k", int64(5), [32]byte{2}
	base := storedIdentity(key, binding, dest)
	if again := storedIdentity(key, binding, dest); again != base {
		t.Errorf("the same inputs answered two identities")
	}
	if len(base) != 32 {
		t.Errorf("the identity is %d bytes, want a SHA-256's 32", len(base))
	}
	for name, got := range map[string]string{
		"another key":                    storedIdentity("j", binding, dest),
		"another binding":                storedIdentity(key, 6, dest),
		"another destination":            storedIdentity(key, binding, [32]byte{4}),
		"a key and binding run together": storedIdentity("k5", 0, dest),
	} {
		if got == base {
			t.Errorf("%s answered the same identity", name)
		}
	}

	f, _ := rotating(t)
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	s := &MemStore{}
	made := s.Seed(t, "k", dueRecord(t, conn, opts))
	src := mustSource(t, conn, custodyOf(s), "k", made.Binding, opts)
	if got := mustSource(t, conn, custodyOf(s), "k", made.Binding, opts).facts(); got != src.facts() {
		t.Errorf("a second source over the same record vouches %+v, want %+v", got, src.facts())
	}
	acq, err := src.Committed().Acquire(t.Context())
	if err != nil {
		t.Fatalf("Setup: Committed().Acquire = %v", err)
	}
	if acq.Facts() != src.facts() {
		t.Errorf("the committed source vouches %+v, want its stored source's %+v", acq.Facts(), src.facts())
	}
}
