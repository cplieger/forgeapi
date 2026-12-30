package forgewire

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

func TestDetectNamesTheForge(t *testing.T) {
	f := newForge(t, 0)
	c := forgeConnector(t, testStore(t), nil)
	conn := forgeapi.Connection{WebBaseURL: f.web + "/", Credential: staticToken("ghp_one")}
	got, err := c.Detect(t.Context(), conn, Reach{})
	if err != nil {
		t.Fatalf("Detect = %v", err)
	}
	want := Detected{WebBaseURL: f.web, APIBaseURL: f.APIURL(), Version: "3.20.0", Family: forgeapi.FamilyGitHub, Product: forgeapi.ProductGHES}
	if got != want {
		t.Errorf("Detect = %+v; want %+v", got, want)
	}
	if n := f.Sent("GET /user"); n != 0 {
		t.Errorf("detection read the account %d times; want an anonymous detection", n)
	}
}

func TestDetectSendsNoSecretOfTheConnection(t *testing.T) {
	f := newForge(t, 0)
	c := forgeConnector(t, testStore(t), nil)
	for name, conn := range map[string]forgeapi.Connection{
		"a gateway header": gatewayConn(f, "gw"),
		"a proxy login":    {WebBaseURL: f.web, Proxy: "http://127.0.0.1:1", ProxyUsername: "u", ProxyPassword: masked.NewSecret("p")},
	} {
		t.Run(name, func(t *testing.T) {
			var fe *forgeapi.Error
			if _, err := c.Detect(t.Context(), conn, Reach{}); !errors.As(err, &fe) || fe.Code != forgeapi.CodeConnectionInvalid {
				t.Errorf("Detect = %v; want %s", err, forgeapi.CodeConnectionInvalid)
			}
		})
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}
