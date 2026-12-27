package connect

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

var appKeys = sync.OnceValue(func() [2]*rsa.PrivateKey {
	var keys [2]*rsa.PrivateKey
	for i := range keys {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		keys[i] = k
	}
	return keys
})

// appPEM is the key file of a 2048-bit App key, the same within one test
// binary.
func appPEM(t *testing.T) masked.Secret {
	t.Helper()
	return pemOf(appKeys()[0])
}

// pemOf is key as GitHub's key file holds it.
func pemOf(key *rsa.PrivateKey) masked.Secret {
	return masked.NewSecret(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
}

func mustCandidate(t *testing.T, c *Connector, caller Caller, d *Draft) candidate {
	t.Helper()
	cand, err := c.candidateOf(&caller, d)
	if err != nil {
		t.Fatalf("candidateOf = %v", err)
	}
	return cand
}

func TestTheFingerprintNamesTheWholeCredential(t *testing.T) {
	c := mustConnector(t, testStore(t))
	app := func(issuer string, key masked.Secret) *Draft {
		return &Draft{Key: "app", Connection: githubConn, Credential: Credential{App: &AppKey{Issuer: issuer, PEM: key}}}
	}
	base := mustCandidate(t, c, person, app("Iv1.one", appPEM(t)))
	for name, tc := range map[string]struct {
		issuer string
		key    masked.Secret
		same   bool
	}{
		"the same App":             {"Iv1.one", appPEM(t), true},
		"another App with its key": {"Iv1.two", appPEM(t), false},
		"another key of the App":   {"Iv1.one", pemOf(appKeys()[1]), false},
	} {
		if got := mustCandidate(t, c, person, app(tc.issuer, tc.key)); (got.cred == base.cred) != tc.same || got.from != fromPerson {
			t.Errorf("%s: the same print = %v, want %v", name, got.cred == base.cred, tc.same)
		}
	}
	t.Run("a token prints by its value", func(t *testing.T) {
		one := mustCandidate(t, c, person, &Draft{Key: "k", Connection: githubConn, Credential: Credential{Token: masked.NewSecret("ghp_one")}})
		two := mustCandidate(t, c, person, &Draft{Key: "k", Connection: githubConn, Credential: Credential{Token: masked.NewSecret("ghp_two")}})
		if one.cred == two.cred || one.cred == [32]byte{} {
			t.Error("two tokens printed the same, or a token printed zero or another kind")
		}
	})
	t.Run("another Connector prints another value", func(t *testing.T) {
		if mustCandidate(t, mustConnector(t, testStore(t)), person, app("Iv1.one", appPEM(t))).cred == base.cred {
			t.Error("a second Connector's key printed the same")
		}
	})
	t.Run("a refresh or client id is part of a token's print", func(t *testing.T) {
		tok := masked.NewSecret("gho_one")
		plain := c.tokenPrint(forgeapi.CredKindRotatingOAuth, tok, masked.Secret{}, "client")
		if plain == c.tokenPrint(forgeapi.CredKindRotatingOAuth, tok, masked.NewSecret("ghr_one"), "client") ||
			plain == c.tokenPrint(forgeapi.CredKindRotatingOAuth, tok, masked.Secret{}, "other") ||
			plain == c.tokenPrint(forgeapi.CredKindStatic, tok, masked.Secret{}, "client") {
			t.Error("the refresh token, the client id or the kind left the print unchanged")
		}
	})
	t.Run("a kept token prints nothing", func(t *testing.T) {
		kept := mustCandidate(t, c, person, &Draft{Key: "k", Connection: githubConn, Keep: Keep{Credential: true}})
		if kept.cred != [32]byte{} || kept.from != fromStore {
			t.Errorf("kept candidate = %v; want no print, from the store", kept.from)
		}
	})
}

func TestKeepAndProbeDigestTheirMeaning(t *testing.T) {
	t.Run("header names compare without case or order", func(t *testing.T) {
		a := (&Keep{Headers: []string{"x-gateway", "X-Tenant"}}).digest()
		if b := (&Keep{Headers: []string{"X-Tenant", "X-GATEWAY", "x-tenant"}}).digest(); a != b {
			t.Error("two spellings of one header set digested differently")
		}
	})
	t.Run("each kept secret moves it", func(t *testing.T) {
		seen := map[[32]byte]string{}
		for name, k := range map[string]Keep{
			"none": {}, "credential": {Credential: true}, "client key": {ClientKey: true},
			"proxy password": {ProxyPassword: true}, "a header": {Headers: []string{"X-Gateway"}},
		} {
			d := k.digest()
			if other, dup := seen[d]; dup {
				t.Errorf("%s and %s digested the same", name, other)
			}
			seen[d] = name
		}
	})
	t.Run("a probe's permissions keep their order", func(t *testing.T) {
		a := (&Probe{Owner: "acme", Needs: []string{"a", "b"}}).digest()
		if a == (&Probe{Owner: "acme", Needs: []string{"b", "a"}}).digest() || a == (&Probe{Owner: "other", Needs: []string{"a", "b"}}).digest() {
			t.Error("another order or another owner digested the same")
		}
		if (*Probe)(nil).digest() == (&Probe{Owner: "", Needs: []string{""}}).digest() {
			t.Error("no probe digested as a probe of one empty permission")
		}
	})
}
