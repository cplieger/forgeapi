package conformance

import (
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// readFixes is what a live read fixes beyond the table, by product and the
// instance's web base: a cell the row states per host, which a differs in
// shape row leaves the lane no other way to hold. Each is a statement about
// every row of the answer, so liveCellFailures holds it on each row as rows.
var readFixes = map[string]func(p spec.Product, base string) map[string]any{
	"Client.ListPRs": dotcomDirectCancel("Items[]."),
	"Client.ReadPR":  dotcomDirectCancel(""),
}

// dotcomDirectCancel fixes the DirectCancel answer GitLab's ListPRs and
// ReadPR rows state for gitlab.com, no with request_invalid, under prefix.
func dotcomDirectCancel(prefix string) func(spec.Product, string) map[string]any {
	return func(p spec.Product, base string) map[string]any {
		if u, err := url.Parse(base); p != spec.GitLab || err != nil || u.Hostname() != "gitlab.com" {
			return nil
		}
		return map[string]any{
			prefix + "Action.DirectCancel":        forgeapi.SupportNo,
			prefix + "Action.DirectCancelRefusal": forgeapi.CodeRequestInvalid,
		}
	}
}

// gitlab.com answers a pull request read's DirectCancel no with
// request_invalid, read from the project and the host, so the live lane holds
// GitLab's ListPRs and ReadPR to that answer there and to none on a
// self-managed instance, whose project read decides; ListMyPRs reads no
// project and stays unknown everywhere.
func TestTheLiveLaneHoldsGitLabDotcomsDirectCancel(t *testing.T) {
	dotcom := forgeapi.ActionState{DirectCancel: forgeapi.SupportNo, DirectCancelRefusal: forgeapi.CodeRequestInvalid}
	unknown := forgeapi.ActionState{DirectCancel: forgeapi.SupportUnknown}
	answers := func(method string, a forgeapi.ActionState) any {
		pr := forgeapi.PullRequest{Action: a}
		if method == "Client.ListPRs" {
			return forgeapi.Page[forgeapi.PullRequest]{Items: []forgeapi.PullRequest{pr}}
		}
		return pr
	}
	for _, method := range []string{"Client.ListPRs", "Client.ReadPR"} {
		e := requireEntry(t, spec.GitLab, method)
		op, ok := operationFor(method)
		if !ok {
			t.Fatalf("Setup: the contract declares no case for %s", method)
		}
		for _, test := range []struct {
			base   string
			answer forgeapi.ActionState
			want   bool
		}{
			{"https://gitlab.com", dotcom, false},
			{"https://gitlab.com", unknown, true},
			{"https://gitlab.example", unknown, false},
			{"https://gitlab.example", dotcom, false},
		} {
			held := false
			for _, f := range liveCellFailures(e, op, answers(method, test.answer), nil, readFixes[method](spec.GitLab, test.base)) {
				held = held || strings.Contains(f, "Action.DirectCancel")
			}
			if held != test.want {
				t.Errorf("liveCellFailures over GitLab %s at %s answering DirectCancel %v: a DirectCancel failure = %t, want %t", method, test.base, test.answer.DirectCancel, held, test.want)
			}
		}
	}
	page := forgeapi.Page[forgeapi.PullRequest]{}
	e := requireEntry(t, spec.GitLab, "Client.ListPRs")
	op, _ := operationFor("Client.ListPRs")
	if f := liveCellFailures(e, op, page, nil, readFixes["Client.ListPRs"](spec.GitLab, "https://gitlab.com")); len(f) > 0 {
		t.Errorf("liveCellFailures over an empty GitLab ListPRs page at gitlab.com = %q, want none: no row states a cell", f)
	}
	e = requireEntry(t, spec.GitLab, "Client.ListMyPRs")
	op, _ = operationFor("Client.ListMyPRs")
	mine := forgeapi.Page[forgeapi.PullRequest]{Items: []forgeapi.PullRequest{{Action: dotcom}}}
	held := false
	for _, f := range liveCellFailures(e, op, mine, nil, nil) {
		held = held || strings.Contains(f, "Action.DirectCancel")
	}
	if !held {
		t.Errorf("liveCellFailures over GitLab ListMyPRs answering DirectCancel no = no DirectCancel failure, want one: its rows read no project")
	}
}
