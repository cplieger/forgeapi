//go:build !windows

package gitcred_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/masked"
)

// tally records what the helper's two counters report.
type tally struct {
	declines []string
	erases   []string
	mu       sync.Mutex
}

func (c *tally) counters() forgeapi.Counters {
	return forgeapi.Counters{
		HelperDecline: func(reason string) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.declines = append(c.declines, reason)
		},
		HelperErase: func(family forgeapi.Family) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.erases = append(c.erases, family.String())
		},
	}
}

func (c *tally) declined() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.declines)
}

func (c *tally) erased() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.erases)
}

// logs is a log sink a test reads back.
type logs struct {
	buf bytes.Buffer
	mu  sync.Mutex
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// store is a writer over a fresh private directory and the key file it
// holds, so a reader opened on the same directory reads what it commits.
type store struct {
	w       *creds.FileStore
	dir     string
	keyPath string
}

func newStore(t testing.TB) *store {
	t.Helper()
	keyPath, sealer := credtest.KeyFile(t)
	s := &store{dir: filepath.Join(t.TempDir(), "credentials"), keyPath: keyPath}
	w, err := creds.OpenFileStore(s.dir, creds.WithSealer(sealer), creds.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	s.w = w
	return s
}

// record is a static GitLab token at base, its destination digest the one
// a source for https://forge.example would compare: the helper reads only
// the web base.
func record(t testing.TB, base, token string) creds.Record {
	t.Helper()
	conn := forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example"}
	rec := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindStatic)
	rec.WebBaseURL, rec.Token = base, masked.NewSecret(token)
	return rec
}

// save stores a record at base carrying token under key, edited by edits.
func (s *store) save(t testing.TB, key, base, token string, edits ...func(*creds.Record)) creds.Record {
	t.Helper()
	rec := record(t, base, token)
	for _, edit := range edits {
		edit(&rec)
	}
	return credtest.Seed(t, s.w, key, rec)
}

// helper opens a reader on s's directory and the helper over it, counting
// into c and logging into l.
func (s *store) helper(t testing.TB, c *tally, l *logs) *gitcred.Helper {
	t.Helper()
	r, err := creds.OpenFileStoreReadOnly(s.dir, credtest.Opener(t, s.keyPath))
	if err != nil {
		t.Fatalf("Setup: OpenFileStoreReadOnly = %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	var sink *logs
	if sink = l; sink == nil {
		sink = &logs{}
	}
	return gitcred.New(r, forgeapi.WithCounters(c.counters()), forgeapi.WithLogger(slog.New(slog.NewTextHandler(sink, nil))))
}

// block is the attribute block git writes, one line per attribute.
func block(lines ...string) string { return strings.Join(lines, "\n") + "\n\n" }

// served is one invocation's outcome: the lines the helper wrote back, in
// order, the diagnostic stream, and the error Serve returned.
type served struct {
	err   error
	attrs map[string]string
	lines []string
	diag  string
}

func serve(t *testing.T, h *gitcred.Helper, action, in string) served {
	t.Helper()
	return serveFrom(t, h, action, strings.NewReader(in))
}

func serveFrom(t *testing.T, h *gitcred.Helper, action string, in io.Reader) served {
	t.Helper()
	var out, diag bytes.Buffer
	err := h.Serve(t.Context(), action, in, &out, &diag)
	got := served{err: err, attrs: map[string]string{}, diag: diag.String()}
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		got.lines = append(got.lines, scanner.Text())
		if key, value, ok := strings.Cut(scanner.Text(), "="); ok {
			got.attrs[key] = value
		}
	}
	return got
}

// get serves one get for host and, where path is not "-", path.
func get(t *testing.T, h *gitcred.Helper, host, path string) served {
	t.Helper()
	lines := []string{"protocol=https", "host=" + host}
	if path != "-" {
		lines = append(lines, "path="+path)
	}
	return serve(t, h, "get", block(lines...))
}

// checkServed holds a get to one answered token.
func checkServed(t *testing.T, got served, token string) {
	t.Helper()
	if got.err != nil || got.attrs["password"] != token || got.attrs["quit"] != "" || got.diag != "" {
		t.Errorf("get = %v, %q, diag %q, want password %q and nothing else", got.err, got.lines, got.diag, token)
	}
}

// checkDeclined holds a get to a decline: no password, the reason counted
// once, quit=1 where the helper owns the remote, and one diagnostic line
// unless no record owns it.
func checkDeclined(t *testing.T, got served, c *tally, reason string) {
	t.Helper()
	if pw, ok := got.attrs["password"]; ok {
		t.Errorf("get answered password=%q, want a decline for %s", pw, reason)
	}
	if got.err != nil {
		t.Errorf("Serve(get) declining for %s = %v, want nil: a decline is not an error", reason, got.err)
	}
	if d := c.declined(); !slices.Equal(d, []string{reason}) {
		t.Errorf("HelperDecline reported %v, want [%s]", d, reason)
	}
	owned := reason != "unowned_origin" && reason != "input_invalid"
	if want := map[bool][]string{true: {"quit=1"}, false: nil}[owned]; !slices.Equal(got.lines, want) {
		t.Errorf("get for %s wrote %q, want %q", reason, got.lines, want)
	}
	lines := strings.Count(got.diag, "\n")
	switch {
	case reason == "unowned_origin" && got.diag != "":
		t.Errorf("the diagnostic stream carried %q, want nothing for a remote another helper may own", got.diag)
	case reason != "unowned_origin" && (lines != 1 || !strings.HasSuffix(got.diag, "\n")):
		t.Errorf("the diagnostic stream carried %q, want one line naming why", got.diag)
	}
}

func TestAnOwnedRemoteIsAnsweredWithTheFamilysUsername(t *testing.T) {
	for _, tc := range []struct {
		username string
		family   forgeapi.Family
	}{
		{family: forgeapi.FamilyGitHub, username: "x-access-token"},
		{family: forgeapi.FamilyGitLab, username: "oauth2"},
		{family: forgeapi.FamilyGitea, username: "person"},
	} {
		t.Run(tc.family.String(), func(t *testing.T) {
			s := newStore(t)
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Family = tc.family })
			got := get(t, s.helper(t, &tally{}, nil), "forge.example", "group/repo.git")
			if want := []string{"username=" + tc.username, "password=token-1"}; got.err != nil || !slices.Equal(got.lines, want) || got.diag != "" {
				t.Errorf("get = %v, %q, diag %q, want %q", got.err, got.lines, got.diag, want)
			}
		})
	}
}

func TestTheOriginIsMatchedBySchemeHostAndEffectivePort(t *testing.T) {
	for _, tc := range []struct {
		name, base, protocol, host string
		owned                      bool
	}{
		{name: "host case", base: "https://forge.example", protocol: "https", host: "FORGE.Example", owned: true},
		{name: "default port spelled", base: "https://forge.example", protocol: "https", host: "forge.example:443", owned: true},
		{name: "port on both", base: "https://forge.example:8443", protocol: "https", host: "forge.example:8443", owned: true},
		{name: "port with a leading zero", base: "https://forge.example:8443", protocol: "https", host: "forge.example:08443", owned: true},
		{name: "an IPv6 literal", base: "https://[2001:db8::1]", protocol: "https", host: "[2001:db8:0::1]", owned: true},
		{name: "an IPv6 literal and port", base: "https://[2001:db8::1]:8443", protocol: "https", host: "[2001:db8::1]:8443", owned: true},
		{name: "port on the record only", base: "https://forge.example:8443", protocol: "https", host: "forge.example"},
		{name: "port on the remote only", base: "https://forge.example", protocol: "https", host: "forge.example:8443"},
		{name: "plain http against https", base: "https://forge.example", protocol: "http", host: "forge.example"},
		{name: "plain http on https's port", base: "https://forge.example:8443", protocol: "http", host: "forge.example:8443"},
		{name: "other host", base: "https://forge.example", protocol: "https", host: "other.example"},
		{name: "subdomain", base: "https://forge.example", protocol: "https", host: "git.forge.example"},
		{name: "plain http against http", base: "http://forge.example", protocol: "http", host: "forge.example", owned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			s.save(t, "k", tc.base, "token-1")
			c := &tally{}
			got := serve(t, s.helper(t, c, nil), "get", block("protocol="+tc.protocol, "host="+tc.host, "path=group/repo.git"))
			if tc.owned {
				checkServed(t, got, "token-1")
				return
			}
			checkDeclined(t, got, c, "unowned_origin")
		})
	}
}

// A record whose base host is outside ASCII names no origin: Go's Unicode
// lowercasing reads U+0130 as "i" and U+212A as "k", so a folded homograph
// base would hand its token to the real forge's remotes.
func TestARecordWithANonASCIIHostOwnsNoOrigin(t *testing.T) {
	for name, tc := range map[string]struct{ base, host string }{
		"dotted capital I": {base: "https://g\u0130thub.com", host: "github.com"},
		"Kelvin sign":      {base: "https://bitbuc\u212Aet.org", host: "bitbucket.org"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			s.save(t, "k", tc.base, "token-1")
			c := &tally{}
			got := serve(t, s.helper(t, c, nil), "get", block("protocol=https", "host="+tc.host, "path=owner/repo.git"))
			checkDeclined(t, got, c, "unowned_origin")
		})
	}
}

func TestARefusedInputDeclinesBeforeAnyRecordIsRead(t *testing.T) {
	cases := map[string][]string{
		// As git writes them after decoding a remote.
		"decoded %2F.. path":    {"protocol=https", "host=forge.example", "path=gitlab/../other/repo.git"},
		"decoded %2e%2e path":   {"protocol=https", "host=forge.example", "path=gitlab/../other"},
		"decoded %5C path":      {"protocol=https", "host=forge.example", "path=gitlab\\x"},
		"decoded %252F path":    {"protocol=https", "host=forge.example", "path=gitlab%2F/x"},
		"decoded %2F host":      {"protocol=https", "host=a.example/b", "path=x"},
		"raw %2F host":          {"protocol=https", "host=a.example%2Fb"},
		"userinfo host":         {"protocol=https", "host=user@a.example"},
		"port 0":                {"protocol=https", "host=a.example:0"},
		"port 65536":            {"protocol=https", "host=a.example:65536"},
		"empty port":            {"protocol=https", "host=a.example:"},
		"backslash host":        {"protocol=https", "host=a.example\\b"},
		"space host":            {"protocol=https", "host=a .example"},
		"unbracketed IPv6":      {"protocol=https", "host=2001:db8::1"},
		"IPv6 with a zone":      {"protocol=https", "host=[fe80::1%eth0]"},
		"IPv4 in brackets":      {"protocol=https", "host=[192.0.2.1]"},
		"raw escaped path":      {"protocol=https", "host=forge.example", "path=gitlab%2F..%2Fother/repo.git"},
		"raw escaped dots":      {"protocol=https", "host=forge.example", "path=gitlab/%2e%2e/other"},
		"dot dot path":          {"protocol=https", "host=forge.example", "path=gitlab/../other"},
		"dot path":              {"protocol=https", "host=forge.example", "path=gitlab/./x"},
		"empty segment":         {"protocol=https", "host=forge.example", "path=gitlab//x"},
		"leading slash":         {"protocol=https", "host=forge.example", "path=/gitlab/x"},
		"control in path":       {"protocol=https", "host=forge.example", "path=gitlab/\x01x"},
		"upper case protocol":   {"protocol=HTTPS", "host=forge.example"},
		"another protocol":      {"protocol=ssh", "host=forge.example"},
		"no protocol":           {"host=forge.example"},
		"no host":               {"protocol=https"},
		"a url line alone":      {"url=https://forge.example/gitlab/x.git"},
		"empty host":            {"protocol=https", "host="},
		"a NUL in the host":     {"protocol=https", "host=forge.example\x00"},
		"a DEL in the path":     {"protocol=https", "host=forge.example", "path=x\x7f"},
		"a percent in the host": {"protocol=https", "host=forge%2eexample"},
	}
	for name, lines := range cases {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			s.save(t, "root", "https://forge.example", "root-token")
			s.save(t, "lab", "https://forge.example/gitlab", "lab-token")
			s.save(t, "a", "https://a.example", "a-token")
			c, l := &tally{}, &logs{}
			h := s.helper(t, c, l)
			if err := os.WriteFile(filepath.Join(s.dir, "credentials.sealed.json"), []byte("{not a store"), 0o600); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			got := serve(t, h, "get", block(lines...))
			checkDeclined(t, got, c, "input_invalid")
			if !strings.Contains(l.String(), "forgeapi git credential input refused") || !strings.Contains(l.String(), "attribute=") {
				t.Errorf("the log = %q, want the refusal naming the attribute", l.String())
			}
			for _, line := range lines {
				_, value, _ := strings.Cut(line, "=")
				if len(value) >= 6 && value != "https" && strings.Contains(l.String(), value) {
					t.Errorf("the log = %q, want no attribute's value", l.String())
				}
			}
		})
	}
}

func TestAPathScopedBaseOwnsOnlyItsPaths(t *testing.T) {
	s := newStore(t)
	s.save(t, "lab", "https://forge.example/gitlab", "lab-token")
	for path, reason := range map[string]string{
		"gitlab/group/repo.git": "",
		"gitlab":                "",
		"gitlab/":               "",
		"other/repo.git":        "unowned_origin",
		"gitlabx/repo.git":      "unowned_origin",
		"GitLab/repo.git":       "unowned_origin",
		"":                      "unowned_origin",
		"-":                     "path_required",
	} {
		t.Run("path "+path, func(t *testing.T) {
			c := &tally{}
			got := get(t, s.helper(t, c, nil), "forge.example", path)
			if reason == "" {
				checkServed(t, got, "lab-token")
				return
			}
			checkDeclined(t, got, c, reason)
		})
	}
	t.Run("a root base with and without a path", func(t *testing.T) {
		root := newStore(t)
		root.save(t, "root", "https://forge.example", "root-token")
		for _, path := range []string{"gitlab/group/repo.git", "-", ""} {
			checkServed(t, get(t, root.helper(t, &tally{}, nil), "forge.example", path), "root-token")
		}
	})
}

func TestAnEscapedBaseServesNoRemote(t *testing.T) {
	paths := []string{"git/lab/x.git", "git%2Flab/x.git", "git", "a b/x.git", "a%20b/x.git", "git/../x/y.git", "x/y.git", "-"}
	for _, base := range []string{
		"https://forge.example/git%2Flab",
		"https://forge.example/git%2flab",
		"https://forge.example/git%252Flab",
		"https://forge.example/a%20b",
		"https://forge.example/git/%2e%2e/x",
		"https://forge.example/git/../x",
		"https://forge.example/git//x",
	} {
		t.Run(base, func(t *testing.T) {
			s := newStore(t)
			s.save(t, "escaped", base, "escaped-token")
			for _, path := range paths {
				if got := get(t, s.helper(t, &tally{}, nil), "forge.example", path); got.attrs["password"] != "" {
					t.Errorf("get for path %q = %q, want no password from %s", path, got.lines, base)
				}
			}
			s.save(t, "root", "https://forge.example", "root-token")
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "git/lab/x.git"), "root-token")
			c := &tally{}
			checkDeclined(t, get(t, s.helper(t, c, nil), "forge.example", "-"), c, "path_required")
		})
	}
}

// orders builds the same records twice, each key sorting first in turn.
func orders(t *testing.T, bases map[string]string, run func(t *testing.T, s *store)) {
	t.Helper()
	for _, prefixes := range [][2]string{{"a-", "b-"}, {"b-", "a-"}} {
		t.Run(prefixes[0]+"first", func(t *testing.T) {
			s := newStore(t)
			i := 0
			for _, name := range slices.Sorted(func(yield func(string) bool) {
				for k := range bases {
					if !yield(k) {
						return
					}
				}
			}) {
				s.save(t, prefixes[i%2]+name, bases[name], name+"-token")
				i++
			}
			run(t, s)
		})
	}
}

func TestTheLongestBaseOwnsInEitherKeyOrder(t *testing.T) {
	t.Run("a root and a path", func(t *testing.T) {
		orders(t, map[string]string{"root": "https://forge.example", "lab": "https://forge.example/gitlab"}, func(t *testing.T, s *store) {
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/group/repo.git"), "lab-token")
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "other/repo.git"), "root-token")
			c := &tally{}
			checkDeclined(t, get(t, s.helper(t, c, nil), "forge.example", "-"), c, "path_required")
		})
	})
	t.Run("nested bases", func(t *testing.T) {
		orders(t, map[string]string{"lab": "https://forge.example/gitlab", "sub": "https://forge.example/gitlab/sub"}, func(t *testing.T, s *store) {
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/sub/x.git"), "sub-token")
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/x.git"), "lab-token")
		})
	})
	t.Run("a spent longest base", func(t *testing.T) {
		s := newStore(t)
		s.save(t, "a-root", "https://forge.example", "root-token")
		s.save(t, "b-lab", "https://forge.example/gitlab", "lab-token", func(r *creds.Record) { r.Usability = creds.UsabilitySpent })
		c := &tally{}
		checkDeclined(t, get(t, s.helper(t, c, nil), "forge.example", "gitlab/x.git"), c, "spent")
	})
	t.Run("the whole snapshot decides", func(t *testing.T) {
		bases := map[string]string{"root": "https://forge.example", "lab": "https://forge.example/gitlab", "sub": "https://forge.example/gitlab/sub"}
		for _, keys := range [][3]string{{"a", "b", "c"}, {"a", "c", "b"}, {"b", "a", "c"}, {"b", "c", "a"}, {"c", "a", "b"}, {"c", "b", "a"}} {
			s := newStore(t)
			var sub creds.Record
			for i, name := range []string{"root", "lab", "sub"} {
				rec := s.save(t, keys[i], bases[name], name+"-token")
				if name == "sub" {
					sub = rec
				}
			}
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/sub/x.git"), "sub-token")
			if ok, err := s.w.Remove(keys[2], sub); err != nil || !ok {
				t.Fatalf("Setup: Remove = %v, %v", ok, err)
			}
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/sub/x.git"), "lab-token")
		}
	})
}

func TestEqualBasesAreAmbiguous(t *testing.T) {
	t.Run("two at one path", func(t *testing.T) {
		orders(t, map[string]string{"one": "https://forge.example/gitlab", "two": "https://forge.example/gitlab/"}, func(t *testing.T, s *store) {
			c, l := &tally{}, &logs{}
			checkDeclined(t, get(t, s.helper(t, c, l), "forge.example", "gitlab/x.git"), c, "ambiguous_owner")
			if !strings.Contains(l.String(), "instance=forge.example base_path=/gitlab") || strings.Contains(l.String(), "a-one") || strings.Contains(l.String(), "b-one") {
				t.Errorf("the log = %q, want the base and no key", l.String())
			}
		})
	})
	t.Run("two at the root", func(t *testing.T) {
		orders(t, map[string]string{"one": "https://forge.example", "two": "https://FORGE.example:443"}, func(t *testing.T, s *store) {
			for _, path := range []string{"x.git", "-"} {
				c := &tally{}
				checkDeclined(t, get(t, s.helper(t, c, nil), "forge.example", path), c, "ambiguous_owner")
			}
		})
	})
	t.Run("a longer base breaks the tie", func(t *testing.T) {
		orders(t, map[string]string{"one": "https://forge.example", "two": "https://forge.example", "lab": "https://forge.example/gitlab"}, func(t *testing.T, s *store) {
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/x.git"), "lab-token")
		})
	})
}

// rotating edits a record into a rotating GitHub grant.
func rotating(expiry, refreshExpiry time.Time) func(*creds.Record) {
	return func(r *creds.Record) {
		r.Family, r.Kind, r.Expiry, r.RefreshExpiry = forgeapi.FamilyGitHub, forgeapi.CredKindRotatingOAuth, expiry, refreshExpiry
		r.RefreshToken, r.ClientID, r.Issued = masked.NewSecret("refresh-1"), "client-1", expiry.Add(-8*time.Hour)
	}
}

func TestAnOwnedDeclineWritesQuit(t *testing.T) {
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for _, tc := range []struct {
		name, reason, path string
		setup              func(t *testing.T, s *store)
		// opened runs once the helper's reader is open.
		opened func(t *testing.T, s *store)
	}{
		{name: "an expired grant the writer can renew", reason: "expired", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", rotating(past, future))
		}},
		{name: "an expired grant whose refresh token lapsed", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", rotating(past, past))
		}},
		{name: "an expired static token", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Expiry = past })
		}},
		{name: "a record marked reconnect_required", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired })
		}},
		{name: "an App installation record", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "", func(r *creds.Record) {
				r.Family, r.Kind, r.Token = forgeapi.FamilyGitHub, forgeapi.CredKindAppInstallation, masked.Secret{}
			})
		}},
		{name: "an account holding a newline", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) {
				r.Family, r.Account = forgeapi.FamilyGitea, "person\nurl=https://other.example"
			})
		}},
		{name: "a spent record", reason: "spent", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Usability = creds.UsabilitySpent })
		}},
		{name: "a Gitea record with no account", reason: "no_account", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Family, r.Account = forgeapi.FamilyGitea, "" })
		}},
		{name: "two records at one base", reason: "ambiguous_owner", setup: func(t *testing.T, s *store) {
			s.save(t, "a", "https://forge.example", "token-1")
			s.save(t, "b", "https://forge.example", "token-2")
		}},
		{name: "no path beside a path-scoped base", reason: "path_required", path: "-", setup: func(t *testing.T, s *store) {
			s.save(t, "a", "https://forge.example", "token-1")
			s.save(t, "b", "https://forge.example/gitlab", "token-2")
		}},
		{name: "a file that does not decode", reason: "store_unreadable", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			if err := os.WriteFile(filepath.Join(s.dir, "credentials.sealed.json"), []byte("{not a store"), 0o600); err != nil {
				t.Fatalf("Setup: %v", err)
			}
		}},
		{name: "an unreadable store for a remote no record owns", reason: "store_unreadable", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://other.example", "token-1")
			if err := os.WriteFile(filepath.Join(s.dir, "credentials.sealed.json"), []byte("{not a store"), 0o600); err != nil {
				t.Fatalf("Setup: %v", err)
			}
		}},
		{name: "a directory others can read", reason: "store_unreadable", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
		}, opened: func(t *testing.T, s *store) {
			if err := os.Chmod(s.dir, 0o755); err != nil {
				t.Fatalf("Setup: %v", err)
			}
		}},
		{name: "a remote no record owns", reason: "unowned_origin", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://other.example", "token-1")
		}},
		{name: "a refused input", reason: "input_invalid", path: "a/../b", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			tc.setup(t, s)
			c, l := &tally{}, &logs{}
			h := s.helper(t, c, l)
			if tc.opened != nil {
				tc.opened(t, s)
			}
			path := tc.path
			if path == "" {
				path = "group/repo.git"
			}
			got := get(t, h, "forge.example", path)
			checkDeclined(t, got, c, tc.reason)
			if strings.Contains(got.diag, "token-1") {
				t.Errorf("the diagnostic line %q carries the token", got.diag)
			}
			if tc.reason != "unowned_origin" && !strings.Contains(l.String(), "level=WARN") {
				t.Errorf("the log = %q, want a Warn line", l.String())
			}
			if strings.Contains(l.String(), "token-1") {
				t.Errorf("the log = %q carries the token", l.String())
			}
		})
	}
}

func TestAnUnreadableStoreNamesItsDiagID(t *testing.T) {
	s := newStore(t)
	s.save(t, "k", "https://forge.example", "token-1")
	if err := os.WriteFile(filepath.Join(s.dir, "credentials.sealed.json"), []byte("{not a store"), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	l := &logs{}
	got := get(t, s.helper(t, &tally{}, l), "forge.example", "x.git")
	_, after, ok := strings.Cut(got.diag, "(diag_id ")
	id, _, _ := strings.Cut(after, ")")
	if !ok || id == "" || !strings.Contains(l.String(), "diag_id="+id) || !strings.Contains(l.String(), "code="+forgeapi.CodeStoreFailed) {
		t.Errorf("diag %q and log %q, want one DiagID in both and the store-failed code", got.diag, l.String())
	}
	if strings.Contains(l.String(), "decode") || strings.Contains(l.String(), s.dir) {
		t.Errorf("the log = %q, want the store's error dropped", l.String())
	}
}

func TestAnUnopenableRecordIsReconnectRequired(t *testing.T) {
	s := newStore(t)
	s.save(t, "k", "https://forge.example", "token-1")
	otherKey, _ := credtest.KeyFile(t)
	r, err := creds.OpenFileStoreReadOnly(s.dir, credtest.Opener(t, otherKey))
	if err != nil {
		t.Fatalf("Setup: OpenFileStoreReadOnly = %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	c := &tally{}
	got := get(t, gitcred.New(r, forgeapi.WithCounters(c.counters()), forgeapi.WithLogger(slog.New(slog.DiscardHandler))), "forge.example", "x.git")
	checkDeclined(t, got, c, "reconnect_required")
}

func TestAnAnswerCarriesItsExpiry(t *testing.T) {
	expiry := time.Now().Add(time.Hour).Truncate(time.Second)
	t.Run("an expiring grant", func(t *testing.T) {
		s := newStore(t)
		s.save(t, "k", "https://forge.example", "token-1", rotating(expiry, expiry.Add(time.Hour)))
		got := get(t, s.helper(t, &tally{}, nil), "forge.example", "x.git")
		want := []string{"username=x-access-token", "password=token-1", "password_expiry_utc=" + strconv.FormatInt(expiry.Unix(), 10)}
		if !slices.Equal(got.lines, want) {
			t.Errorf("get = %q, want %q", got.lines, want)
		}
	})
	t.Run("a token with no expiry", func(t *testing.T) {
		s := newStore(t)
		s.save(t, "k", "https://forge.example", "token-1")
		if got := get(t, s.helper(t, &tally{}, nil), "forge.example", "x.git"); len(got.lines) != 2 || got.attrs["password_expiry_utc"] != "" {
			t.Errorf("get = %q, want username and password alone", got.lines)
		}
	})
}

func TestEraseAndStoreWriteNothing(t *testing.T) {
	s := newStore(t)
	made := s.save(t, "k", "https://forge.example/gitlab", "token-1")
	before, err := os.ReadFile(filepath.Join(s.dir, "credentials.sealed.json"))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	c, l := &tally{}, &logs{}
	h := s.helper(t, c, l)
	in := block("protocol=https", "host=forge.example", "path=gitlab/x.git", "username=oauth2", "password=token-from-git")
	for _, action := range []string{"store", "erase", "capability", "an-action-git-may-add"} {
		if got := serve(t, h, action, in); got.err != nil || len(got.lines) != 0 || got.diag != "" {
			t.Errorf("%s = %v, %q, diag %q, want nothing written", action, got.err, got.lines, got.diag)
		}
	}
	for _, other := range []string{
		block("protocol=https", "host=forge.example", "path=other/x.git"),
		block("protocol=https", "host=forge.example"),
		block("protocol=https", "host=forge.example", "path=gitlab/../x"),
	} {
		serve(t, h, "erase", other)
	}
	if got := c.erased(); !slices.Equal(got, []string{"gitlab"}) {
		t.Errorf("HelperErase reported %v, want one erase of the owned remote", got)
	}
	if !strings.Contains(l.String(), "forgeapi git credential erase kept the connection") {
		t.Errorf("the log = %q, want the erase's Info line", l.String())
	}
	after, err := os.ReadFile(filepath.Join(s.dir, "credentials.sealed.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("the file changed under store and erase (%v)", err)
	}
	if e, err := s.w.Load("k"); err != nil || !e.Record.Equal(&made) {
		t.Errorf("Load = %+v, %v, want the record kept", e.Record, err)
	}
}

func TestServeRefusesAnOversizedBlockAndADoneContext(t *testing.T) {
	s := newStore(t)
	s.save(t, "k", "https://forge.example", "token-1")
	h := s.helper(t, &tally{}, nil)
	big := block("protocol=https", "host=forge.example", "wwwauth[]="+strings.Repeat("x", 64<<10))
	if got := serve(t, h, "get", big); got.err == nil || len(got.lines) != 0 {
		t.Errorf("an oversized block = %v, %q, want an error and nothing written", got.err, got.lines)
	}
	fits := "protocol=https\nhost=forge.example\nwwwauth[]="
	fits += strings.Repeat("x", 64<<10-len(fits)-1) + "\n"
	checkServed(t, serve(t, h, "get", fits), "token-1")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	if err := h.Serve(ctx, "get", strings.NewReader(block("protocol=https", "host=forge.example")), &out, &out); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Errorf("Serve under a done context = %v, %q, want context.Canceled and nothing written", err, out.String())
	}
}

func TestTheLastValueOfARepeatedAttributeDecides(t *testing.T) {
	s := newStore(t)
	s.save(t, "k", "https://forge.example", "token-1")
	h := s.helper(t, &tally{}, nil)
	checkServed(t, serve(t, h, "get", block("protocol=https", "host=other.example", "host=forge.example")), "token-1")
	c := &tally{}
	checkDeclined(t, serve(t, s.helper(t, c, nil), "get", block("protocol=https", "host=forge.example", "host=other.example")), c, "unowned_origin")
}

// failing is a writer that refuses every write.
type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestAnUnwritableAnswerIsAnError(t *testing.T) {
	s := newStore(t)
	s.save(t, "k", "https://forge.example", "token-1")
	s.save(t, "j", "https://forge.example/gitlab", "token-2", func(r *creds.Record) { r.Usability = creds.UsabilitySpent })
	h := s.helper(t, &tally{}, nil)
	served := block("protocol=https", "host=forge.example", "path=x.git")
	spent := block("protocol=https", "host=forge.example", "path=gitlab/x.git")
	var buf bytes.Buffer
	for name, err := range map[string]error{
		"an answer":          h.Serve(t.Context(), "get", strings.NewReader(served), failing{}, &buf),
		"a quit":             h.Serve(t.Context(), "get", strings.NewReader(spent), failing{}, &buf),
		"a diagnostic":       h.Serve(t.Context(), "get", strings.NewReader(spent), &buf, failing{}),
		"an unowned decline": h.Serve(t.Context(), "get", strings.NewReader(block("protocol=https", "host=no.example")), failing{}, failing{}),
	} {
		want := name != "an unowned decline"
		if (err != nil) != want {
			t.Errorf("Serve with %s unwritable = %v, want an error %v", name, err, want)
		}
	}
}

// gate reports on held at its first read, then waits for release and reads
// as empty: inside an io.MultiReader it holds the reader's consumer at that
// point of its input.
type gate struct{ held, release chan struct{} }

func newGate() gate { return gate{held: make(chan struct{}), release: make(chan struct{})} }

func (g gate) Read([]byte) (int, error) {
	close(g.held)
	<-g.release
	return 0, io.EOF
}

// heldAcross runs commit while the worker reading through g waits at g,
// then releases the worker and answers its result, joining it also where
// commit aborts.
func heldAcross[T any](t *testing.T, g gate, answer <-chan T, commit func()) (got T) {
	t.Helper()
	select {
	case <-g.held:
	case early := <-answer:
		t.Fatalf("the worker answered %v before it reached its gate", early)
	}
	defer func() {
		close(g.release)
		got = <-answer
	}()
	commit()
	return got
}

// getDuring serves a get for path on forge.example whose attribute block
// ends only once commit has returned: the get is in flight, its Snapshot
// not yet taken, while commit runs.
func getDuring(t *testing.T, h *gitcred.Helper, path string, commit func()) served {
	t.Helper()
	g, b := newGate(), block("protocol=https", "host=forge.example", "path="+path)
	answer := make(chan served, 1)
	go func() {
		answer <- serveFrom(t, h, "get", io.MultiReader(strings.NewReader(b[:len(b)-1]), g, strings.NewReader("\n")))
	}()
	return heldAcross(t, g, answer, commit)
}

// TestOneAnswerFromOneSnapshot moves key a between /gitlab and /other while
// gets for /gitlab run, each answering a's token where a is at /gitlab and
// the root's otherwise. Two gets wait in flight, before their Snapshot,
// while one commit lands, and answer exactly that state; then a writer
// commits 20 more times beside a get loop, and each answer is a state
// committed by its return and none older than the last before its call.
func TestOneAnswerFromOneSnapshot(t *testing.T) {
	const each, final = 20, 2 + 20
	s := newStore(t)
	cur := s.save(t, "a", "https://forge.example/gitlab", "a-lab-0")
	s.save(t, "b", "https://forge.example", "b-root")
	h := s.helper(t, &tally{}, nil)
	// states[n] puts a at /gitlab with token a-lab-n where n is even, at
	// /other otherwise; answers[n] is what a get for /gitlab answers there.
	states, answers := make([]creds.Record, final+1), make([]string, final+1)
	for n := range states {
		states[n], answers[n] = record(t, "https://forge.example/other", "a-other-"+strconv.Itoa(n)), "b-root"
		if n%2 == 0 {
			answers[n] = "a-lab-" + strconv.Itoa(n)
			states[n] = record(t, "https://forge.example/gitlab", answers[n])
		}
	}
	commit := func(n int64) bool {
		rec, ok, err := s.w.Replace("a", cur, states[n])
		if err != nil || !ok {
			t.Errorf("Replace to state %d = %v, %v", n, ok, err)
			return false
		}
		cur = rec
		return true
	}
	for n := int64(1); n <= 2; n++ {
		checkServed(t, getDuring(t, h, "gitlab/x.git", func() { commit(n) }), answers[n])
	}
	if t.Failed() {
		return
	}
	var commits atomic.Int64
	commits.Store(2)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for n := int64(3); n <= final; n++ {
			select {
			case <-stop:
				return
			default:
			}
			if !commit(n) {
				return
			}
			commits.Store(n)
		}
	}()
	defer func() { close(stop); <-done }()
	// read holds get i to the answer of a state from before, the count
	// sampled before the call, to one past the count sampled after it (a
	// commit is visible before its count moves), capped at the last; or to
	// before alone where exact.
	read := func(i int, before int64, exact bool) {
		got := get(t, h, "forge.example", "gitlab/x.git")
		last := min(commits.Load()+1, final)
		if exact {
			last = before
		}
		if got.err != nil || !slices.Contains(answers[before:last+1], got.attrs["password"]) {
			t.Fatalf("get %d = %v, %q, diag %q, want the answer of a state from %d to %d", i, got.err, got.lines, got.diag, before, last)
		}
	}
	for reads := 0; ; reads++ {
		select {
		case <-done:
			if reads >= each {
				read(reads, commits.Load(), true)
				return
			}
		default:
		}
		read(reads, commits.Load(), false)
	}
}

// TestARefreshingRecordIsNoCredential holds the writer's refresh inside its
// exchange: while the record is claimed the helper declines it, and once
// the successor is stored it answers the successor. The helper itself
// sends nothing to the issuer.
func TestARefreshingRecordIsNoCredential(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	refreshes := 0
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			t.Errorf("the issuer got %s %s, want only the writer's refresh", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		refreshes++
		mu.Unlock()
		once.Do(func() { close(entered) })
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":28800,"token_type":"Bearer"}`)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	conn := forgeapi.Connection{
		WebBaseURL: srv.URL, Family: forgeapi.FamilyGitLab,
		CABytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}),
	}
	opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	s := newStore(t)
	rec := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindRotatingOAuth, opts...)
	rec.Issued, rec.Expiry = time.Now().Add(-10*time.Hour), time.Now().Add(time.Minute)
	made := credtest.Seed(t, s.w, "k", rec)
	src, err := creds.NewStoredSource(conn, s.w, "k", made.Binding, opts...)
	if err != nil {
		t.Fatalf("Setup: NewStoredSource = %v", err)
	}
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	renewed := make(chan error, 1)
	go func() {
		_, err := src.Token(context.WithoutCancel(t.Context()))
		renewed <- err
	}()
	<-entered
	c := &tally{}
	checkDeclined(t, get(t, s.helper(t, c, nil), u.Host, "group/repo.git"), c, "refreshing")
	close(release)
	if err := <-renewed; err != nil {
		t.Fatalf("the writer's Token = %v", err)
	}
	got := get(t, s.helper(t, &tally{}, nil), u.Host, "group/repo.git")
	if got.attrs["password"] != "access-2" || got.attrs["username"] != "oauth2" {
		t.Errorf("get after the refresh = %q, want the successor", got.lines)
	}
	mu.Lock()
	defer mu.Unlock()
	if refreshes != 1 {
		t.Errorf("the issuer saw %d refreshes, want the writer's one", refreshes)
	}
}
