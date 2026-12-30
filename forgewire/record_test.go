package forgewire

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

func mustTarget(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) target {
	t.Helper()
	tg, err := targetOf(conn, opts)
	if err != nil {
		t.Fatalf("Setup: targetOf = %v", err)
	}
	return tg
}

var (
	githubConn = forgeapi.Connection{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com"}
	gheConn    = forgeapi.Connection{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://ghe.example"}
)

func TestTargetOfNamesTheStoredDestination(t *testing.T) {
	t.Run("the stored digest and the web base", func(t *testing.T) {
		tg := mustTarget(t, githubConn)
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
		if mustTarget(t, gheConn).dest == mustTarget(t, gheConn, forgeapi.WithPrivateAddresses(true)).dest {
			t.Error("WithPrivateAddresses left the destination digest unchanged")
		}
	})
	t.Run("the same address as another family's is another destination", func(t *testing.T) {
		conn := githubConn
		conn.APIBaseURL = "https://github.com/api"
		own := mustTarget(t, conn)
		rec := creds.Record{Family: conn.Family, Destination: own.dest}
		if !own.heldBy(&rec) {
			t.Fatal("Setup: a record is not held by its own destination")
		}
		conn.Family = forgeapi.FamilyGitea
		if other := mustTarget(t, conn); other.heldBy(&rec) {
			t.Error("a Gitea draft holds a GitHub record")
		}
	})
	t.Run("no family", func(t *testing.T) {
		conn := githubConn
		conn.Family = forgeapi.FamilyUnknown
		if _, err := targetOf(conn, nil); !errors.Is(err, ErrDraftInvalid) {
			t.Errorf("targetOf = %v; want ErrDraftInvalid", err)
		}
	})
	t.Run("a destination the base refuses", func(t *testing.T) {
		conn := githubConn
		conn.WebBaseURL = "https://github.com/?q=1"
		var fe *forgeapi.Error
		if _, err := targetOf(conn, nil); !errors.As(err, &fe) {
			t.Errorf("targetOf = %v; want the base's *forgeapi.Error", err)
		}
	})
}
