//go:build linux

package gitcred_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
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

// helperWait bounds the helper's run, so a helper that waits for the
// writer fails its case instead of hanging git.
const helperWait = 10 * time.Second

// gitWait bounds one git run far above a normal one, so a git or helper
// that stalls is killed and fails the test instead of hanging it.
const gitWait = 2 * time.Minute

// TestHelperProcess is the helper git runs: the test binary itself,
// re-executed with the store's directory and key file in its environment.
// It does nothing when run as a test.
func TestHelperProcess(t *testing.T) {
	dir, keyPath := os.Getenv(envDir), os.Getenv(envKey)
	if dir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperWait)
	defer cancel()
	key, err := sealed.OpenKeyFileReadOnly(ctx, keyPath)
	if err != nil {
		os.Exit(2)
	}
	r, err := creds.OpenFileStoreReadOnly(dir, key)
	if err != nil {
		os.Exit(2)
	}
	h := gitcred.New(r, forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err := h.Serve(ctx, os.Args[len(os.Args)-1], os.Stdin, os.Stdout, os.Stderr); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// gitStore is a writer holding the lease on its directory and on its key
// file in this process, and what a git run needs to reach the helper.
type gitStore struct {
	*store
	git  string
	home string
}

func newGitStore(t *testing.T) *gitStore {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH, so no process case can run")
	}
	g := &gitStore{store: newStore(t), git: git, home: t.TempDir()}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	g.config(t, "credential.useHttpPath", "true")
	g.config(t, "credential.helper", "!'"+exe+"' '-test.run=^TestHelperProcess$' --")
	return g
}

// command is git with args under the store's environment, killed once it
// has run for gitWait.
func (g *gitStore) command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), gitWait)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, g.git, args...)
	cmd.Env = g.env()
	cmd.Cancel = func() error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("git %s ran for %v and was killed", strings.Join(args, " "), gitWait)
		}
		return cmd.Process.Kill()
	}
	return cmd
}

// config adds one value to the global configuration git runs under.
func (g *gitStore) config(t *testing.T, key, value string) {
	t.Helper()
	if out, err := g.command(t, "config", "--global", "--add", key, value).CombinedOutput(); err != nil {
		t.Fatalf("Setup: git config %s = %v: %s", key, err, out)
	}
}

func (g *gitStore) env() []string {
	return append(os.Environ(),
		"HOME="+g.home, "GIT_CONFIG_GLOBAL="+filepath.Join(g.home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", envDir+"="+g.dir, envKey+"="+g.keyPath)
}

// fill runs git credential fill for url and answers the attributes git
// printed, empty where git found no credential.
func (g *gitStore) fill(t *testing.T, url string) map[string]string {
	t.Helper()
	return g.fillFrom(t, strings.NewReader("url="+url+"\n\n"))
}

// fillFrom runs git credential fill on the description in. Git prints a
// credential only once it has one, so printed attributes with a failed run
// fail the test.
func (g *gitStore) fillFrom(t *testing.T, in io.Reader) map[string]string {
	t.Helper()
	cmd := g.command(t, "credential", "fill")
	cmd.Stdin = in
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	attrs := map[string]string{}
	for line := range strings.Lines(out.String()) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
			attrs[k] = v
		}
	}
	if err != nil && len(attrs) > 0 {
		t.Errorf("git credential fill printed %v, then failed: %v", attrs, err)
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

// TestTheHelperReadsWhileTheWriterHoldsTheKeyFile runs the helper as a
// second process while this one holds the key file's lease: the helper's
// key open neither waits for the lease nor is refused.
func TestTheHelperReadsWhileTheWriterHoldsTheKeyFile(t *testing.T) {
	g := newGitStore(t)
	g.save(t, "k", "https://forge.example", "token-1")
	start := time.Now()
	got := g.fill(t, "https://forge.example/group/repo.git")
	if got["password"] != "token-1" {
		t.Errorf("fill beside the writer = %v after %v, want token-1", got, time.Since(start))
	}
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

// TestGitNeverReadsATornAnswer runs git credential fill beside a writer
// that holds the lease in this process. One fill waits in flight, before
// git starts the helper, while a commit lands, and answers that commit;
// then the writer commits 10 more times beside a fill loop, each fill held
// to a whole token counted around it.
func TestGitNeverReadsATornAnswer(t *testing.T) {
	const each, final, url = 10, 1 + 10, "https://forge.example/group/repo.git"
	tokens, recs := make([]string, final+1), make([]creds.Record, final+1)
	for n := range tokens {
		tokens[n] = "token-" + strconv.Itoa(n) + "-" + strings.Repeat("x", n)
		recs[n] = record(t, "https://forge.example", tokens[n])
	}
	g := newGitStore(t)
	cur := g.save(t, "k", "https://forge.example", tokens[0])
	hold := newGate()
	answer := make(chan map[string]string, 1)
	go func() {
		defer close(answer)
		answer <- g.fillFrom(t, io.MultiReader(strings.NewReader("url="+url+"\n"), hold, strings.NewReader("\n")))
	}()
	var ok bool
	var err error
	got := heldAcross(t, hold, answer, func() { cur, ok, err = g.w.Replace("k", cur, recs[1]) })
	if err != nil || !ok || got["password"] != tokens[1] {
		t.Fatalf("fill in flight across a commit = %v (Replace = %v, %v), want %s", got, ok, err, tokens[1])
	}
	var commits atomic.Int64
	commits.Store(1)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for n := int64(2); n <= final; n++ {
			select {
			case <-stop:
				return
			default:
			}
			rec, ok, err := g.w.Replace("k", cur, recs[n])
			if err != nil || !ok {
				t.Errorf("Replace = %v, %v", ok, err)
				return
			}
			cur = rec
			commits.Store(n)
		}
	}()
	defer func() { close(stop); <-done }()
	// read holds fill i to the tokens counted around the call: from before to
	// one past the count after it, since a commit is visible before its count
	// moves, or to before alone where exact.
	read := func(i int, before int64, exact bool) {
		got := g.fill(t, url)
		last := min(commits.Load()+1, final)
		if exact {
			last = before
		}
		if !slices.Contains(tokens[before:last+1], got["password"]) {
			t.Fatalf("fill %d = %v, want a whole token committed from %d to %d", i, got, before, last)
		}
	}
	for fills := 0; ; fills++ {
		select {
		case <-done:
			if fills >= each {
				read(fills, commits.Load(), true)
				return
			}
		default:
		}
		read(fills, commits.Load(), false)
	}
}
