package gitcred_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/go/systembin"
)

// The environment the test binary reads when git runs it as a helper that
// hangs or records its arguments.
const (
	envHang = "GITCRED_TEST_HANG_PIDFILE"
	envArgv = "GITCRED_TEST_ARGV_FILE"
)

// TestHangingHelperProcess is a helper that writes its pid and then waits to
// be killed, far longer than a case runs. It does nothing when run as a test.
func TestHangingHelperProcess(t *testing.T) {
	path := os.Getenv(envHang)
	if path == "" {
		return
	}
	if err := os.WriteFile(path+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		os.Exit(2)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		os.Exit(2)
	}
	// Not a wait on an effect: the case kills this process, and the bound
	// only keeps one that a broken kill missed from outliving the run.
	time.Sleep(gitWait)
	os.Exit(3)
}

// TestArgvHelperProcess is a helper that records the arguments it got after
// "--" and answers nothing. It does nothing when run as a test.
func TestArgvHelperProcess(t *testing.T) {
	path := os.Getenv(envArgv)
	if path == "" {
		return
	}
	i := slices.Index(os.Args, "--")
	b, err := json.Marshal(os.Args[i+1:])
	if err != nil || os.WriteFile(path, b, 0o600) != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

// needGit skips a case that runs git where the image holds none.
func needGit(t *testing.T) {
	t.Helper()
	if !systembin.Has("git") {
		t.Skip("git is not in /usr/bin or /bin, so no case that runs it can")
	}
}

// helperRef is the HelperRef that runs this test binary as the helper test
// named run, git's operation argument after "--".
func helperRef(t *testing.T, run string, args ...string) gitcred.HelperRef {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	ref, err := gitcred.NewHelperRef(exe, append([]string{"-test.run=" + run, "--"}, args...)...)
	if err != nil {
		t.Fatalf("Setup: NewHelperRef = %v", err)
	}
	return ref
}

// trueRef is a helper that answers nothing.
func trueRef(t *testing.T) gitcred.HelperRef {
	t.Helper()
	bin, err := systembin.Path("true")
	if err != nil {
		t.Skip("true is not in /usr/bin or /bin")
	}
	ref, err := gitcred.NewHelperRef(bin)
	if err != nil {
		t.Fatalf("Setup: NewHelperRef = %v", err)
	}
	return ref
}

// command is Command for args in a fresh directory, under a home of its own
// with no system configuration, env added after Command's own.
func command(t *testing.T, ctx context.Context, ref gitcred.HelperRef, env []string, args ...string) *exec.Cmd {
	t.Helper()
	cmd, err := gitcred.Command(ctx, t.TempDir(), ref, args...)
	if err != nil {
		t.Fatalf("Command(%q) = %v", args, err)
	}
	home := t.TempDir()
	cmd.Env = append(cmd.Env, append([]string{
		"HOME=" + home, "GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1",
	}, env...)...)
	return cmd
}

// runGit runs cmd on in and answers its two streams.
func runGit(t *testing.T, cmd *exec.Cmd, in string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(in), &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

// attrsOf reads the attributes git credential fill printed.
func attrsOf(out string) map[string]string {
	attrs := map[string]string{}
	for line := range strings.Lines(out) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
			attrs[k] = v
		}
	}
	return attrs
}

func checkCode(t *testing.T, err error, code, call string) {
	t.Helper()
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != code {
		t.Errorf("%s = %v, want %s", call, err, code)
	}
}

func TestNewHelperRefRefusesWhatGitCannotRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		bin  string
		args []string
	}{
		{"app", nil},
		{"./app", nil},
		{"", nil},
		{"/usr/bin/a\x00pp", nil},
		{"/usr/bin/app", []string{"ok", "b\x00ad"}},
	} {
		_, err := gitcred.NewHelperRef(tc.bin, tc.args...)
		checkCode(t, err, forgeapi.CodeRequestInvalid, "NewHelperRef("+strconv.Quote(tc.bin)+")")
	}
}

func TestCommandRefusesTheZeroHelperAndAGuardedKey(t *testing.T) {
	t.Parallel()
	_, err := gitcred.Command(t.Context(), t.TempDir(), gitcred.HelperRef{}, "fetch")
	checkCode(t, err, forgeapi.CodeRequestInvalid, "Command(zero HelperRef)")
	ref, err := gitcred.NewHelperRef("/usr/bin/app")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, err = gitcred.Command(t.Context(), t.TempDir(), ref, "-c", "credential.helper=/bin/evil", "fetch")
	checkCode(t, err, forgeapi.CodeRequestInvalid, "Command(-c credential.helper)")
}

// TestCommandSetsItsGuards holds the command to its guards: git by its
// absolute system path, the four -c guards before the consumer's arguments,
// the guarded environment over the inherited one, and a session of its own.
func TestCommandSetsItsGuards(t *testing.T) {
	needGit(t)
	t.Setenv("GIT_ASKPASS", "/bin/inherited-askpass")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.fsmonitor'='/bin/inherited'")
	ref, err := gitcred.NewHelperRef("/usr/bin/app", "git-credential")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	cmd, err := gitcred.Command(t.Context(), "/repo", ref, "fetch", "--quiet")
	if err != nil {
		t.Fatalf("Command = %v", err)
	}
	want := []string{
		"-c", "protocol.ext.allow=never", "-c", "core.fsmonitor=", "-c", "credential.helper=",
		"-c", "credential.helper=/'usr/bin/app' 'git-credential'", "fetch", "--quiet",
	}
	if !filepath.IsAbs(cmd.Path) || !slices.Equal(cmd.Args[1:], want) {
		t.Errorf("Command = %s %q, want an absolute git and %q", cmd.Path, cmd.Args[1:], want)
	}
	env := map[string]string{}
	for _, kv := range cmd.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for k, v := range map[string]string{
		"GIT_TERMINAL_PROMPT": "0", "GIT_ASKPASS": "", "SSH_ASKPASS": "", "GIT_PROTOCOL_FROM_USER": "0",
		"GIT_CONFIG_COUNT": "", "GIT_CONFIG_PARAMETERS": "", "GIT_LITERAL_PATHSPECS": "",
		"GIT_GLOB_PATHSPECS": "", "GIT_NOGLOB_PATHSPECS": "", "GIT_ICASE_PATHSPECS": "",
	} {
		if got, ok := env[k]; !ok || got != v {
			t.Errorf("git's %s = %q (set %v), want %q", k, got, ok, v)
		}
	}
	if cmd.Dir != "/repo" || cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid || cmd.Cancel == nil || cmd.WaitDelay <= 0 {
		t.Errorf("Command = dir %q, attrs %+v, cancel set %v, wait delay %v, want its own session, a cancel and a wait delay",
			cmd.Dir, cmd.SysProcAttr, cmd.Cancel != nil, cmd.WaitDelay)
	}
}

// TestTheTokenReachesGitThroughTheHelperAlone runs real git under Command
// with the store helper: git's arguments and environment carry no token, and
// git still fills it through the helper protocol.
func TestTheTokenReachesGitThroughTheHelperAlone(t *testing.T) {
	needGit(t)
	const canary = "canary-9d41b2"
	s := newStore(t)
	s.save(t, "k", "https://forge.example", canary)
	cmd := command(t, t.Context(), helperRef(t, "^TestHelperProcess$"),
		[]string{envDir + "=" + s.dir, envKey + "=" + s.keyPath}, "credential", "fill")
	before := strings.Join(append(slices.Clone(cmd.Args), cmd.Env...), "\x00")
	out, stderr, err := runGit(t, cmd, "url=https://forge.example/group/repo.git\n\n")
	if got := attrsOf(out); err != nil || got["password"] != canary || got["username"] != "oauth2" {
		t.Errorf("git credential fill = %v, %v (%s), want the token through the helper", got, err, stderr)
	}
	if strings.Contains(before, canary) {
		t.Errorf("git's arguments or environment carried the token")
	}
}

// TestAnInheritedConfigCountSetsNoGuardedKey is marotte's ballot limit:
// configuration injected through GIT_CONFIG_COUNT or GIT_CONFIG_PARAMETERS
// in the inherited environment cannot add a helper.
func TestAnInheritedConfigCountSetsNoGuardedKey(t *testing.T) {
	needGit(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "/bin/evil-count")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'credential.helper'='/bin/evil-parameters'")
	out, stderr, err := runGit(t, command(t, t.Context(), trueRef(t), nil, "config", "--get-all", "credential.helper"), "")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if err != nil || len(lines) != 2 || lines[0] != "" || !strings.HasPrefix(lines[1], "/'") || strings.Contains(out, "evil") {
		t.Errorf("credential.helper under Command = %q, %v (%s), want the reset then the helper alone", out, err, stderr)
	}
}

// TestGitRefusesAProtocolOnlyAUserMayUse holds GIT_PROTOCOL_FROM_USER=0: a
// file remote, which git allows only for a user's own command, is refused.
func TestGitRefusesAProtocolOnlyAUserMayUse(t *testing.T) {
	needGit(t)
	_, stderr, err := runGit(t, command(t, t.Context(), trueRef(t), nil, "ls-remote", "file://"+t.TempDir()), "")
	if err == nil || !strings.Contains(stderr, "transport 'file' not allowed") {
		t.Errorf("git ls-remote file:// under Command = %v (%s), want the transport refused", err, stderr)
	}
}

// TestACoreAskPassStaysInert is why core.askPass is not a guarded key: under
// Command's empty GIT_ASKPASS, git never runs it.
func TestACoreAskPassStaysInert(t *testing.T) {
	needGit(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := filepath.Join(dir, "askpass")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n: > '"+marker+"'\necho password\n"), 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, stderr, err := runGit(t, command(t, t.Context(), trueRef(t), nil, "-c", "core.askPass="+script, "credential", "fill"),
		"protocol=https\nhost=forge.example\n\n")
	if _, statErr := os.Stat(marker); err == nil || statErr == nil {
		t.Errorf("git credential fill = %v (%s), askpass ran %v, want a failure with askpass never run", err, stderr, statErr == nil)
	}
}

// TestAPathScopedConnectionNeedsUseHttpPath runs the path rule through
// Command: git sends a remote's path only under credential.useHttpPath, which
// a consumer passes as its own -c.
func TestAPathScopedConnectionNeedsUseHttpPath(t *testing.T) {
	needGit(t)
	s := newStore(t)
	s.save(t, "k", "https://forge.example/gitlab", "lab-token")
	env := []string{envDir + "=" + s.dir, envKey + "=" + s.keyPath}
	const in = "url=https://forge.example/gitlab/group/repo.git\n\n"
	out, stderr, err := runGit(t, command(t, t.Context(), helperRef(t, "^TestHelperProcess$"), env,
		"-c", "credential.useHttpPath=true", "credential", "fill"), in)
	if got := attrsOf(out); err != nil || got["password"] != "lab-token" {
		t.Errorf("fill with useHttpPath = %v, %v (%s), want lab-token", got, err, stderr)
	}
	out, _, err = runGit(t, command(t, t.Context(), helperRef(t, "^TestHelperProcess$"), env, "credential", "fill"), in)
	if got := attrsOf(out); err == nil || got["password"] != "" {
		t.Errorf("fill without useHttpPath = %v, %v, want a failure and no password", got, err)
	}
}

// TestTheHelperGetsItsArgumentsThroughGitsShell runs a helper from a path
// holding a space and an apostrophe, with arguments holding both and a
// newline: each reaches the helper as written.
func TestTheHelperGetsItsArgumentsThroughGitsShell(t *testing.T) {
	needGit(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "my it's dir", "gitcred.test")
	if err := os.Mkdir(filepath.Dir(bin), 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	copyFile(t, exe, bin)
	args := []string{"a b", "it's", "l1\nl2"}
	ref, err := gitcred.NewHelperRef(bin, append([]string{"-test.run=^TestArgvHelperProcess$", "--"}, args...)...)
	if err != nil {
		t.Fatalf("Setup: NewHelperRef = %v", err)
	}
	record := filepath.Join(t.TempDir(), "argv.json")
	_, stderr, _ := runGit(t, command(t, t.Context(), ref, []string{envArgv + "=" + record}, "credential", "fill"),
		"protocol=https\nhost=forge.example\n\n")
	b, err := os.ReadFile(record)
	var got []string
	if err == nil {
		err = json.Unmarshal(b, &got)
	}
	if want := append(args, "get"); err != nil || !slices.Equal(got, want) {
		t.Errorf("the helper got %q, %v (%s), want %q", got, err, stderr, want)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	src, err := os.Open(from)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := dst.Close(); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

// TestACancelKillsGitsWholeProcessGroup cancels a git whose helper hangs:
// git and the helper, a grandchild through git's shell, both die, and Wait
// returns.
func TestACancelKillsGitsWholeProcessGroup(t *testing.T) {
	needGit(t)
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := command(t, ctx, helperRef(t, "^TestHangingHelperProcess$"), []string{envHang + "=" + pidFile}, "credential", "fill")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=forge.example\n\n")
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start = %v", err)
	}
	helper := awaitPid(t, pidFile)
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Errorf("Wait after the cancel = nil, want git killed")
	}
	for _, pid := range []int{cmd.Process.Pid, helper} {
		if !awaitGone(pid) {
			t.Errorf("process %d is still running after the cancel", pid)
		}
	}
}

// awaitPid polls for the pid the hanging helper writes, within gitWait: the
// helper is another process, so its file is the only effect to wait on.
func awaitPid(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(gitWait); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil {
			pid, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatalf("the helper's pid file holds %q", b)
			}
			return pid
		}
	}
	t.Fatalf("the helper wrote no pid within %v", gitWait)
	return 0
}

// awaitGone reports whether pid is gone or a zombie within gitWait: a killed
// grandchild waits for init to reap it.
func awaitGone(pid int) bool {
	for deadline := time.Now().Add(gitWait); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return true
		}
		if i := bytes.LastIndexByte(b, ')'); err == nil && i >= 0 && i+2 < len(b) && b[i+2] == 'Z' {
			return true
		}
	}
	return false
}
