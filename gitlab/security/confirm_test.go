package security_test

import (
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

// GET /vulnerabilities/:id finds the record before it checks access
// (ee/lib/api/vulnerabilities.rb:25-27, ee/lib/api/helpers/vulnerabilities_helpers.rb:6-14),
// a missing one answering 404 (lib/api/api.rb:156-157), and spells the
// state in lower case (ee/lib/api/entities/vulnerability.rb:10).
func TestConfirmFindingTellsOpenClosedAndGone(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		want        security.Presence
		gone        bool
	}{
		{name: "detected", state: "DETECTED", want: security.PresenceOpen},
		{name: "confirmed", state: "CONFIRMED", want: security.PresenceOpen},
		{name: "resolved", state: "RESOLVED", want: security.PresenceClosed},
		{name: "dismissed", state: "DISMISSED", want: security.PresenceClosed},
		{name: "deleted", state: "DETECTED", gone: true, want: security.PresenceGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := sast(project.Selector, "HIGH")
			v.ID, v.State = 41, tc.state
			f := instance(t, v)
			if tc.gone {
				f.Security.Delete(41)
			}
			got, err := security.ConfirmFinding(t.Context(), f.Client(t, token), "gid://gitlab/Vulnerability/41")
			if err != nil || got != tc.want {
				t.Errorf("ConfirmFinding = (%v, %v), want %v", got, err, tc.want)
			}
			if n := f.Sent("GET /vulnerabilities/41"); n != 1 {
				t.Errorf("sent the read %d times, want once", n)
			}
		})
	}
}

func TestConfirmFindingKeepsAFindingThatReopenedMidWalk(t *testing.T) {
	v := sast(project.Selector, "HIGH")
	v.ID, v.State = 42, "RESOLVED"
	f := instance(t, sast(project.Selector, "LOW"), v)
	f.Security.SetPageSize(1)
	f.Security.AfterPage = func(page int) {
		if page == 0 {
			f.Security.Set(42, "DETECTED")
		}
	}
	c := f.Client(t, token)
	walk, err := security.ListFindings(t.Context(), c, security.ProjectScope(project), security.ClassCode, nil)
	if err != nil {
		t.Fatalf("ListFindings = %v", err)
	}
	for _, item := range walk.Items {
		if item.ID == "gid://gitlab/Vulnerability/42" {
			t.Fatalf("the walk read finding 42, want it read before it reopened")
		}
	}
	if got, err := security.ConfirmFinding(t.Context(), c, "gid://gitlab/Vulnerability/42"); err != nil || got != security.PresenceOpen {
		t.Errorf("ConfirmFinding = (%v, %v), want open", got, err)
	}
}

func TestConfirmFindingKeepsAnAccessErrorApartFromADeparture(t *testing.T) {
	v := sast(project.Selector, "HIGH")
	v.ID, v.Hidden = 43, true
	f := instance(t, v)
	got, err := security.ConfirmFinding(t.Context(), f.Client(t, token), "gid://gitlab/Vulnerability/43")
	if e := asError(t, err); e.Kind != forgeapi.KindForbidden || got != security.PresenceUnknown {
		t.Errorf("ConfirmFinding = (%v, %v), want unknown and a forbidden error", got, e)
	}
}

func TestConfirmFindingRefusesAnIDOfAnotherForm(t *testing.T) {
	f := instance(t)
	c := f.Client(t, token)
	for _, id := range []string{"", "41", "gid://gitlab/Vulnerability/", "gid://gitlab/Vulnerability/0", "gid://gitlab/Vulnerability/041", "gid://gitlab/Issue/41", "gid://gitlab/Vulnerability/4/1", "gid://gitlab/Vulnerability/" + strconv.Itoa(-1)} {
		if _, err := security.ConfirmFinding(t.Context(), c, id); asError(t, err).Code != forgeapi.CodeRequestInvalid {
			t.Errorf("ConfirmFinding(%q) = %v, want request invalid", id, err)
		}
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}
