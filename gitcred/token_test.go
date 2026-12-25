package gitcred_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/masked"
)

// The connections the token rows serve.
var (
	labConn = forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example"}
	hubConn = forgeapi.Connection{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com"}
)

// storedSource is a creds source over a static record for conn carrying
// token: its acquisitions are creds' own, minted for conn's destination.
func storedSource(t *testing.T, conn forgeapi.Connection, token string) *creds.StoredSource {
	t.Helper()
	s := newStore(t)
	rec := credtest.Record(t, conn.Family, conn, forgeapi.CredKindStatic)
	rec.Token = masked.NewSecret(token)
	made := credtest.Seed(t, s.w, "k", rec)
	src, err := creds.NewStoredSource(conn, s.w, "k", made.Binding)
	if err != nil {
		t.Fatalf("Setup: NewStoredSource = %v", err)
	}
	return src
}

func tokenHelper(t *testing.T, conn forgeapi.Connection, src forgeapi.Acquirer, c *tally) *gitcred.Helper {
	t.Helper()
	h, err := gitcred.NewTokenHelper(conn, src, forgeapi.WithCounters(c.counters()), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: NewTokenHelper = %v", err)
	}
	return h
}

// acquireOnly hides every method of its source but Acquire, as a consumer's
// own wrapper may: no kind, no bound destination.
type acquireOnly struct {
	src forgeapi.Acquirer
	n   *atomic.Int32
}

func (a acquireOnly) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	if a.n != nil {
		a.n.Add(1)
	}
	return a.src.Acquire(ctx)
}

// foreign is an Acquisition package creds did not build.
type foreign struct{ facts forgeapi.SourceFacts }

func (foreign) Token() masked.Secret                                    { return masked.NewSecret("forged") }
func (f foreign) Facts() forgeapi.SourceFacts                           { return f.facts }
func (f foreign) Acquire(context.Context) (forgeapi.Acquisition, error) { return f, nil }

// failing is a source whose every acquisition fails with a message that
// must not reach git's diagnostic stream.
type failingSource struct{}

const failText = "upstream said: secret-detail-4471"

func (failingSource) Acquire(context.Context) (forgeapi.Acquisition, error) {
	return nil, errors.New(failText)
}

// jwtKind is a source reporting an App JWT, which must not be acquired.
type jwtKind struct{ t *testing.T }

func (j jwtKind) Acquire(context.Context) (forgeapi.Acquisition, error) {
	j.t.Error("NewTokenHelper acquired from the source")
	return nil, nil
}
func (jwtKind) Token(context.Context) (string, error) { return "", nil }
func (jwtKind) Kind() forgeapi.CredKind               { return forgeapi.CredKindAppJWT }
func (jwtKind) State() forgeapi.CredState             { return forgeapi.CredValid }

func TestATokenHelperAnswersItsConnectionsRemotes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		conn     forgeapi.Connection
		host     string
		username string
	}{
		{labConn, "forge.example", "oauth2"},
		{hubConn, "github.com", "x-access-token"},
	} {
		t.Run(tc.conn.Family.String(), func(t *testing.T) {
			t.Parallel()
			got := get(t, tokenHelper(t, tc.conn, storedSource(t, tc.conn, "tok-1"), &tally{}), tc.host, "group/repo.git")
			checkServed(t, got, "tok-1")
			if got.attrs["username"] != tc.username {
				t.Errorf("username = %q, want %q", got.attrs["username"], tc.username)
			}
		})
	}
}

func TestATokenHelperOwnsOnlyItsBase(t *testing.T) {
	t.Parallel()
	conn := forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example/gitlab"}
	src := storedSource(t, conn, "lab-tok")
	checkServed(t, get(t, tokenHelper(t, conn, src, &tally{}), "forge.example", "gitlab/group/repo.git"), "lab-tok")
	for _, tc := range []struct{ host, path, reason string }{
		{"forge.example", "other/repo.git", "unowned_origin"},
		{"other.example", "gitlab/group/repo.git", "unowned_origin"},
		{"forge.example:8443", "gitlab/group/repo.git", "unowned_origin"},
		{"forge.example", "-", "path_required"},
	} {
		c := &tally{}
		checkDeclined(t, get(t, tokenHelper(t, conn, src, c), tc.host, tc.path), c, tc.reason)
	}
}

func TestNewTokenHelperRefusesWhatItCannotServe(t *testing.T) {
	t.Parallel()
	src := storedSource(t, labConn, "tok")
	var typedNil *creds.StoredSource
	other := labConn
	other.Proxy = "http://proxy.example:3128"
	for _, tc := range []struct {
		name string
		conn forgeapi.Connection
		src  forgeapi.Acquirer
		code string
	}{
		{"a nil source", labConn, nil, forgeapi.CodeRequestInvalid},
		{"a typed nil source", labConn, typedNil, forgeapi.CodeRequestInvalid},
		{"an App JWT source", hubConn, jwtKind{t}, forgeapi.CodeRequestInvalid},
		{"an anonymous connection", forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example", Anonymous: true}, src, forgeapi.CodeConnectionInvalid},
		{"an unpinned family", forgeapi.Connection{WebBaseURL: "https://forge.example"}, src, forgeapi.CodeConnectionInvalid},
		{"Gitea", forgeapi.Connection{Family: forgeapi.FamilyGitea, WebBaseURL: "https://forge.example"}, src, forgeapi.CodeConnectionInvalid},
		{"a base git cannot match", forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example/git%2Flab"}, acquireOnly{src: src}, forgeapi.CodeConnectionInvalid},
		{"a base with a query", forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example/?a=b"}, acquireOnly{src: src}, forgeapi.CodeConnectionInvalid},
		{"a source bound elsewhere", other, src, forgeapi.CodeConnectionInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, err := gitcred.NewTokenHelper(tc.conn, tc.src)
			if h != nil {
				t.Errorf("NewTokenHelper answered a helper beside %v", err)
			}
			checkCode(t, err, tc.code, "NewTokenHelper")
		})
	}
}

func TestNewTokenHelperAcquiresNothingToDecide(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	if _, err := gitcred.NewTokenHelper(labConn, acquireOnly{src: storedSource(t, labConn, "tok"), n: &n}); err != nil {
		t.Fatalf("NewTokenHelper = %v", err)
	}
	if got := n.Load(); got != 0 {
		t.Errorf("NewTokenHelper acquired %d times, want none", got)
	}
}

// appJWTSource is a creds App JWT source for github.com.
func appJWTSource(t *testing.T) *creds.AppJWTSource {
	t.Helper()
	signer, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	key, err := creds.NewAppKey("12345", signer)
	if err != nil {
		t.Fatalf("Setup: NewAppKey = %v", err)
	}
	src, err := creds.NewAppJWTSource(hubConn, key)
	if err != nil {
		t.Fatalf("Setup: NewAppJWTSource = %v", err)
	}
	return src
}

// TestATokenHelperHandsGitOnlyACredsTokenForItsDestination holds each
// acquisition the helper must not hand git to a decline with quit=1: one
// package creds did not build, a GitHub App's own JWT behind a wrapper that
// hides its kind, one minted for another destination, and a source that
// fails, whose error stays out of the diagnostic line.
func TestATokenHelperHandsGitOnlyACredsTokenForItsDestination(t *testing.T) {
	t.Parallel()
	d, err := forgeapi.DestinationOf(labConn)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	sum := d.Digest()
	other := labConn
	other.Proxy = "http://proxy.example:3128"
	for _, tc := range []struct {
		name   string
		conn   forgeapi.Connection
		host   string
		src    forgeapi.Acquirer
		reason string
	}{
		{"a foreign acquisition", labConn, "forge.example", foreign{forgeapi.SourceFacts{Destination: string(sum[:])}}, "reconnect_required"},
		{"an App JWT", hubConn, "github.com", acquireOnly{src: appJWTSource(t)}, "app_jwt"},
		{"another destination", labConn, "forge.example", acquireOnly{src: storedSource(t, other, "elsewhere")}, "other_destination"},
		{"a failed source", labConn, "forge.example", failingSource{}, "source_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := &tally{}
			got := get(t, tokenHelper(t, tc.conn, tc.src, c), tc.host, "group/repo.git")
			checkDeclined(t, got, c, tc.reason)
			if strings.Contains(got.diag, failText) {
				t.Errorf("the diagnostic line carries the source's error: %q", got.diag)
			}
		})
	}
}

func TestATokenHelpersEraseAcquiresNothing(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	c := &tally{}
	h := tokenHelper(t, labConn, acquireOnly{src: storedSource(t, labConn, "tok"), n: &n}, c)
	for _, host := range []string{"forge.example", "other.example"} {
		if got := serve(t, h, "erase", block("protocol=https", "host="+host, "path=group/repo.git")); got.err != nil || len(got.lines) != 0 {
			t.Errorf("erase for %s = %v, %q, want nothing written", host, got.err, got.lines)
		}
	}
	if got := c.erased(); len(got) != 1 || got[0] != forgeapi.FamilyGitLab.String() {
		t.Errorf("HelperErase reported %v, want the owned remote's family once", got)
	}
	if got := n.Load(); got != 0 {
		t.Errorf("erase acquired %d times, want none", got)
	}
}

// cancelling cancels its context from inside Acquire, as a git that went
// away while the source worked.
type cancelling struct{ cancel context.CancelFunc }

func (c cancelling) Acquire(context.Context) (forgeapi.Acquisition, error) {
	c.cancel()
	return nil, context.Canceled
}

func TestATokenGetWhoseContextEndsFails(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := tokenHelper(t, labConn, cancelling{cancel}, &tally{})
	var out, diag strings.Builder
	err := h.Serve(ctx, "get", strings.NewReader(block("protocol=https", "host=forge.example", "path=r.git")), &out, &diag)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Errorf("Serve = %v, wrote %q, want context.Canceled and nothing written", err, out.String())
	}
}
