package gitcred_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/gitcred"
)

// FuzzServe holds every block to two rules: what git reads back is either the
// whole answer, the word to stop, or nothing, and the app is asked only for a
// plain host and path.
func FuzzServe(f *testing.F) {
	for _, seed := range []string{
		"protocol=https\nhost=a.example\npath=o/r.git\n\n", "protocol=http\nhost=[::1]:80\n", "protocol=https\nhost=a.example:443\npath=a//b\n",
		"host=x\nhost=\nprotocol=https", "protocol=https\nhost=a.example\npath=..\n", "=\n==\nprotocol", "protocol=https\r\nhost=a.example\r\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		var out, diag strings.Builder
		asked := false
		err := gitcred.Serve(t.Context(), "get", strings.NewReader(in), &out, &diag, func(_ context.Context, a gitcred.Ask) (gitcred.Answer, bool, error) {
			asked = true
			if a.Host == "" || strings.ContainsAny(a.Host, "/@%\\ \n\r\x00") || strings.ContainsAny(a.Path, "%\\\n\r\x00") ||
				strings.HasPrefix(a.Path, "/") || strings.Contains("/"+a.Path+"/", "/../") {
				t.Errorf("the app was asked for %q", a)
			}
			return gitcred.Answer{Username: "u", Password: token}, true, nil
		})
		switch got := out.String(); {
		case err != nil && (got != "" || asked):
			t.Errorf("a failed read answered %q", got)
		case err == nil && asked && got != "username=u\npassword=token-1\n", err == nil && !asked && got != "quit=1\n":
			t.Errorf("asked %v, answered %q", asked, got)
		}
	})
}
