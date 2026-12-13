//go:build unix

package creds

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/sealed/v2"
)

// TestStaleAndUnopenableValuesAreReported rotates a real key file: a value
// sealed before the rotation opens stale, one sealed after opens current,
// and one under a key the file never held opens under none.
func TestStaleAndUnopenableValuesAreReported(t *testing.T) {
	ctx := t.Context()
	kf, err := sealed.OpenKeyFile(ctx, filepath.Join(t.TempDir(), "keys", "sealing.key"))
	if err != nil {
		t.Fatalf("Setup: OpenKeyFile = %v", err)
	}
	t.Cleanup(func() { _ = kf.Close() })
	if err := kf.Create(ctx); err != nil {
		t.Fatalf("Setup: Create = %v", err)
	}
	s := kf.Sealer()
	before := encoded(t, s, codecState(t))
	idle := sealed.ResealHook{
		Pending: func(context.Context, sealed.ResealInput) (sealed.ResealPending, error) {
			return sealed.ResealPending{}, nil
		},
		Reseal: func(context.Context, sealed.ResealInput) (int, error) { return 0, nil },
	}
	rotate := sealed.RotateInput{KeyFile: kf, Hooks: map[string]sealed.ResealHook{"forgeapi-creds": idle}}
	if code := sealed.RunRotateKey(ctx, rotate, nil, io.Discard, io.Discard); code != 0 {
		t.Fatalf("Setup: rotate-key exit %d", code)
	}

	st := decoded(t, s, before)
	st.records["b"] = &row{rec: st.records["b"].rec}
	foreign := sealFor(t, sealed.NewEphemeral(), st.store, "a", st.records["a"].rec.Binding, forgeapi.FamilyGitHub, "https://github.com", fieldSettings, `{}`)
	data := edit(t, encoded(t, s, st), st.records["a"].sealed[fieldSettings], foreign)
	got := decoded(t, s, data)

	a, b := got.records["a"], got.records["b"]
	want := map[string][fieldCount]openState{
		"a": {openStale, 0, openStale, openUnopenable},
		"b": {openCurrent, openCurrent, openCurrent, openCurrent},
	}
	if a.open != want["a"] {
		t.Errorf("record a opened %v, want %v", a.open, want["a"])
	}
	if b.open != want["b"] {
		t.Errorf("record b opened %v, want %v", b.open, want["b"])
	}
	if a.rec.Token.Reveal() != codecTokenA || !a.rec.Settings.IsZero() {
		t.Error("a stale value did not open to its payload, or an unopenable one left settings set")
	}
	if a.sealed[fieldSettings] != foreign {
		t.Error("the unopenable value was not kept as the file holds it")
	}
}
