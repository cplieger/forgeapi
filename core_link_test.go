package forgeapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// coreToken is a credential core's credential answering one token.
type coreToken struct{ token string }

func (c coreToken) Token(context.Context) (transport.Acquired, error) {
	return transport.Acquired{Token: masked.NewSecret(c.token)}, nil
}

func (coreToken) Ready() bool { return true }

func openCore(t *testing.T, conn forgeapi.Connection, cred transport.Credential, at link.CoreAt) *transport.Conn {
	t.Helper()
	core, err := link.Core(conn, []forgeapi.Option{forgeapi.WithPrivateAddresses(true)}, cred, at)
	if err != nil {
		t.Fatalf("link.Core = %v, want a core", err)
	}
	t.Cleanup(core.Close)
	return core
}

func coreGet(path string) *transport.Request {
	return &transport.Request{
		Op: "Mint", Method: http.MethodGet, Path: path,
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone,
	}
}

func TestTheCoreCarriesTheConnectionsContainment(t *testing.T) {
	for _, proxied := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "through the proxy"}[proxied], func(t *testing.T) {
			web := newTLSRecipient(t, map[string]string{"GET /api/v3/app": `{}`}, nil)
			conn := witnessConnection(t, web, nil, forgeapi.FamilyGitHub, nil)
			var proxy *connectProxy
			if proxied {
				proxy = startConnectProxy(t, strings.TrimPrefix(web.srv.URL, "https://"))
				conn.Proxy = proxy.url
			}
			core := openCore(t, conn, coreToken{"app-jwt"}, link.CoreAPI)
			if _, err := core.Do(transport.Call(t.Context(), "Mint"), coreGet("/app")); err != nil {
				t.Fatalf("GET /app = %v, want an answer", err)
			}
			got := web.arrivals()
			want := []seen{{route: "GET /api/v3/app", auth: "Bearer app-jwt", header: gatewayValue, cert: true}}
			if !slices.Equal(got, want) {
				t.Errorf("arrivals = %+v, want %+v", got, want)
			}
			if proxied && len(proxy.targets()) != 1 {
				t.Errorf("the proxy was asked for %v, want one tunnel", proxy.targets())
			}
		})
	}
}

func TestTheCoreSendsNoAuthorizationWithoutACredential(t *testing.T) {
	const route = "POST /login/oauth/access_token"
	web := newTLSRecipient(t, map[string]string{route: `{"access_token":"a"}`}, nil)
	core := openCore(t, witnessConnection(t, web, nil, forgeapi.FamilyGitHub, nil), nil, link.CoreWeb)
	req := &transport.Request{
		Op: "Refresh", Method: http.MethodPost, Path: "/login/oauth/access_token",
		Form:     url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"r-1"}},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoCredential: true,
	}
	resp, err := core.Do(transport.Call(t.Context(), "Refresh"), req)
	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("the form exchange = %v, %v, want a 200", resp, err)
	}
	got := web.arrivals()
	want := []seen{{route: route, header: gatewayValue, cert: true}}
	if !slices.Equal(got, want) {
		t.Errorf("arrivals = %+v, want %+v (under the web base, no Authorization)", got, want)
	}
}

func TestTheCoreRefusesWhatDestinationOfRefuses(t *testing.T) {
	web := newTLSRecipient(t, nil, nil)
	base := func() forgeapi.Connection { return witnessConnection(t, web, nil, forgeapi.FamilyGitHub, nil) }
	cases := []struct {
		edit func(*forgeapi.Connection)
		name string
		want string
		// destination says DestinationOf refuses the connection with want too.
		destination bool
	}{
		{name: "a reserved header", destination: true, want: forgeapi.CodeHeaderReserved, edit: func(c *forgeapi.Connection) {
			c.Headers = []forgeapi.Header{{Name: "Authorization", Value: masked.NewSecret("x")}}
		}},
		{name: "a proxy URL carrying userinfo", destination: true, want: forgeapi.CodeConnectionInvalid, edit: func(c *forgeapi.Connection) {
			c.Proxy = "http://user:pass@127.0.0.1:3128"
		}},
		{name: "a plaintext web base", destination: true, want: forgeapi.CodePlaintextRefused, edit: func(c *forgeapi.Connection) {
			c.WebBaseURL = strings.Replace(c.WebBaseURL, "https://", "http://", 1)
		}},
		{name: "a known instance under another family", destination: true, want: forgeapi.CodeConnectionInvalid, edit: func(c *forgeapi.Connection) {
			c.WebBaseURL, c.Family = "https://github.com", forgeapi.FamilyGitLab
		}},
		{name: "a credential", want: forgeapi.CodeConnectionInvalid, edit: func(c *forgeapi.Connection) {
			c.Credential = mustStatic(t, *c, forgeapi.WithPrivateAddresses(true))
		}},
		{name: "anonymous", want: forgeapi.CodeConnectionInvalid, edit: func(c *forgeapi.Connection) {
			c.Anonymous = true
		}},
		{name: "no family", want: forgeapi.CodeConnectionInvalid, edit: func(c *forgeapi.Connection) {
			c.Family = forgeapi.FamilyUnknown
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := base()
			tc.edit(&conn)
			opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true)}
			for _, at := range []link.CoreAt{link.CoreWeb, link.CoreAPI} {
				core, err := link.Core(conn, opts, nil, at)
				if core != nil {
					core.Close()
				}
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != tc.want {
					t.Errorf("link.Core at %d = %v, want %s", at, err, tc.want)
				}
			}
			_, destErr := forgeapi.DestinationOf(conn, opts...)
			if fe, ok := errors.AsType[*forgeapi.Error](destErr); tc.destination && (!ok || fe.Code != tc.want) {
				t.Errorf("DestinationOf = %v, want %s", destErr, tc.want)
			}
			if got := web.arrivals(); len(got) != 0 {
				t.Errorf("arrivals = %+v, want none", got)
			}
		})
	}
}
