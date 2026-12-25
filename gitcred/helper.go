package gitcred

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

var (
	errAnswerUnwritten = errors.New("gitcred: the credential could not be written to git")
	errReasonUnwritten = errors.New("gitcred: the reason could not be written to git")
	errAnswerUnusable  = errors.New("the stored credential cannot be handed to git")
)

// Ask is the repository git wants a credential for. Every part is git's
// word, so whoever may run git chooses it.
type Ask struct {
	Scheme string // "https" or "http"
	Host   string // in small letters, with its port where that is not the scheme's own
	Path   string // such as "owner/repo.git"; empty where git did not send it
}

// Answer is the credential for one [Ask].
type Answer struct { //nolint:govet // fieldalignment: in reading order
	Password masked.Secret
	Username string    // see [Username]
	Expires  time.Time // zero where it has no end
}

// Find answers an [Ask], usually by asking the running app. The address is no
// proof of anything: the app decides which connections this caller may use.
// false means that it has nothing for this address, and git goes on to its
// other helpers. An error stops git, and whoever ran git reads its text, so
// write it for a person and put nothing of the failure's own text in it.
type Find func(ctx context.Context, ask Ask) (Answer, bool, error)

// Serve answers one git invocation: action is git's operation argument, in its
// attribute block, out what git reads back, diag one line for a person. Only
// "get" asks find; git's "store" and "erase" change nothing, since the app
// keeps its own credentials. Serve fails only where in is longer than 64 KiB
// or cannot be read, ctx has ended, or a write fails.
func Serve(ctx context.Context, action string, in io.Reader, out, diag io.Writer, find Find) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if action != "get" {
		return nil
	}
	attrs, err := readAttributes(in)
	if err != nil {
		return err
	}
	ask, refused := askOf(attrs)
	if refused != "" {
		return stop(out, diag, "git's "+refused+" is not one this helper accepts")
	}
	a, found, err := find(ctx, ask)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err == nil && !found:
		return nil
	case err == nil && !a.usable():
		err = errAnswerUnusable
	}
	if err != nil {
		return stop(out, diag, err.Error())
	}
	lines := "username=" + a.Username + "\npassword=" + a.Password.Reveal() + "\n"
	if !a.Expires.IsZero() {
		lines += "password_expiry_utc=" + strconv.FormatInt(a.Expires.Unix(), 10) + "\n"
	}
	if _, err := io.WriteString(out, lines); err != nil {
		return errAnswerUnwritten
	}
	return nil
}

// usable refuses a value with a line end, which would write further
// attributes, a url among them, which git reads as the credential's origin.
func (a *Answer) usable() bool {
	return a.Username != "" && !a.Password.IsZero() && !strings.ContainsAny(a.Username+a.Password.Reveal(), "\n\r\x00")
}

// stop tells the person why and git to ask nobody else.
func stop(out, diag io.Writer, reason string) error {
	if _, err := io.WriteString(diag, "git credential helper: "+transport.Own(reason).String()+"\n"); err != nil {
		return errReasonUnwritten
	}
	if _, err := io.WriteString(out, "quit=1\n"); err != nil {
		return errAnswerUnwritten
	}
	return nil
}

// Username is the name family's git server takes beside a token: a fixed one
// on GitHub and GitLab, the account's own on Gitea and Forgejo.
func Username(family forgeapi.Family, account string) string {
	switch family {
	case forgeapi.FamilyGitHub:
		return "x-access-token"
	case forgeapi.FamilyGitLab:
		return "oauth2"
	case forgeapi.FamilyGitea, forgeapi.FamilyUnknown:
	}
	return account
}
