package gitcred_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/go/core/masked"
)

var token = masked.NewSecret("token-1")

func serve(t *testing.T, action, in string, find gitcred.Find) (out, diag string) {
	t.Helper()
	var o, d strings.Builder
	if err := gitcred.Serve(t.Context(), action, strings.NewReader(in), &o, &d, find); err != nil {
		t.Fatalf("Serve = %v", err)
	}
	return o.String(), d.String()
}

func TestGetAnswersWhatTheAppFound(t *testing.T) {
	ends := time.Unix(1_800_000_000, 0)
	for _, test := range []struct {
		name, in string
		want     gitcred.Ask
	}{
		{"host_and_path", "protocol=https\nhost=GitHub.com\npath=a/b.git\n\n", gitcred.Ask{Scheme: "https", Host: "github.com", Path: "a/b.git"}},
		{"no_path", "protocol=https\nhost=github.com:443\n", gitcred.Ask{Scheme: "https", Host: "github.com"}},
		{"a_port_of_its_own", "protocol=http\nhost=git.example:3000\n", gitcred.Ask{Scheme: "http", Host: "git.example:3000"}},
		{"ipv6", "protocol=https\nhost=[2001:DB8::1]:8443\n", gitcred.Ask{Scheme: "https", Host: "[2001:db8::1]:8443"}},
		{"the_last_of_two_decides", "protocol=https\nhost=a.example\nhost=b.example\n", gitcred.Ask{Scheme: "https", Host: "b.example"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got gitcred.Ask
			out, diag := serve(t, "get", test.in, func(_ context.Context, a gitcred.Ask) (gitcred.Answer, bool, error) {
				got = a
				return gitcred.Answer{Username: "x-access-token", Password: token, Expires: ends}, true, nil
			})
			if got != test.want {
				t.Errorf("asked for %+v, want %+v", got, test.want)
			}
			if want := "username=x-access-token\npassword=token-1\npassword_expiry_utc=1800000000\n"; out != want || diag != "" {
				t.Errorf("answered %q and %q, want %q and nothing", out, diag, want)
			}
		})
	}
}

func TestNothingForTheAddressLetsGitGoOn(t *testing.T) {
	out, diag := serve(t, "get", "protocol=https\nhost=other.example\n", func(context.Context, gitcred.Ask) (gitcred.Answer, bool, error) {
		return gitcred.Answer{}, false, nil
	})
	if out != "" || diag != "" {
		t.Errorf("answered %q and %q, want nothing", out, diag)
	}
}

func TestAReasonStopsGit(t *testing.T) {
	answer := func(a gitcred.Answer, err error) gitcred.Find {
		return func(context.Context, gitcred.Ask) (gitcred.Answer, bool, error) { return a, true, err }
	}
	const in = "protocol=https\nhost=a.example\n"
	for _, test := range []struct {
		find          gitcred.Find
		name, in, say string
	}{
		{name: "the_apps_reason_on_one_line", in: in, find: answer(gitcred.Answer{}, errors.New("sign in to a.example again\nquit=0")), say: "sign in to a.example again"},
		{name: "a_line_end_in_the_name", in: in, find: answer(gitcred.Answer{Username: "a\nurl=https://evil.example", Password: token}, nil), say: "cannot be handed to git"},
		{name: "a_line_end_in_the_token", in: in, find: answer(gitcred.Answer{Username: "a", Password: masked.NewSecret("t\nhost=evil.example")}, nil), say: "cannot be handed to git"},
		{name: "no_token", in: in, find: answer(gitcred.Answer{Username: "a"}, nil), say: "cannot be handed to git"},
	} {
		t.Run(test.name, func(t *testing.T) {
			out, diag := serve(t, "get", test.in, test.find)
			if out != "quit=1\n" || !strings.Contains(diag, test.say) || strings.Count(diag, "\n") != 1 {
				t.Errorf("answered %q and %q, want quit=1 and one line with %q", out, diag, test.say)
			}
		})
	}
}

func TestAnAddressGitShouldNotSendIsNeverAskedFor(t *testing.T) {
	for _, in := range []string{
		"host=a.example\n", "protocol=ssh\nhost=a.example\n", "protocol=https\n", "protocol=https\nhost=a b\n",
		"protocol=https\nhost=a.example:0\n", "protocol=https\nhost=a.example:99999\n", "protocol=https\nhost=me@a.example\n",
		"protocol=https\nhost=[::1%25eth0]\n", "protocol=https\nhost=b\u00fccher.example\n",
		"protocol=https\nhost=a.example\npath=a/../b\n", "protocol=https\nhost=a.example\npath=a%2Fb\n", "protocol=https\nhost=a.example\npath=a\\b\n",
	} {
		out, diag := serve(t, "get", in, func(context.Context, gitcred.Ask) (gitcred.Answer, bool, error) {
			t.Errorf("%q reached the app", in)
			return gitcred.Answer{}, false, nil
		})
		if out != "quit=1\n" || diag == "" {
			t.Errorf("%q answered %q and %q, want quit=1 and a reason", in, out, diag)
		}
	}
}

func TestStoreAndEraseAskNothing(t *testing.T) {
	for _, action := range []string{"store", "erase", "capability", ""} {
		out, diag := serve(t, action, "protocol=https\nhost=a.example\nusername=u\npassword=p\n", nil)
		if out != "" || diag != "" {
			t.Errorf("%s answered %q and %q, want nothing", action, out, diag)
		}
	}
}

func TestServeRefusesTooMuchAndAnEndedContext(t *testing.T) {
	if err := gitcred.Serve(t.Context(), "get", strings.NewReader(strings.Repeat("a=b\n", 1<<15)), nil, nil, nil); err == nil {
		t.Error("128 KiB of attributes were read")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := gitcred.Serve(ctx, "get", strings.NewReader(""), nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("an ended context answered %v", err)
	}
}

func TestUsername(t *testing.T) {
	for family, want := range map[forgeapi.Family]string{
		forgeapi.FamilyGitHub: "x-access-token", forgeapi.FamilyGitLab: "oauth2", forgeapi.FamilyGitea: "ann",
	} {
		if got := gitcred.Username(family, "ann"); got != want {
			t.Errorf("Username(%v) = %q, want %q", family, got, want)
		}
	}
}

// TestHelperProcess is the program git starts in TestARealGitAsks.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GITCRED_TEST_HELPER") != "1" {
		t.Skip("only as git's helper")
	}
	err := gitcred.Serve(t.Context(), os.Args[len(os.Args)-1], os.Stdin, os.Stdout, os.Stderr,
		func(_ context.Context, a gitcred.Ask) (gitcred.Answer, bool, error) {
			switch a.Path {
			case "mine/repo.git":
				return gitcred.Answer{Username: "x-access-token", Password: token}, true, nil
			case "ended/repo.git":
				return gitcred.Answer{}, false, errors.New("sign in to " + a.Host + " again")
			}
			return gitcred.Answer{}, false, nil
		})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(0) // the test framework's own lines would reach git
}

func TestARealGitAsks(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	for path, want := range map[string]string{
		"mine/repo.git": "password=token-1", "ended/repo.git": "sign in to a.example again", "other/repo.git": "terminal prompts disabled",
	} {
		cmd := exec.CommandContext(t.Context(), git, "-c", "credential.helper=", "-c", "credential.useHttpPath=true",
			"-c", "credential.helper=!'"+os.Args[0]+"' -test.run=^TestHelperProcess$ --", "credential", "fill")
		cmd.Env = append(os.Environ(), "GITCRED_TEST_HELPER=1", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "LC_ALL=C")
		cmd.Stdin = strings.NewReader("protocol=https\nhost=a.example\npath=" + path + "\n\n")
		got, _ := cmd.CombinedOutput()
		if !strings.Contains(string(got), want) {
			t.Errorf("git for %s said %q, want %q", path, got, want)
		}
	}
}
