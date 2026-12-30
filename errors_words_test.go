package forgeapi_test

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// TestAFailedCallHasTheSharedWords reads an account from a forge that answers
// badly, and from one that is gone: each failure has a sentence for a person and
// one word for the log, and neither names the forge.
func TestAFailedCallHasTheSharedWords(t *testing.T) {
	quiet := []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	whoami := func(prepare func(f *githubtest.Fake)) *forgeapi.Error {
		t.Helper()
		f := githubtest.New(t, forgeapi.ProductGHES)
		c := f.Client(t, "ghp_a-token", quiet...)
		prepare(f)
		_, err := c.Whoami(t.Context())
		fe, ok := errors.AsType[*forgeapi.Error](err)
		if !ok {
			t.Fatalf("Whoami = %v, want an *Error", err)
		}
		return fe
	}
	answer := func(status int, header http.Header) func(*githubtest.Fake) {
		return func(f *githubtest.Fake) { f.Answer("GET /user", status, header, `{"message":"a word of the forge"}`) }
	}
	for name, tc := range map[string]struct {
		prepare        func(*githubtest.Fake)
		sentence, word string
	}{
		"gone":              {(*githubtest.Fake).Close, "Nothing answers at the server's address and port.", "refused"},
		"a refused token":   {answer(http.StatusUnauthorized, nil), "The server does not accept the key or the sign-in.", ""},
		"not allowed":       {answer(http.StatusForbidden, nil), "The server does not allow this.", ""},
		"too many requests": {answer(http.StatusForbidden, http.Header{"Retry-After": {"60"}}), "The server asks for a pause, because too many requests came.", ""},
		"away":              {answer(http.StatusBadGateway, nil), "The server is not available at the moment.", ""},
	} {
		t.Run(name, func(t *testing.T) {
			fe := whoami(tc.prepare)
			if got := fe.Describe(); got != tc.sentence {
				t.Errorf("Describe = %q, want %q", got, tc.sentence)
			}
			if got := fe.CauseWord(); got != cmp.Or(tc.word, fe.Code, fe.Kind.String()) || !oneWord.MatchString(got) {
				t.Errorf("CauseWord = %q of %v, want a word such as %q", got, fe, tc.word)
			}
		})
	}
	for kind, want := range map[forgeapi.ErrorKind]string{
		forgeapi.KindForbidden: "The server does not allow this.", forgeapi.KindNotFound: "The server does not have what was asked for.", forgeapi.KindConflict: "The server refused the request.",
	} {
		if got := (&forgeapi.Error{Kind: kind, Status: http.StatusOK}).Describe(); got != want {
			t.Errorf("a document that refuses with %v says %q, want %q", kind, got, want)
		}
	}
	if got := (&forgeapi.Error{Kind: forgeapi.KindUnauthorized, Code: forgeapi.CodeReconnectRequired}).Describe(); got != "" {
		t.Errorf("a saved token that is over, with nothing sent, says %q", got)
	}
	local := &forgeapi.Error{Code: forgeapi.CodeCapabilityUnsupported}
	if local.Describe() != "" || local.CauseWord() != local.Code {
		t.Errorf("a refusal of the library's own says %q, %q, want its code alone", local.Describe(), local.CauseWord())
	}
	for _, code := range forgeapi.Codes() {
		if !oneWord.MatchString(code) {
			t.Errorf("the code %q is no word a log line takes", code)
		}
	}
}

// oneWord is what slogx and httpclient take for a cause.
var oneWord = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
