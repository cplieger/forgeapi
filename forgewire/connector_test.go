package forgewire

import (
	"context"
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func noopCheck(context.Context, *forgeapi.Client, Caps) (any, error) { return nil, nil }

func TestNewRefusesAnInvalidConfig(t *testing.T) {
	store := testStore(t)
	cases := []struct {
		name string
		cfg  Config
	}{
		{"no custody", Config{}},
		{"check without a name", Config{Custody: store.custody, Checks: []Check{{Run: noopCheck}}}},
		{"check without a run", Config{Custody: store.custody, Checks: []Check{{Name: "app_access"}}}},
		{"check named twice", Config{Custody: store.custody, Checks: []Check{
			{Name: "app_access", Run: noopCheck}, {Name: "app_access", Run: noopCheck},
		}}},
		{"unknown required grant", Config{Custody: store.custody, Require: []forgeapi.GrantCap{"fly"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(tc.cfg)
			if !errors.Is(err, ErrConfigInvalid) || c != nil {
				t.Errorf("New = %v, %v; want nil, ErrConfigInvalid", c, err)
			}
		})
	}
}

func TestNewKeepsItsOwnCopyOfTheConfig(t *testing.T) {
	checks := []Check{{Name: "app_access", Run: noopCheck}}
	require := []forgeapi.GrantCap{forgeapi.GrantCapabilities()[0]}
	c, err := New(Config{Custody: testStore(t).custody, Checks: checks, Require: require})
	if err != nil {
		t.Fatalf("New = %v", err)
	}
	checks[0].Name = "changed"
	require[0] = "changed"
	if c.cfg.Checks[0].Name != "app_access" || c.cfg.Require[0] == "changed" {
		t.Errorf("the Connector's config moved with the caller's slices: %+v", c.cfg)
	}
}

func TestEveryCallAfterCloseAnswersErrClosed(t *testing.T) {
	store := testStore(t)
	saved := saveToken(t, store, "forge", forgeapi.Connection{WebBaseURL: dotCom, Family: forgeapi.FamilyGitHub}, forgeOptions, "ghp_saved")
	c := forgeConnector(t, store, nil)
	v := VersionOf(saved.Binding)
	d := deviceDraft("forge")
	calls := map[string]func() error{
		"Detect": func() error { _, err := c.Detect(t.Context(), d.Connection, Reach{}); return err },
		"Check":  func() error { _, err := c.Check(t.Context(), person, d); return err },
		"Save":   func() error { _, err := c.Save(t.Context(), person, d, "ticket", store.save("x")); return err },
		"Remove": func() error { _, err := c.Remove(t.Context(), person, "forge", v, store.remove); return err },
		"Version": func() error {
			_, _, err := c.Version(t.Context(), "forge")
			return err
		},
		"StartDevice":  func() error { _, err := c.StartDevice(t.Context(), person, d, deviceRequest); return err },
		"ReadDevice":   func() error { _, err := c.ReadDevice(person, "handle"); return err },
		"CancelDevice": func() error { return c.CancelDevice(person, "handle") },
	}
	for _, round := range []string{"after Close", "after a second Close"} {
		c.Close()
		for name, call := range calls {
			if err := call(); !errors.Is(err, ErrClosed) {
				t.Errorf("%s %s = %v; want ErrClosed", name, round, err)
			}
		}
	}
	if e := mustLoad(t, store, "forge"); !e.Present || VersionOf(e.Record.Binding) != v {
		t.Errorf("the saved record moved after Close: present %v", e.Present)
	}
}
