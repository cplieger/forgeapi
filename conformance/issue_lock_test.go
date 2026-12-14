package conformance

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// A Forgejo before 17 declares no issue lock route, measured on the API
// documents of its tags v15.0.9 and v16.0.5, so the lock and the unlock are
// refused on the capability once the document is read, with no request of
// their own.
func TestAForgejoBefore17RefusesTheLockWithNoRequestOfItsOwn(t *testing.T) {
	for method, write := range map[string]func(*forgeapi.Client) error{
		"Client.LockIssue": func(c *forgeapi.Client) error {
			return c.LockIssue(t.Context(), repoRef(spec.Forgejo), forgeapi.IssueRef{Number: issueNumber}, forgeapi.IssueLock{Reason: forgeapi.LockResolved})
		},
		"Client.UnlockIssue": func(c *forgeapi.Client) error {
			return c.UnlockIssue(t.Context(), repoRef(spec.Forgejo), forgeapi.IssueRef{Number: issueNumber})
		},
	} {
		t.Run(method, func(t *testing.T) {
			f, err := loadFixture(spec.Forgejo, method)
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			for i := range f.Routes {
				switch f.Routes[i].Path {
				case "/api/v1/version":
					f.Routes[i].Body = json.RawMessage(`{"version":"16.0.5+gitea-1.22.0"}`)
				case "/swagger.v1.json":
					f.Routes[i].Body = json.RawMessage(`{"swagger":"2.0","basePath":"/api/v1","info":{"title":"Forgejo API","version":"16.0.5+gitea-1.22.0"},"paths":{"/repos/{owner}/{repo}/actions/runs/{run_id}/logs":{"get":{}}}}`)
				}
			}
			client, rec := fixtureClient(t, spec.Forgejo, f)
			before := rec.count()
			err = write(client)
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != forgeapi.CodeCapabilityUnsupported || fe.Capability != forgeapi.CapLockIssues || fe.Status != 0 {
				t.Errorf("%s on Forgejo 16 = %v, want code %s on capability %s with no status: %s",
					method, err, forgeapi.CodeCapabilityUnsupported, forgeapi.CapLockIssues, verbAbsentBefore17)
			}
			for _, s := range rec.since(before) {
				if s.path != "/swagger.v1.json" {
					t.Errorf("%s on Forgejo 16 sent %s, want the API document read alone", method, s)
				}
			}
		})
	}
}
