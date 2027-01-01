package gitcred_test

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/core/masked"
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

// store is an app's connections: their rows, the custody over them and the
// source of each, answered in key order.
type store struct {
	rows    credstest.Memory
	custody *creds.Custody
	sources map[string]*creds.StoredSource
	broken  error
	mu      sync.Mutex
}

func newStore(testing.TB) *store {
	s := &store{sources: map[string]*creds.StoredSource{}}
	s.custody = creds.NewCustody(&s.rows, creds.WithLogger(slog.New(slog.DiscardHandler)))
	return s
}

func (s *store) all(context.Context) ([]*creds.StoredSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return nil, s.broken
	}
	var out []*creds.StoredSource
	for _, key := range slices.Sorted(maps.Keys(s.sources)) {
		out = append(out, s.sources[key])
	}
	return out, nil
}

// save stores a connection at base carrying token under key, a static GitLab
// token edited by edits.
func (s *store) save(t testing.TB, key, base, token string, edits ...func(*creds.Record)) creds.Record {
	t.Helper()
	conn := forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: base}
	opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithPlaintextHTTP(true)}
	rec := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindStatic, opts...)
	rec.Token = masked.NewSecret(token)
	for _, edit := range edits {
		edit(&rec)
	}
	conn.Family = rec.Family
	return s.saveFor(t, key, conn, rec, opts...)
}

// saveFor stores rec as conn's credential and builds its source.
func (s *store) saveFor(t testing.TB, key string, conn forgeapi.Connection, rec creds.Record, opts ...forgeapi.Option) creds.Record {
	t.Helper()
	var err error
	if rec.Destination, err = creds.DigestDestination(conn, opts...); err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	made := credtest.Seed(t, s.rows.Put, key, rec)
	src, err := s.custody.Source(conn, key, made.Binding, opts...)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sources[key] = src
	return made
}

func (s *store) remove(key string) {
	s.rows.Remove(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sources, key)
}

// helper answers the helper over s, counting into c and logging into l.
func (s *store) helper(t testing.TB, c *tally, l *logs) *gitcred.Helper {
	t.Helper()
	sink := l
	if sink == nil {
		sink = &logs{}
	}
	return gitcred.New(s.all, forgeapi.WithCounters(c.counters()), forgeapi.WithLogger(slog.New(slog.NewTextHandler(sink, nil))))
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
			s.broken = errors.New("the connections were read")
			got := serve(t, h, "get", block(lines...))
			checkDeclined(t, got, c, "input_invalid")
			if !strings.Contains(l.String(), "gitcred.input.refused") || !strings.Contains(l.String(), "attribute=") {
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
		checkDeclined(t, get(t, s.helper(t, c, nil), "forge.example", "gitlab/x.git"), c, "reconnect_required")
	})
	t.Run("every connection counts, in any order", func(t *testing.T) {
		bases := map[string]string{"root": "https://forge.example", "lab": "https://forge.example/gitlab", "sub": "https://forge.example/gitlab/sub"}
		for _, keys := range [][3]string{{"a", "b", "c"}, {"a", "c", "b"}, {"b", "a", "c"}, {"b", "c", "a"}, {"c", "a", "b"}, {"c", "b", "a"}} {
			s := newStore(t)
			for i, name := range []string{"root", "lab", "sub"} {
				s.save(t, keys[i], bases[name], name+"-token")
			}
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/sub/x.git"), "sub-token")
			s.remove(keys[2])
			checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "gitlab/sub/x.git"), "lab-token")
		}
	})
}

func TestEqualBasesAreAmbiguous(t *testing.T) {
	t.Run("two at one path", func(t *testing.T) {
		orders(t, map[string]string{"one": "https://forge.example/gitlab", "two": "https://forge.example/gitlab/"}, func(t *testing.T, s *store) {
			c, l := &tally{}, &logs{}
			checkDeclined(t, get(t, s.helper(t, c, l), "forge.example", "gitlab/x.git"), c, "ambiguous_owner")
			if !strings.Contains(l.String(), "instance=forge.example ") || strings.Contains(l.String(), "/gitlab") || strings.Contains(l.String(), "a-one") || strings.Contains(l.String(), "b-one") {
				t.Errorf("the log = %q, want the server, and neither its path nor a key", l.String())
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
	past := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name, reason, path string
		setup              func(t *testing.T, s *store)
	}{
		{name: "an expired grant whose refresh token lapsed", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", rotating(past, past))
		}},
		{name: "an expired static token", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Expiry = past })
		}},
		{name: "a record marked reconnect_required", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired })
		}},
		{name: "a GitHub App's record", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				t.Fatalf("Setup: rsa.GenerateKey = %v", err)
			}
			s.save(t, "k", "https://forge.example", "", func(r *creds.Record) {
				r.Family, r.Kind, r.Token = forgeapi.FamilyGitHub, forgeapi.CredKindAppJWT, masked.Secret{}
				r.AppKey, r.AccountID, r.ClientID = masked.NewSecret(string(x509.MarshalPKCS1PrivateKey(key))), 1, "1"
			})
		}},
		{name: "a row whose text does not open", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			made := s.save(t, "k", "https://forge.example", "token-1")
			s.rows.Put("k", creds.Stored{Binding: made.Binding})
		}},
		{name: "a row removed since its source was built", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.rows.Remove("k")
		}},
		{name: "a connection with no credential below another", reason: "reconnect_required", path: "gitlab/group/repo.git", setup: func(t *testing.T, s *store) {
			s.save(t, "root", "https://forge.example", "token-1")
			src, err := s.custody.Source(forgeapi.Connection{WebBaseURL: "https://forge.example/gitlab", Family: forgeapi.FamilyGitLab}, "lab", 0)
			if err != nil {
				t.Fatalf("Setup: Source = %v", err)
			}
			s.sources["lab"] = src
		}},
		{name: "a store that does not read", reason: "unavailable", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.rows.Close()
		}},
		{name: "an account holding a newline", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) {
				r.Family, r.Account = forgeapi.FamilyGitea, "person\nurl=https://other.example"
			})
		}},
		{name: "a spent record", reason: "reconnect_required", setup: func(t *testing.T, s *store) {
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
		{name: "connections that do not read", reason: "store_unreadable", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.broken = errors.New("disk I/O error")
		}},
		{name: "connections that do not read, for a remote none owns", reason: "store_unreadable", setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://other.example", "token-1")
			s.broken = errors.New("disk I/O error")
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

// TestWhatPassOnLetsGitAskElsewhere declines for every reason with PassOn set: only
// where the person has to sign in again or name the account may git go on.
func TestWhatPassOnLetsGitAskElsewhere(t *testing.T) {
	for reason, tc := range map[string]struct {
		setup func(t *testing.T, s *store)
		path  string
		goes  bool
	}{
		"reconnect_required": {goes: true, setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired })
		}},
		"no_account": {goes: true, setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Family, r.Account = forgeapi.FamilyGitea, "" })
		}},
		"unavailable": {setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.rows.Close()
		}},
		"store_unreadable": {setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.broken = errors.New("disk I/O error")
		}},
		"ambiguous_owner": {setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.save(t, "l", "https://forge.example", "token-2")
		}},
		"path_required": {path: "-", setup: func(t *testing.T, s *store) { s.save(t, "k", "https://forge.example/gitlab", "token-1") }},
	} {
		t.Run(reason, func(t *testing.T) {
			s := newStore(t)
			tc.setup(t, s)
			c := &tally{}
			h := s.helper(t, c, nil)
			h.PassOn = true
			got := get(t, h, "forge.example", cmp.Or(tc.path, "group/repo.git"))
			if d := c.declined(); !slices.Equal(d, []string{reason}) || got.err != nil || got.attrs["password"] != "" {
				t.Fatalf("get = %q, %v, counted %v, want it declined for %s", got.lines, got.err, d, reason)
			}
			if quit := got.attrs["quit"] == "1"; quit == tc.goes || strings.Count(got.diag, "\n") != 1 {
				t.Errorf("get = %q with %q for the person, want git to go on: %v", got.lines, got.diag, tc.goes)
			}
		})
	}
}

// TestAConnectionUnderAnEscapedPathOwnsNothing saves a connection whose path no
// remote can name, beside one for the whole host.
func TestAConnectionUnderAnEscapedPathOwnsNothing(t *testing.T) {
	for _, path := range []string{"/a%20b", "/caf%C3%A9"} {
		s := newStore(t)
		s.save(t, "escaped", "https://forge.example"+path, "escaped-token")
		for _, asked := range []string{"group/repo.git", "a b/repo.git", "caf\u00e9/repo.git"} {
			if got := get(t, s.helper(t, &tally{}, nil), "forge.example", asked); got.attrs["password"] != "" {
				t.Errorf("%s hands its token to %s", path, asked)
			}
		}
		s.save(t, "root", "https://forge.example", "root-token")
		checkServed(t, get(t, s.helper(t, &tally{}, nil), "forge.example", "group/repo.git"), "root-token")
	}
}

func TestUnreadableConnectionsNameTheirDiagID(t *testing.T) {
	const planted = "/place/only-the-app-knows/app.db"
	s := newStore(t)
	s.save(t, "k", "https://forge.example", "token-1")
	s.broken = errors.New("open " + planted)
	l := &logs{}
	got := get(t, s.helper(t, &tally{}, l), "forge.example", "x.git")
	_, after, ok := strings.Cut(got.diag, "(diag_id ")
	id, _, _ := strings.Cut(after, ")")
	if !ok || id == "" || !strings.Contains(l.String(), "diag_id="+id) || !strings.Contains(l.String(), "code="+forgeapi.CodeStoreFailed) {
		t.Errorf("diag %q and log %q, want one DiagID in both and the store-failed code", got.diag, l.String())
	}
	if strings.Contains(l.String(), planted) || strings.Contains(got.diag, planted) {
		t.Errorf("diag %q and log %q, want the app's error dropped", got.diag, l.String())
	}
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
	if !strings.Contains(l.String(), "gitcred.connection.kept") {
		t.Errorf("the log = %q, want the erase's Info line", l.String())
	}
	if e, err := s.custody.Load(t.Context(), "k"); err != nil || !e.Record.Equal(&made) {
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
	var out bytes.Buffer
	if err := h.Serve(t.Context(), "get", strings.NewReader(spent), &out, failing{}); err == nil || out.String() != "quit=1\n" {
		t.Errorf("a decline whose diagnostic is unwritable = %v and wrote %q, want git told to ask nobody else", err, out.String())
	}
}

// grantIssuer is a GitLab token endpoint whose every refresh is answered by
// answer, counting them.
type grantIssuer struct {
	srv    *httptest.Server
	answer http.HandlerFunc
	n      atomic.Int32
}

func newGrantIssuer(t *testing.T, answer http.HandlerFunc) *grantIssuer {
	t.Helper()
	g := &grantIssuer{answer: answer}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			t.Errorf("the issuer got %s %s, want refreshes alone", r.Method, r.URL.Path)
		}
		g.n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		g.answer(w, r)
	}))
	t.Cleanup(g.srv.Close)
	return g
}

// saveGrant stores a GitLab grant of g's that expires at expiry and answers
// its host.
func (s *store) saveGrant(t *testing.T, g *grantIssuer, expiry time.Time) string {
	t.Helper()
	conn := forgeapi.Connection{
		WebBaseURL: g.srv.URL, Family: forgeapi.FamilyGitLab,
		CABytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: g.srv.Certificate().Raw}),
	}
	opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	rec := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindRotatingOAuth, opts...)
	rec.Issued, rec.Expiry = expiry.Add(-10*time.Hour), expiry
	s.saveFor(t, "k", conn, rec, opts...)
	return strings.TrimPrefix(g.srv.URL, "https://")
}

// A sign-in only git uses is renewed by git's own request.
func TestAnExpiredGrantIsRenewedForGit(t *testing.T) {
	g := newGrantIssuer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":7200,"token_type":"Bearer"}`)
	})
	s := newStore(t)
	host := s.saveGrant(t, g, time.Now().Add(-time.Hour))
	for range 2 {
		got := get(t, s.helper(t, &tally{}, nil), host, "group/repo.git")
		if got.err != nil || got.attrs["password"] != "access-2" || got.attrs["username"] != "oauth2" || got.attrs["password_expiry_utc"] == "" {
			t.Errorf("get = %v, %q, want the renewed token and its expiry", got.err, got.lines)
		}
		for _, line := range got.lines {
			if strings.Contains(line, "refresh-") {
				t.Errorf("get handed git the refresh token: %q", line)
			}
		}
	}
	if n := g.n.Load(); n != 1 {
		t.Errorf("the issuer saw %d refreshes, want one", n)
	}
}

func TestAGrantThatCannotBeRenewedNowIsUnavailable(t *testing.T) {
	g := newGrantIssuer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	s := newStore(t)
	host := s.saveGrant(t, g, time.Now().Add(-time.Hour))
	c := &tally{}
	got := get(t, s.helper(t, c, nil), host, "group/repo.git")
	checkDeclined(t, got, c, "unavailable")
	if !strings.Contains(got.diag, "retry in a moment") {
		t.Errorf("the diagnostic line %q, want it to say what to do", got.diag)
	}
}

// Serve declines at its context's end during a renewal, its own or another
// caller's, and hands git nothing that comes later.
func TestServeDeclinesAtItsContextsEndDuringARenewal(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	g := newGrantIssuer(t, func(w http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	s := newStore(t)
	host := s.saveGrant(t, g, time.Now().Add(-time.Hour))
	h := s.helper(t, &tally{}, nil)
	for _, who := range []string{"the first caller", "a second caller"} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		var out bytes.Buffer
		err := h.Serve(ctx, "get", strings.NewReader(block("protocol=https", "host="+host, "path=group/repo.git")), &out, &out)
		cancel()
		if err != nil || strings.Contains(out.String(), "password=") || !strings.HasPrefix(out.String(), "quit=1\n") {
			t.Errorf("Serve for %s = %v, %q, want a decline and no password", who, err, out.String())
		}
	}
	<-entered
	close(release)
	if err := s.custody.Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown = %v, want the renewal finished", err)
	}
}
