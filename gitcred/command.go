package gitcred

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/systembin"
)

// HelperRef is a credential.helper value that runs an absolute helper
// command, as [NewHelperRef] builds it. The zero HelperRef names none, and
// [Command] refuses it.
type HelperRef struct {
	value string
}

// NewHelperRef builds the credential.helper value that runs bin with args,
// git's operation argument appended. bin must be absolute as given, and
// neither bin nor an argument may hold a NUL byte; either refusal is
// [forgeapi.CodeRequestInvalid]. git runs a value that starts with a slash
// through the shell as it is, and takes any other value as a helper name, so
// bin's first slash stays outside the quotes and the rest of bin and each
// argument are single-quoted: a space, an apostrophe or a newline in either
// reaches the helper as written.
func NewHelperRef(bin string, args ...string) (HelperRef, error) {
	rest, absolute := strings.CutPrefix(bin, "/")
	switch {
	case !absolute:
		return HelperRef{}, requestInvalid("the helper binary is not an absolute path")
	case strings.ContainsRune(bin, 0) || slices.ContainsFunc(args, func(a string) bool { return strings.ContainsRune(a, 0) }):
		return HelperRef{}, requestInvalid("the helper binary or one of its arguments holds a NUL byte")
	}
	var b strings.Builder
	b.WriteString("/" + shellQuote(rest))
	for _, a := range args {
		b.WriteString(" " + shellQuote(a))
	}
	return HelperRef{value: b.String()}, nil
}

// shellQuote is s single-quoted for a POSIX shell: an apostrophe closes the
// quote, is escaped and opens it again.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// commandWaitDelay bounds Wait once git has exited or been killed: os/exec
// then closes the pipes a descendant still holds, one that left git's process
// group or a hook's background job, so a reader of git's output ends.
const commandWaitDelay = 5 * time.Second

// guardedEnv is what [Command] sets over the environment git inherits: no
// terminal prompt, no askpass program, no protocol git allows only for a
// user's own command, no configuration injected through the environment, and
// git's ordinary pathspecs. An empty value is false or unset to git.
var guardedEnv = []string{
	"GIT_TERMINAL_PROMPT=0",
	"GIT_ASKPASS=",
	"SSH_ASKPASS=",
	"GIT_PROTOCOL_FROM_USER=0",
	"GIT_CONFIG_COUNT=",
	"GIT_CONFIG_PARAMETERS=",
	"GIT_LITERAL_PATHSPECS=",
	"GIT_GLOB_PATHSPECS=",
	"GIT_NOGLOB_PATHSPECS=",
	"GIT_ICASE_PATHSPECS=",
}

// Command builds the git command that runs args in dir against a connected
// forge, with helper as its only credential helper. It starts nothing.
//
// git is the image's own, from /usr/bin or /bin through go/systembin, never
// from PATH; where neither holds it, Command answers an error wrapping
// [systembin.ErrNotFound]. Before args it sets protocol.ext.allow=never,
// clears core.fsmonitor, and resets credential.helper to helper alone, so a
// helper from any configuration file is not asked. It sets GIT_TERMINAL_PROMPT
// to 0, empties GIT_ASKPASS and SSH_ASKPASS, which also keeps core.askPass
// from running, sets GIT_PROTOCOL_FROM_USER to 0, and clears GIT_CONFIG_COUNT,
// GIT_CONFIG_PARAMETERS and the four pathspec variables; every other variable
// is inherited, so the user and system configuration still load. Command adds
// no token to git's arguments or environment: the token reaches git through
// the helper alone. git runs in a session of its own, which makes it the
// leader of its process group: when ctx ends while it runs, the whole group is
// killed, hooks and helpers included, and Wait waits at most five seconds more
// for pipes a descendant still holds.
//
// Command refuses with [forgeapi.CodeRequestInvalid] the zero helper and a
// top-level -c or --config-env in args that names a key it sets or one that
// can undo a guard: credential.helper with any subsection, protocol.allow and
// every protocol.<name>.allow, core.fsmonitor, include.path,
// includeIf.<condition>.path and every alias. It reads them as git does: -c
// splits its operand at the first "=", --config-env at the last, in both of
// its spellings, and the section and key match whatever their ASCII case. The
// scan skips the operand of a top-level option that takes one and ends at the
// subcommand, whose own options it leaves alone. Name a concrete subcommand:
// an alias from the inherited configuration is the operator's. A repository's
// own hooks, filters and core.sshCommand still run, as git runs them for any
// command, so never pass untrusted text as a top-level option.
func Command(ctx context.Context, dir string, helper HelperRef, args ...string) (*exec.Cmd, error) {
	switch {
	case helper.value == "":
		return nil, requestInvalid("no credential helper was named")
	case loosens(args):
		return nil, requestInvalid("a top-level -c or --config-env names a key Command sets or guards")
	}
	git, err := systembin.Path("git")
	if err != nil {
		return nil, fmt.Errorf("gitcred: git is not in the image's system directories: %w", err)
	}
	argv := append([]string{
		"-c", "protocol.ext.allow=never",
		"-c", "core.fsmonitor=",
		"-c", "credential.helper=",
		"-c", "credential.helper=" + helper.value,
	}, args...)
	// argv[0] is an absolute path systembin found in a fixed system directory,
	// and every other element is one execve argument, never a shell's.
	cmd := exec.CommandContext(ctx, git, argv...) //nolint:gosec // G204: git comes from systembin's fixed directories; the consumer's arguments pass the guarded-key scan and reach git with no shell
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), guardedEnv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process) }
	cmd.WaitDelay = commandWaitDelay
	return cmd, nil
}

// killGroup kills p's process group, which p leads as its session's leader,
// so a hook, a helper or a transport git started dies with it. os/exec may call it once it has reaped
// p, when the id may name another process: a failed signal 0 reports that,
// os.ErrProcessDone among them, and sends nothing.
func killGroup(p *os.Process) error {
	if err := p.Signal(syscall.Signal(0)); err != nil {
		return err
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err != nil {
		return p.Kill()
	}
	return nil
}

// operandOptions are git's top-level options whose operand may be the next
// argument, which the guarded-key scan skips; -c and --config-env are read.
var operandOptions = map[string]bool{
	"-C": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
	"--attr-source": true, "--super-prefix": true, "--shallow-file": true,
}

// loosens reports whether a top-level -c or --config-env in args names a
// [guarded] key. The scan ends at the subcommand, the first argument that is
// not an option.
func loosens(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		var key string
		switch {
		case a == "-c" || a == "--config-env":
			if i++; i < len(args) {
				key = keyOf(args[i], a == "--config-env")
			}
		case strings.HasPrefix(a, "--config-env="):
			key = keyOf(strings.TrimPrefix(a, "--config-env="), true)
		case operandOptions[a]:
			i++
		case !strings.HasPrefix(a, "-"):
			return false
		}
		if guarded(key) {
			return true
		}
	}
	return false
}

// keyOf is the key an operand names: before its first "=" for -c, before
// its last for --config-env, whose value is an environment variable's name.
func keyOf(operand string, env bool) string {
	i := strings.IndexByte(operand, '=')
	if env {
		i = strings.LastIndexByte(operand, '=')
	}
	if i < 0 {
		return operand
	}
	return operand[:i]
}

// guarded reports whether key is one [Command] sets or one that can undo a
// guard: an included file can set every guarded key again, an alias can
// carry its own -c, and a protocol's allow can make it "always", which
// GIT_PROTOCOL_FROM_USER does not limit. The section and the last key match
// by ASCII case, as git folds them; the subsection is not read, so
// credential..helper, an empty one, is a helper key too.
func guarded(key string) bool {
	section, rest, ok := strings.Cut(key, ".")
	if !ok {
		return false
	}
	name, scoped := rest, false
	if i := strings.LastIndexByte(rest, '.'); i >= 0 {
		name, scoped = rest[i+1:], true
	}
	name = transport.FoldASCII(name)
	switch transport.FoldASCII(section) {
	case "alias":
		return true
	case "credential":
		return name == "helper"
	case "protocol":
		return name == "allow"
	case "core":
		return !scoped && name == "fsmonitor"
	case "include", "includeif":
		return name == "path"
	}
	return false
}

func requestInvalid(message string) error {
	return link.ErrorOf(transport.Local(forgeapi.CodeRequestInvalid, message))
}

func connectionInvalid(message string) error {
	return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, message))
}
