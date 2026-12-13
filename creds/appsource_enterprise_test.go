package creds

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
)

// rehost sends every request to f's server, wherever it is addressed, so a
// test can stand in for github.com.
type rehost struct{ f *appFake }

func (r rehost) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Host = r.f.srv.Listener.Addr().String()
	out.URL.Path = r.f.base + out.URL.Path
	return r.f.srv.Client().Transport.RoundTrip(out)
}

const dotcomMintPath = "/app/installations/42/access_tokens"

func TestTheEnterpriseLookupSendsItsPathWithTheJWT(t *testing.T) {
	f := newAppFake(t, nil)
	f.answer("GET /enterprises/bigco/installation", answerJSON(http.StatusOK, `{"id":42,"target_type":"Enterprise"}`))
	f.answer("POST "+dotcomMintPath, mintedAnswer("ghs_x"))
	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	s, err := NewAppSource(conn, testAppKey(t, "123456"), AppSourceConfig{Installation: InstallationOfEnterprise("bigco"), Grant: FullGrant()},
		appOptions(link.FakeInstance().(forgeapi.Option), forgeapi.WithWireTransport(rehost{f}))...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_x" {
		t.Fatalf("Token = %q, %v, want the token minted for the enterprise installation", tok, err)
	}
	auth, _ := f.sent("GET /enterprises/bigco/installation")
	if len(auth) != 1 || !strings.HasPrefix(auth[0], "Bearer ") || strings.Count(auth[0], ".") != 2 {
		t.Errorf("the lookup was sent %d time(s) carrying %q, want once with the App JWT", len(auth), auth)
	}
	if _, bodies := f.sent("POST " + dotcomMintPath); len(bodies) != 1 || bodies[0] != "" {
		t.Errorf("the mints for installation 42 carried %q, want one with no body", bodies)
	}
	if id, err := s.Resolve(t.Context()); err != nil || id != 42 {
		t.Errorf("Resolve = %d, %v, want the looked-up 42", id, err)
	}
}

func TestTheEnterpriseSelectorIsRefusedOnGHES(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_x"))
	narrow := AppGrant{Permissions: map[string]string{"contents": "read"}}
	tests := []struct {
		grant AppGrant
		name  string
		web   string
		code  string
	}{
		{name: "an Enterprise Server", web: f.srv.URL, grant: FullGrant(), code: forgeapi.CodeAppGrantInvalid},
		{name: "a narrowed grant on github.com", web: "https://github.com", grant: narrow, code: forgeapi.CodeAppGrantInvalid},
		{name: "a narrowed grant on GHE.com", web: "https://octo.ghe.com", grant: narrow, code: forgeapi.CodeAppGrantInvalid},
		{name: "github.com", web: "https://github.com", grant: FullGrant()},
		{name: "GHE.com", web: "https://octo.ghe.com", grant: FullGrant()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conn := f.conn()
			conn.WebBaseURL = test.web
			s, err := NewAppSource(conn, testAppKey(t, "123456"), AppSourceConfig{Installation: InstallationOfEnterprise("bigco"), Grant: test.grant}, appOptions()...)
			if test.code == "" {
				if err != nil || s == nil {
					t.Errorf("NewAppSource = %v, %v, want a source", s, err)
				}
				return
			}
			if s != nil || codeOfErr(err) != test.code {
				t.Errorf("NewAppSource = %v, %v, want no source and %q", s, err, test.code)
			}
		})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seen) != 0 {
		t.Errorf("GitHub saw %q, want nothing", f.seen)
	}
}

// enterpriseLookups are lookups answering installation 42 as an enterprise
// one.
var enterpriseLookups = map[string]struct {
	in            Installation
	route, answer string
}{
	"only_installation": {
		OnlyInstallation(), "GET /api/v3/app/installations", `[{"id":42,"target_type":"Enterprise","account":{"slug":"bigco"}}]`,
	},
	"an_org": {InstallationOfOrg("example"), "GET /api/v3/orgs/example/installation", `{"id":42,"target_type":"Enterprise"}`},
}

func TestANarrowedGrantForAnEnterpriseInstallationSendsNoMint(t *testing.T) {
	for name, lookup := range enterpriseLookups {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, mintedAnswer("ghs_x"))
			f.answer(lookup.route, answerJSON(http.StatusOK, lookup.answer))
			grant := AppGrant{Permissions: map[string]string{"contents": "read"}}
			s, err := NewAppSource(f.conn(), testAppKey(t, "123456"), AppSourceConfig{Installation: lookup.in, Grant: grant}, appOptions()...)
			if err != nil {
				t.Fatalf("Setup: NewAppSource = %v", err)
			}
			_, err = s.Token(t.Context())
			sourceRefusal(t, err, forgeapi.CodeAppGrantInvalid, 0)
			if got := s.State(); got != forgeapi.CredReconnectRequired {
				t.Errorf("State = %v, want reconnect_required", got)
			}
			endHold(s)
			_, err = s.Mint(t.Context())
			sourceRefusal(t, err, forgeapi.CodeAppGrantInvalid, 0)
			if n, m := f.count(lookup.route), f.mints(); n != 1 || m != 0 {
				t.Errorf("GitHub saw %d lookup(s) and %d mint(s), want one lookup and no mint", n, m)
			}
		})
	}
}

func TestAFullGrantMintsForAnEnterpriseInstallation(t *testing.T) {
	for name, lookup := range enterpriseLookups {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, mintedAnswer("ghs_x"))
			f.answer(lookup.route, answerJSON(http.StatusOK, lookup.answer))
			s := newApp(t, f, lookup.in)
			if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_x" {
				t.Errorf("Token = %q, %v, want the minted token", tok, err)
			}
			if n := f.mints(); n != 1 {
				t.Errorf("GitHub saw %d mint(s), want 1", n)
			}
		})
	}
}
