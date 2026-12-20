package actions_test

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
)

// Expected values: Error.Anonymous's godoc: an extension function's refusal
// of its own arguments is an error of the client it was called with.

// A scope's stored refusal is answered per call: each call's error is its own
// copy carrying the posture of the client it was called on, and a missing
// scope is refused the same way.
func TestAScopesRefusalIsEachCallsOwn(t *testing.T) {
	f := holding(t, forgeapi.ProductGitHubCom)
	anonymous, credentialed := f.Client(t, ""), f.Client(t, token)
	scope := actions.RepoVariables(forgeapi.RepoRef{})
	read := func(client *forgeapi.Client, anonymous bool) *forgeapi.Error {
		t.Helper()
		_, _, err := actions.ReadVariable(t.Context(), client, &scope, "USERNAME")
		fe, ok := errors.AsType[*forgeapi.Error](err)
		if !ok || fe.Code != forgeapi.CodeRepoRefInvalid || fe.Anonymous != anonymous {
			t.Fatalf("ReadVariable in a scope of no repository = %v, want %q with Anonymous %v", err, forgeapi.CodeRepoRefInvalid, anonymous)
		}
		return fe
	}
	for _, client := range []struct {
		c         *forgeapi.Client
		anonymous bool
	}{{anonymous, true}, {credentialed, false}, {anonymous, true}} {
		first := read(client.c, client.anonymous)
		code := first.Code
		first.Code, first.Anonymous = "edited", !client.anonymous
		if second := read(client.c, client.anonymous); second == first || second.Code != code {
			t.Errorf("a second call on one scope answered code %q (the same error %v), want %q in an error of its own", second.Code, second == first, code)
		}
	}
	_, err := actions.ListVariables(t.Context(), anonymous, nil)
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || !fe.Anonymous {
		t.Errorf("ListVariables with no scope on an anonymous client = %v, want a *forgeapi.Error with Anonymous true", err)
	}
}
