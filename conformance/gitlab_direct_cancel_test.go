package conformance

import (
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// gitlab.com answers a pull request read's DirectCancel no with
// request_invalid, read from the project and the host, so the live lane
// holds no GitLab list or read to the unknown a self-managed project's read
// answers; ListMyPRs reads no project and stays unknown everywhere.
func TestTheLiveLaneTakesGitLabDotcomsDirectCancel(t *testing.T) {
	action := forgeapi.ActionState{DirectCancel: forgeapi.SupportNo, DirectCancelRefusal: forgeapi.CodeRequestInvalid}
	pr := forgeapi.PullRequest{Action: action}
	for method, got := range map[string]any{
		"Client.ListPRs": forgeapi.Page[forgeapi.PullRequest]{Items: []forgeapi.PullRequest{pr}},
		"Client.ReadPR":  pr,
	} {
		e := requireEntry(t, spec.GitLab, method)
		op, ok := operationFor(method)
		if !ok {
			t.Fatalf("Setup: the contract declares no case for %s", method)
		}
		for _, f := range liveCellFailures(e, op, got, nil) {
			if strings.Contains(f, "Action.DirectCancel") {
				t.Errorf("liveCellFailures over GitLab %s answering DirectCancel no = %q, want no DirectCancel failure", method, f)
			}
		}
	}
	e := requireEntry(t, spec.GitLab, "Client.ListMyPRs")
	op, _ := operationFor("Client.ListMyPRs")
	mine := forgeapi.Page[forgeapi.PullRequest]{Items: []forgeapi.PullRequest{pr}}
	held := false
	for _, f := range liveCellFailures(e, op, mine, nil) {
		held = held || strings.Contains(f, "Action.DirectCancel")
	}
	if !held {
		t.Errorf("liveCellFailures over GitLab ListMyPRs answering DirectCancel no = no DirectCancel failure, want one: its rows read no project")
	}
}
