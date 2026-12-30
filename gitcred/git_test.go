package gitcred_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
)

// envHelper is the address of the running app that the test binary asks when git
// runs it as a helper.
const envHelper = "GITCRED_TEST_HELPER"

// gitWait bounds one git run, far above a normal one.
const gitWait = 2 * time.Minute

// TestHelperProcess is the program git starts, the test binary itself: it hands
// git's question to the running app and git the answer. It does nothing when run
// as a test.
func TestHelperProcess(t *testing.T) {
	app := os.Getenv(envHelper)
	if app == "" {
		return
	}
	resp, err := http.Post(app+"/"+os.Args[len(os.Args)-1], "text/plain", os.Stdin) //nolint:noctx // git ends this process
	if err != nil || resp.StatusCode != http.StatusOK {
		os.Exit(2)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(os.Stdout, resp.Body)
	os.Exit(0)
}

// gitRun is git with a home of its own, whose helper asks an app in this process.
type gitRun struct {
	*store
	git, home, app string
	// served counts what git asked the app.
	served atomic.Int64
}

func newGitRun(t *testing.T, passOn bool) *gitRun {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH, so no process case can run")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	g := &gitRun{store: newStore(t), git: git, home: t.TempDir()}
	h := gitcred.New(g.all, forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	h.PassOn = passOn
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.served.Add(1)
		var out bytes.Buffer
		if err := h.Serve(r.Context(), strings.TrimPrefix(r.URL.Path, "/"), r.Body, &out, io.Discard); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(out.Bytes())
	}))
	t.Cleanup(srv.Close)
	g.app = srv.URL
	g.config(t, "credential.useHttpPath", "true")
	g.config(t, "credential.helper", "!'"+exe+"' '-test.run=^TestHelperProcess$' --")
	return g
}

func (g *gitRun) run(t *testing.T, in io.Reader, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), gitWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, g.git, args...)
	cmd.Stdin, cmd.WaitDelay = in, gitWait
	cmd.Env = append(os.Environ(),
		"HOME="+g.home, "GIT_CONFIG_GLOBAL="+filepath.Join(g.home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", envHelper+"="+g.app)
	out, err := cmd.Output()
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%w: %s", err, ee.Stderr)
	}
	return out, err
}

// config adds one value to the global configuration git runs under.
func (g *gitRun) config(t *testing.T, key, value string) {
	t.Helper()
	if _, err := g.run(t, nil, "config", "--global", "--add", key, value); err != nil {
		t.Fatalf("Setup: git config %s = %v", key, err)
	}
}

// fill runs git credential fill for url and answers what git printed, empty where
// it found no credential.
func (g *gitRun) fill(t *testing.T, url string) map[string]string {
	t.Helper()
	out, err := g.run(t, strings.NewReader("url="+url+"\n\n"), "credential", "fill")
	attrs := map[string]string{}
	for line := range strings.Lines(string(out)) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
			attrs[k] = v
		}
	}
	if err != nil && len(attrs) > 0 {
		t.Errorf("git credential fill printed %v, then failed: %v", attrs, err)
	}
	return attrs
}

// next adds a second helper after the app's, and answers whether git asked it.
func (g *gitRun) next(t *testing.T) (asked func() bool) {
	t.Helper()
	marker, script := filepath.Join(t.TempDir(), "second-ran"), filepath.Join(t.TempDir(), "second.sh")
	body := "cat >/dev/null\n: > '" + marker + "'\necho username=someone\necho password=fallback-token\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	g.config(t, "credential.helper", "!sh '"+script+"'")
	return func() bool { return os.Remove(marker) == nil }
}

func TestGitFillsFromTheHelper(t *testing.T) {
	g := newGitRun(t, false)
	expiry := time.Now().Add(time.Hour)
	g.save(t, "a-root", "https://forge.example", "root-token", rotating(expiry, expiry.Add(time.Hour)))
	g.save(t, "b-lab", "https://forge.example/gitlab", "lab-token")
	if got := g.fill(t, "https://forge.example/gitlab/group/repo.git"); got["password"] != "lab-token" || got["username"] != "oauth2" {
		t.Errorf("fill for /gitlab = %v, want lab-token", got)
	}
	if got := g.fill(t, "https://forge.example/other/repo.git"); got["password"] != "root-token" || got["password_expiry_utc"] != strconv.FormatInt(expiry.Unix(), 10) {
		t.Errorf("fill for /other = %v, want root-token and its expiry", got)
	}
}

func TestGitsDecodingOfARefusedRemoteServesNothing(t *testing.T) {
	g := newGitRun(t, false)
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
		before := g.served.Load()
		if got := g.fill(t, url); got["password"] != "" || g.served.Load() == before {
			t.Errorf("fill for %s = %v after %d questions to the app, want it asked and no password", url, got, g.served.Load()-before)
		}
	}
}

// TestWhomGitAsksAfterADecline has a second helper behind the app's, which holds
// a credential for every remote.
func TestWhomGitAsksAfterADecline(t *testing.T) {
	const own, others = "https://forge.example/group/repo.git", "https://other.example/group/repo.git"
	spent := func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired }
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, s *store)
		passOn bool
		asked  bool
	}{
		{name: "a connection that needs a new sign-in", setup: func(t *testing.T, s *store) { s.save(t, "k", "https://forge.example", "token-1", spent) }},
		{name: "the same, passed on", passOn: true, asked: true, setup: func(t *testing.T, s *store) { s.save(t, "k", "https://forge.example", "token-1", spent) }},
		{name: "two connections for one place, passed on", passOn: true, setup: func(t *testing.T, s *store) {
			s.save(t, "k", "https://forge.example", "token-1")
			s.save(t, "l", "https://forge.example", "token-2")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGitRun(t, tc.passOn)
			tc.setup(t, g.store)
			asked := g.next(t)
			got := g.fill(t, own)
			want := map[bool]string{true: "fallback-token"}[tc.asked]
			if ran := asked(); ran != tc.asked || got["password"] != want || g.served.Load() == 0 {
				t.Errorf("fill = %v and the second helper ran: %v, want %v and the password %q", got, ran, tc.asked, want)
			}
			if got := g.fill(t, others); got["password"] != "fallback-token" || !asked() {
				t.Errorf("fill for a remote no connection owns = %v, want the second helper's answer", got)
			}
		})
	}
}
