package creds_test

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// mintingFake is githubFake that also mints each installation's token for
// a whole grant: ghs_minted for installation 42, ghs_minted_<id> for another.
type mintingFake struct {
	*githubFake
	mints []string
	mu    sync.Mutex
}

func newMintingFake(t *testing.T) *mintingFake {
	t.Helper()
	g := newGitHubFake(t)
	f := &mintingFake{githubFake: g}
	repos := g.srv.Config.Handler
	g.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, isApp := strings.CutPrefix(r.URL.Path, "/api/v3/app/installations/")
		id, isMint := strings.CutSuffix(rest, "/access_tokens")
		if r.Method == http.MethodPost && isApp && isMint {
			f.mu.Lock()
			f.mints = append(f.mints, r.Header.Get("Authorization"))
			f.mu.Unlock()
			token := "ghs_minted"
			if id != "42" {
				token += "_" + id
			}
			w.Header().Set("X-GitHub-Request-Id", "1")
			answer(w, http.StatusCreated, `{"token":"`+token+`","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+
				`","repository_selection":"all"}`)
			return
		}
		repos.ServeHTTP(w, r)
	})
	return f
}

func (f *mintingFake) minted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mints...)
}

func appSource(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) *creds.AppSource {
	t.Helper()
	src, err := creds.NewAppSource(conn, appKey(t, "123456"), creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}, opts...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	return src
}

func TestAReadOnlyClientStillMints(t *testing.T) {
	t.Run("the source alone", func(t *testing.T) {
		f := newMintingFake(t)
		tok, err := appSource(t, f.conn(), quiet(forgeapi.WithMutations(false))...).Token(t.Context())
		if err != nil || tok != "ghs_minted" || len(f.minted()) != 1 {
			t.Errorf("Token = %q, %v after %d mint(s), want the minted token after one", tok, err, len(f.minted()))
		}
	})
	t.Run("through a client", func(t *testing.T) {
		f := newMintingFake(t)
		var mu sync.Mutex
		var writes []bool
		hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
			mu.Lock()
			writes = append(writes, a.Write)
			mu.Unlock()
			return nil
		}})
		conn := f.conn()
		conn.Credential = appSource(t, f.conn(), quiet(forgeapi.WithMutations(false), hook)...)
		c, err := forgeapi.Open(t.Context(), conn, quiet(forgeapi.WithMutations(false))...)
		if err != nil {
			t.Fatalf("Setup: Open = %v", err)
		}
		t.Cleanup(c.Close)
		if err := readRepo(t, c); err != nil {
			t.Fatalf("ReadRepo = %v, want the repository", err)
		}
		if got := f.reads(); len(got) != 1 || got[0] != "Bearer ghs_minted" {
			t.Errorf("the repository read carried %v, want the minted token", got)
		}
		mints := f.minted()
		if len(mints) != 1 || issuerOf(t, mints[0]) != "123456" {
			t.Errorf("the mints carried %v, want one App JWT of issuer 123456", mints)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(writes) != 1 || writes[0] {
			t.Errorf("the source's hook saw attempts with Write %v, want one mint that is not a write", writes)
		}
	})
}

func TestNewAppSourceRefusals(t *testing.T) {
	plain, plainSent := counting(t, false)
	tlsSrv, tlsSent := counting(t, true)
	https := tlsSrv.URL
	github := forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitHub}
	key := appKey(t, "123456")
	full := creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}
	many := make([]string, 501)
	for i := range many {
		many[i] = "repo" + strconv.Itoa(i)
	}
	with := func(edit func(*forgeapi.Connection)) forgeapi.Connection {
		c := github
		edit(&c)
		return c
	}
	cases := map[string]struct {
		key  *creds.AppKey
		conn forgeapi.Connection
		cfg  creds.AppSourceConfig
		code string
	}{
		"a_nil_key":            {nil, github, full, forgeapi.CodeAppKeyInvalid},
		"a_zero_key":           {&creds.AppKey{}, github, full, forgeapi.CodeAppKeyInvalid},
		"a_credential":         {key, with(func(c *forgeapi.Connection) { c.Credential = noToken{} }), full, forgeapi.CodeConnectionInvalid},
		"anonymous":            {key, with(func(c *forgeapi.Connection) { c.Anonymous = true }), full, forgeapi.CodeConnectionInvalid},
		"gitlab":               {key, with(func(c *forgeapi.Connection) { c.Family = forgeapi.FamilyGitLab }), full, forgeapi.CodeConnectionInvalid},
		"a_plaintext_web_base": {key, forgeapi.Connection{WebBaseURL: plain.URL, Family: forgeapi.FamilyGitHub}, full, forgeapi.CodePlaintextRefused},
		"a_plaintext_api_base": {key, with(func(c *forgeapi.Connection) { c.APIBaseURL = plain.URL + "/api/v3" }), full, forgeapi.CodePlaintextRefused},
		"no_installation":      {key, github, creds.AppSourceConfig{Grant: creds.FullGrant()}, forgeapi.CodeAppGrantInvalid},
		"a_zero_grant":         {key, github, creds.AppSourceConfig{Installation: creds.InstallationByID(42)}, forgeapi.CodeAppGrantInvalid},
		"501_repositories": {key, github, creds.AppSourceConfig{
			Installation: creds.InstallationByID(42),
			Grant:        creds.AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: many},
		}, forgeapi.CodeAppGrantInvalid},
		"a_bad_permission_level": {key, github, creds.AppSourceConfig{
			Installation: creds.InstallationByID(42),
			Grant:        creds.AppGrant{Permissions: map[string]string{"contents": "own"}},
		}, forgeapi.CodeAppGrantInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			src, err := creds.NewAppSource(tc.conn, tc.key, tc.cfg, quiet(forgeapi.WithPlaintextHTTP(true))...)
			if src != nil {
				t.Errorf("NewAppSource answered a source beside its refusal")
			}
			if got := codeOf(err); got != tc.code {
				t.Errorf("NewAppSource = %v, want %q", err, tc.code)
			}
		})
	}
	if n, m := plainSent.Load(), tlsSent.Load(); n != 0 || m != 0 {
		t.Errorf("the servers saw %d and %d request(s), want none", n, m)
	}
}

func TestAnAppSourceIsBoundToItsDestination(t *testing.T) {
	f := newMintingFake(t)
	src := appSource(t, f.conn(), quiet()...)
	want, err := forgeapi.DestinationOf(f.conn(), quiet()...)
	if err != nil {
		t.Fatalf("Setup: DestinationOf = %v", err)
	}
	if src.Destination() != want || src.Kind() != forgeapi.CredKindAppInstallation {
		t.Errorf("Destination, Kind = %v, %v, want DestinationOf the connection and app_installation", src.Destination(), src.Kind())
	}
	other := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	conn := f.conn()
	conn.APIBaseURL = ""
	conn.WebBaseURL = other.URL
	conn.CABytes = append(conn.CABytes, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.Certificate().Raw})...)
	conn.Credential = src
	if _, err := forgeapi.Open(t.Context(), conn, quiet()...); codeOf(err) != forgeapi.CodeConnectionInvalid || len(f.minted()) != 0 {
		t.Errorf("Open of another instance on the source = %v after %d mint(s), want CodeConnectionInvalid and none", err, len(f.minted()))
	}
}
