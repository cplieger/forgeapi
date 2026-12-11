//go:build linux

package gitcred_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/go/sealed/v2"
)

// The environment the test binary reads when git runs it as a helper.
const (
	envDir = "GITCRED_TEST_HELPER_DIR"
	envKey = "GITCRED_TEST_HELPER_KEY"
)

// TestHelperProcess is the helper git runs: the test binary itself,
// re-executed with the store's directory and key in its environment. It
// does nothing when run as a test.
func TestHelperProcess(t *testing.T) {
	dir, hexKey := os.Getenv(envDir), os.Getenv(envKey)
	if dir == "" {
		return
	}
	raw, err := hex.DecodeString(hexKey)
	if err != nil || len(raw) != 32 {
		os.Exit(2)
	}
	r, err := creds.OpenFileStoreReadOnly(dir, creds.WithSealer(sealed.New([32]byte(raw))))
	if err != nil {
		os.Exit(2)
	}
	h := gitcred.New(r, forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err := h.Serve(context.Background(), os.Args[len(os.Args)-1], os.Stdin, os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// gitStore is a writer holding the lease in this process, and what a git
// run needs to reach the helper over its directory.
type gitStore struct {
	*store
	git  string
	home string
	key  string
}

func newGitStore(t *testing.T) *gitStore {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH, so no process case can run")
	}
	var key [32]byte
	_, _ = rand.Read(key[:])
	s := &store{dir: filepath.Join(t.TempDir(), "credentials"), sealer: sealed.New(key)}
	w, err := creds.OpenFileStore(s.dir, creds.WithSealer(s.sealer), creds.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	s.w = w
	g := &gitStore{store: s, git: git, home: t.TempDir(), key: hex.EncodeToString(key[:])}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	g.config(t, "credential.useHttpPath", "true")
	g.config(t, "credential.helper", "!'"+exe+"' '-test.run=^TestHelperProcess$' --")
	return g
}

// config adds one value to the global configuration git runs under.
func (g *gitStore) config(t *testing.T, key, value string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), g.git, "config", "--global", "--add", key, value)
	cmd.Env = g.env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Setup: git config %s = %v: %s", key, err, out)
	}
}

func (g *gitStore) env() []string {
	return append(os.Environ(),
		"HOME="+g.home, "GIT_CONFIG_GLOBAL="+filepath.Join(g.home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", envDir+"="+g.dir, envKey+"="+g.key)
}

// fill runs git credential fill for url and answers the attributes git
// printed, empty where git found no credential.
func (g *gitStore) fill(t *testing.T, url string) map[string]string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), g.git, "credential", "fill")
	cmd.Env = g.env()
	cmd.Stdin = strings.NewReader("url=" + url + "\n\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	attrs := map[string]string{}
	for line := range strings.Lines(out.String()) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
			attrs[k] = v
		}
	}
	return attrs
}

func TestGitFillsFromTheHelper(t *testing.T) {
	for _, keys := range [][2]string{{"a-root", "b-lab"}, {"b-root", "a-lab"}} {
		t.Run(keys[0]+"/"+keys[1], func(t *testing.T) {
			g := newGitStore(t)
			g.save(t, keys[0], "https://forge.example", "root-token")
			g.save(t, keys[1], "https://forge.example/gitlab", "lab-token")
			if got := g.fill(t, "https://forge.example/gitlab/group/repo.git"); got["password"] != "lab-token" || got["username"] != "oauth2" {
				t.Errorf("fill for /gitlab = %v, want lab-token", got)
			}
			if got := g.fill(t, "https://forge.example/other/repo.git"); got["password"] != "root-token" {
				t.Errorf("fill for /other = %v, want root-token", got)
			}
		})
	}
	t.Run("the expiry", func(t *testing.T) {
		g := newGitStore(t)
		expiry := time.Now().Add(time.Hour)
		g.save(t, "k", "https://forge.example", "token-1", rotating(expiry, expiry.Add(time.Hour)))
		got := g.fill(t, "https://forge.example/group/repo.git")
		if got["password"] != "token-1" || got["password_expiry_utc"] != strconv.FormatInt(expiry.Unix(), 10) {
			t.Errorf("fill = %v, want the token and its expiry", got)
		}
	})
}

func TestGitsDecodingOfARefusedRemoteServesNothing(t *testing.T) {
	g := newGitStore(t)
	g.save(t, "root", "https://host.example", "root-token")
	g.save(t, "lab", "https://host.example/gitlab", "lab-token")
	g.save(t, "a", "https://a.example", "a-token")
	for _, url := range []string{
		"https://host.example/gitlab%2F..%2Fother/repo.git",
		"https://host.example/gitlab/%2e%2e/other",
		"https://host.example/gitlab/../other",
		"https://host.example/gitlab%5Cother",
		"https://host.example/gitlab%252F/x",
		"https://a.example%2Fb/x",
	} {
		if got := g.fill(t, url); got["password"] != "" {
			t.Errorf("fill for %s = %v, want no password", url, got)
		}
	}
}

func TestAnOwnedDeclineStopsGitsHelperWalk(t *testing.T) {
	g := newGitStore(t)
	g.save(t, "k", "https://forge.example", "token-1", func(r *creds.Record) { r.Usability = creds.UsabilitySpent })
	marker := filepath.Join(t.TempDir(), "second-ran")
	script := filepath.Join(t.TempDir(), "second.sh")
	body := "cat >/dev/null\n: > '" + marker + "'\necho username=someone\necho password=fallback-token\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	g.config(t, "credential.helper", "!sh '"+script+"'")

	if got := g.fill(t, "https://forge.example/group/repo.git"); len(got) != 0 {
		t.Errorf("fill for a spent record = %v, want nothing", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the second helper ran after an owned decline")
	}
	if got := g.fill(t, "https://other.example/group/repo.git"); got["password"] != "fallback-token" {
		t.Errorf("fill for a remote no record owns = %v, want the second helper's answer", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the second helper did not run for a remote no record owns")
	}
}

// TestGitNeverReadsATornAnswer runs git while the writer, holding the lease
// in this process, replaces the file in a loop: every answer is a token the
// writer committed.
func TestGitNeverReadsATornAnswer(t *testing.T) {
	g := newGitStore(t)
	cur := g.save(t, "k", "https://forge.example", "token-0")
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	done := make(chan int, 1)
	go func() {
		n := 0
		for ; ctx.Err() == nil; n++ {
			rec, ok, err := g.w.Replace("k", cur, record(t, "https://forge.example", "token-"+strconv.Itoa(n+1)+"-"+strings.Repeat("x", n%512)))
			if err != nil || !ok {
				t.Errorf("Replace = %v, %v", ok, err)
				break
			}
			cur = rec
		}
		done <- n
	}()
	fills := 0
	for ; ctx.Err() == nil; fills++ {
		got := g.fill(t, "https://forge.example/group/repo.git")
		n, pad, _ := strings.Cut(strings.TrimPrefix(got["password"], "token-"), "-")
		i, err := strconv.Atoi(n)
		if err != nil || (i > 0 && pad != strings.Repeat("x", (i-1)%512)) {
			t.Fatalf("fill = %v, want a token the writer committed", got)
		}
	}
	if n := <-done; n < 2 || fills < 2 {
		t.Errorf("the writer committed %d times and git filled %d times, want both to have run", n, fills)
	}
}
