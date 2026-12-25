package forgeapi_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

// TestAPersonLookedUpAsAnOrganizationWarnsNobody holds that the 404 of a
// lookup, which the next route or the caller takes up, is no warning in the
// log: it comes with every read of a personal account.
func TestAPersonLookedUpAsAnOrganizationWarnsNobody(t *testing.T) {
	f := giteatest.New(t, forgeapi.ProductForgejo)
	f.SetUser(&giteatest.User{ID: 42, Login: "example-user"})
	f.AddRepo(&giteatest.Repo{ID: 1, Owner: "example-user", Name: "example", DefaultBranch: "main"})
	var log bytes.Buffer
	c := f.Client(t, "token", forgeapi.WithLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	page, err := c.ListRepos(t.Context(), forgeapi.WithOwner("example-user"))
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListRepos = %d repositories, %v, want 1", len(page.Items), err)
	}
	if text := log.String(); !strings.Contains(text, "status=404") || strings.Contains(text, "level=WARN") {
		t.Errorf("the log = %s\nwant the 404 of the organization route, and no warning", text)
	}
}
