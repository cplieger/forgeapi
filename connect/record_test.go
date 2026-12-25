package connect

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

func mustTarget(t *testing.T, conn forgeapi.Connection, grant [32]byte, opts ...forgeapi.Option) target {
	t.Helper()
	tg, err := targetOf(conn, opts, grant)
	if err != nil {
		t.Fatalf("Setup: targetOf = %v", err)
	}
	return tg
}

var (
	githubConn = forgeapi.Connection{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com"}
	gheConn    = forgeapi.Connection{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://ghe.example"}
)

func mustNext(t *testing.T, in *recordInput) creds.Record {
	t.Helper()
	rec, err := nextRecord(in)
	if err != nil {
		t.Fatalf("nextRecord = %v", err)
	}
	return rec
}

func TestTargetOfNamesTheStoredDestination(t *testing.T) {
	t.Run("the stored digest and the web base", func(t *testing.T) {
		tg := mustTarget(t, githubConn, [32]byte{})
		want, err := creds.DigestDestination(githubConn)
		if err != nil {
			t.Fatalf("Setup: DigestDestination = %v", err)
		}
		d, err := forgeapi.DestinationOf(githubConn)
		if err != nil {
			t.Fatalf("Setup: DestinationOf = %v", err)
		}
		if tg.dest != want || tg.web != d.Web() || tg.family != forgeapi.FamilyGitHub {
			t.Errorf("targetOf = %q %v; want %q, the DigestDestination digest, GitHub", tg.web, tg.dest == want, d.Web())
		}
	})
	t.Run("an option widening the address policy is another destination", func(t *testing.T) {
		if mustTarget(t, gheConn, [32]byte{}).dest == mustTarget(t, gheConn, [32]byte{}, forgeapi.WithPrivateAddresses(true)).dest {
			t.Error("WithPrivateAddresses left the destination digest unchanged")
		}
	})
	t.Run("no family", func(t *testing.T) {
		conn := githubConn
		conn.Family = forgeapi.FamilyUnknown
		if _, err := targetOf(conn, nil, [32]byte{}); !errors.Is(err, ErrDraftInvalid) {
			t.Errorf("targetOf = %v; want ErrDraftInvalid", err)
		}
	})
	t.Run("a destination the base refuses", func(t *testing.T) {
		conn := githubConn
		conn.WebBaseURL = "https://github.com/?q=1"
		var fe *forgeapi.Error
		if _, err := targetOf(conn, nil, [32]byte{}); !errors.As(err, &fe) {
			t.Errorf("targetOf = %v; want the base's *forgeapi.Error", err)
		}
	})
}

func TestDraftSettingsHoldsTheStoreBound(t *testing.T) {
	// {"a":"…"} is 8 bytes around the string.
	object := func(size int) []byte { return []byte(`{"a":"` + strings.Repeat("x", size-8) + `"}`) }
	t.Run("64 KiB", func(t *testing.T) {
		if _, err := draftSettings(object(64 << 10)); err != nil {
			t.Errorf("draftSettings(64 KiB) = %v; want accepted", err)
		}
	})
	for name, data := range map[string][]byte{
		"one byte over": object(64<<10 + 1),
		"not an object": []byte(`["secret-value"]`),
		"a fraction":    []byte(`{"secret-value":1.5}`),
		"empty":         nil,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := draftSettings(data)
			if !errors.Is(err, ErrDraftInvalid) || errors.Is(err, creds.ErrRecordInvalid) {
				t.Fatalf("draftSettings = %v; want ErrDraftInvalid alone", err)
			}
			if strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "xxx") {
				t.Errorf("the refusal %q quotes the settings", err)
			}
		})
	}
	t.Run("two spellings are one value", func(t *testing.T) {
		a, errA := draftSettings([]byte(`{"b":1, "a":2}`))
		b, errB := draftSettings([]byte(`{"a":2,"b":1}`))
		if errA != nil || errB != nil || !a.Equal(b) {
			t.Errorf("draftSettings = %v, %v, equal %v; want equal", errA, errB, a.Equal(b))
		}
	})
}

func TestNextRecordStartsANewBindingForANewCredential(t *testing.T) {
	store := openAt(t, filepath.Join(t.TempDir(), "credentials"))
	tg := mustTarget(t, githubConn, [32]byte{})
	pat := &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_one")}
	in := &recordInput{secret: pat, account: "person", settings: settingsOf(t, `{"n":1}`), target: tg, from: fromPerson}
	created, ok, err := store.Create("main", 0, mustNext(t, in))
	if err != nil || !ok {
		t.Fatalf("Create = %v, %v; want the person's credential saved", ok, err)
	}
	t.Run("the record names the target", func(t *testing.T) {
		if created.Family != forgeapi.FamilyGitHub || created.WebBaseURL != tg.web || created.Destination != tg.dest ||
			created.GrantDigest != ([32]byte{}) || created.Account != "person" || created.Token.Reveal() != "ghp_one" {
			t.Errorf("created = %+v; want the target's family, web base and digest, the account and the token", created)
		}
	})
	t.Run("a new credential over a saved one draws a new binding", func(t *testing.T) {
		in := *in
		in.secret = &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_two")}
		in.loaded = &created
		saved, ok, err := store.Replace("main", created, mustNext(t, &in))
		if err != nil || !ok || saved.Binding == created.Binding || saved.Token.Reveal() != "ghp_two" {
			t.Errorf("Replace = binding %d, %v, %v; want a binding other than %d and the new token", saved.Binding, ok, err, created.Binding)
		}
	})
	t.Run("a device record carries the whole grant", func(t *testing.T) {
		granted := &creds.Record{
			Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_one"), RefreshToken: masked.NewSecret("ghr_one"),
			Expiry: time.Unix(2e9, 0), ClientID: "Iv1.app", Scopes: []string{"repo"}, Destination: tg.dest,
		}
		in := &recordInput{secret: granted, account: "person", settings: settingsOf(t, `{}`), target: tg, from: fromDevice}
		rec := mustNext(t, in)
		if !rec.RefreshToken.Equal(granted.RefreshToken) || rec.ClientID != "Iv1.app" || !rec.Expiry.Equal(granted.Expiry) || rec.Binding != 0 {
			t.Errorf("nextRecord = %+v; want the granted pair, client and expiry under no binding", rec)
		}
		granted.Scopes[0] = "changed"
		if rec.Scopes[0] != "repo" {
			t.Error("the record shares its scopes with the granted record")
		}
	})
	t.Run("a device record granted for another destination", func(t *testing.T) {
		granted := &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghu_one"), Destination: mustTarget(t, gheConn, [32]byte{}).dest}
		in := &recordInput{secret: granted, settings: settingsOf(t, `{}`), target: tg, from: fromDevice}
		if _, err := nextRecord(in); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("nextRecord = %v; want ErrConnectionChanged", err)
		}
	})
}

func TestNextRecordKeepsARetainedCredential(t *testing.T) {
	store := openAt(t, filepath.Join(t.TempDir(), "credentials"))
	c := mustConnector(t, store)
	tg := mustTarget(t, githubConn, [32]byte{})
	pat := &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_one")}
	first := mustNext(t, &recordInput{secret: pat, account: "person", settings: settingsOf(t, `{"n":1}`), target: tg, from: fromPerson})
	first.Usability = creds.UsabilitySpent
	created, ok, err := store.Create("main", 0, first)
	if err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}

	t.Run("a settings save keeps the binding and moves the version", func(t *testing.T) {
		in := &recordInput{loaded: &created, account: "other", settings: settingsOf(t, `{"n":2}`), target: tg, from: fromStore}
		saved, ok, err := store.Replace("main", created, mustNext(t, in))
		if err != nil || !ok {
			t.Fatalf("Replace = %v, %v; want the settings saved", ok, err)
		}
		if saved.Binding != created.Binding || saved.Account != "person" || saved.Usability != creds.UsabilitySpent ||
			!saved.Settings.Equal(in.settings) || c.VersionOf(saved) == c.VersionOf(created) {
			t.Errorf("saved = binding %d account %q mark %v; want binding %d, the stored account and mark, the new settings and a new version",
				saved.Binding, saved.Account, saved.Usability, created.Binding)
		}
		created = saved
	})
	t.Run("a retarget keeps the secret and its mark under a new binding", func(t *testing.T) {
		other := mustTarget(t, gheConn, [32]byte{})
		in := &recordInput{loaded: &created, account: "enterprise-person", settings: settingsOf(t, `{"n":3}`), target: other, from: fromStore}
		saved, ok, err := store.Replace("main", created, mustNext(t, in))
		if err != nil || !ok {
			t.Fatalf("Replace = %v, %v; want the retarget saved", ok, err)
		}
		if saved.Binding == created.Binding || saved.WebBaseURL != other.web || saved.Destination != other.dest ||
			saved.Account != "enterprise-person" || !saved.Token.Equal(created.Token) || saved.Usability != creds.UsabilitySpent {
			t.Errorf("saved = %+v; want a new binding at %q with the retained token, its mark and the checked account", saved, other.web)
		}
	})
	t.Run("another family at the same destination is a retarget", func(t *testing.T) {
		api := forgeapi.Connection{WebBaseURL: "https://forge.example", APIBaseURL: "https://forge.example/api/v1"}
		gitea, github := api, api
		gitea.Family, github.Family = forgeapi.FamilyGitea, forgeapi.FamilyGitHub
		from, to := mustTarget(t, gitea, [32]byte{}), mustTarget(t, github, [32]byte{})
		if from.dest != to.dest {
			t.Fatal("Setup: the two families' destinations differ; the case needs one destination")
		}
		loaded := created
		loaded.Family, loaded.WebBaseURL, loaded.Destination = forgeapi.FamilyGitea, from.web, from.dest
		rec := mustNext(t, &recordInput{loaded: &loaded, settings: settingsOf(t, `{}`), target: to, from: fromStore})
		if rec.Binding != 0 || rec.Family != forgeapi.FamilyGitHub {
			t.Errorf("nextRecord = binding %d family %v; want a new binding for GitHub", rec.Binding, rec.Family)
		}
	})
	t.Run("no saved record", func(t *testing.T) {
		in := &recordInput{settings: settingsOf(t, `{}`), target: tg, from: fromStore}
		if _, err := nextRecord(in); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("nextRecord = %v; want ErrConnectionChanged", err)
		}
	})
}

func TestNextRecordKeepsAnAppBindingOnlyForItsGrant(t *testing.T) {
	store := openAt(t, filepath.Join(t.TempDir(), "credentials"))
	org := creds.DigestGrant(creds.InstallationOfOrg("acme"), creds.FullGrant())
	tg := mustTarget(t, githubConn, org)
	app := &creds.Record{Kind: forgeapi.CredKindAppInstallation}
	created, ok, err := store.Create("app", 0, mustNext(t, &recordInput{secret: app, settings: settingsOf(t, `{"key":"pem"}`), target: tg, from: fromPerson}))
	if err != nil || !ok || created.GrantDigest != org {
		t.Fatalf("Setup: Create = %v, %v, grant kept %v", ok, err, created.GrantDigest == org)
	}
	t.Run("the same grant keeps it", func(t *testing.T) {
		rec := mustNext(t, &recordInput{loaded: &created, settings: settingsOf(t, `{"key":"pem","n":1}`), target: tg, from: fromStore})
		if rec.Binding != created.Binding {
			t.Errorf("binding = %d; want %d kept", rec.Binding, created.Binding)
		}
	})
	t.Run("another installation is a new binding", func(t *testing.T) {
		user := mustTarget(t, githubConn, creds.DigestGrant(creds.InstallationOfUser("acme"), creds.FullGrant()))
		saved, ok, err := store.Replace("app", created, mustNext(t, &recordInput{loaded: &created, settings: settingsOf(t, `{"key":"pem"}`), target: user, from: fromStore}))
		if err != nil || !ok || saved.Binding == created.Binding || saved.GrantDigest != user.grant {
			t.Errorf("Replace = binding %d, %v, %v; want a new binding with the new grant", saved.Binding, ok, err)
		}
	})
}

func TestNextRecordRefusesADraftWithNoRecord(t *testing.T) {
	grant := creds.DigestGrant(creds.OnlyInstallation(), creds.FullGrant())
	pat := &creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_one")}
	for name, in := range map[string]*recordInput{
		"a grant on a personal token": {secret: pat, settings: settingsOf(t, `{}`), target: mustTarget(t, githubConn, grant), from: fromPerson},
		"no credential":               {settings: settingsOf(t, `{}`), target: mustTarget(t, githubConn, [32]byte{}), from: fromPerson},
		"no provenance":               {secret: pat, settings: settingsOf(t, `{}`), target: mustTarget(t, githubConn, [32]byte{})},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := nextRecord(in); !errors.Is(err, ErrDraftInvalid) {
				t.Errorf("nextRecord = %v; want ErrDraftInvalid", err)
			}
		})
	}
}
