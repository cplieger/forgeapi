package transport

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

func credentiallessOptions() *Options {
	opts := testOptions()
	opts.Credentialless = true
	return opts
}

func withoutCredential(s *Settings) { s.Credential = nil }

func TestACredentiallessConnectionSendsOnlyNoCredentialRequests(t *testing.T) {
	var arrived atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, credentiallessOptions(), withoutCredential)

	resp, err := c.Do(Call(t.Context(), "Refresh"), formRequest(url.Values{"grant_type": {"refresh_token"}}))
	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("a NoCredential form = %v, %v, want a 200", resp, err)
	}
	read := &Request{Op: "Mint", Method: http.MethodGet, Path: "/app", Exchange: ExchangeMint, Replay: ReplayNone}
	_, err = c.Do(Call(t.Context(), "Mint"), read)
	if fe := failureOfErr(t, err); fe.Code != codes.RequestInvalid {
		t.Errorf("a request carrying the credential = %s, want %s", fe.Code, codes.RequestInvalid)
	}
	if got := arrived.Load(); got != 1 {
		t.Errorf("%d requests arrived, want the form's one", got)
	}
}

func TestACredentiallessConnectionRefusesACredentialOrAnonymous(t *testing.T) {
	for name, edit := range map[string]option{
		"a credential": func(*Settings) {},
		"anonymous":    func(s *Settings) { s.Credential, s.Anonymous = nil, true },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Open(&Config{WebBaseURL: "http://127.0.0.1:1"}, settingsFor(loopbackOptions(edit)...), credentiallessOptions())
			if fe := failureOfErr(t, err); fe.Code != codes.ConnectionInvalid {
				t.Errorf("Open = %s, want %s", fe.Code, codes.ConnectionInvalid)
			}
		})
	}
}
