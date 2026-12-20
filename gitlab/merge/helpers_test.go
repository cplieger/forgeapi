package merge_test

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// Expected values: the car states and places are GitLab's own rules in
// ee/app/models/merge_trains/car.rb:13-14,86-90,172-201 and
// app/models/concerns/ci/has_status.rb:9-26; the routes and answers are
// ee/lib/api/merge_trains.rb:17-184, ee/lib/api/entities/merge_trains/car.rb
// and lib/api/helpers.rb:643-647, all at v19.6.3-ee, which the fake
// reproduces line by line.

const (
	projectID = 7
	token     = "glpat-example"
	head      = "0123456789abcdef0123456789abcdef01234567"
	main      = "main"
	metadata  = "GET /metadata"
)

var (
	project = forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/app"}
	joined  = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
)

// trained is a fake GitLab holding group/app, its merge trains on where
// trains is set, with mrs.
func trained(t *testing.T, trains bool, mrs ...gitlabtest.MergeRequest) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.AddProject(&gitlabtest.Project{ID: projectID, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40, MergeTrains: trains})
	for i := range mrs {
		f.MergeRequests.Add(projectID, &mrs[i])
	}
	return f
}

// opened is open merge request iid into branch at head.
func opened(iid int, branch string) gitlabtest.MergeRequest {
	return gitlabtest.MergeRequest{
		IID: iid, Title: "change " + strconv.Itoa(iid), State: "opened", SourceBranch: "topic-" + strconv.Itoa(iid),
		TargetBranch: branch, HeadSHA: head, Mergeable: true, PipelineStatus: "SUCCESS",
	}
}

// sent is the routes f received after the first from, but the version
// read the first exchange under the package's floor sends
// (TestTheFirstReadReadsTheVersionOnce pins it).
func sent(f *gitlabtest.Fake, from int) []string {
	var out []string
	for _, r := range f.Requests()[from:] {
		if r.Route != metadata {
			out = append(out, r.Route)
		}
	}
	return out
}

// query is the query of the last request f received on route.
func query(f *gitlabtest.Fake, route string) string {
	for _, r := range slices.Backward(f.Requests()) {
		if r.Route == route {
			return r.Query
		}
	}
	return ""
}

// posts counts the writes f received after the first from.
func posts(f *gitlabtest.Fake, from int) int {
	n := 0
	for _, r := range sent(f, from) {
		if strings.HasPrefix(r, "POST ") {
			n++
		}
	}
	return n
}

// asError is err as a *forgeapi.Error. Any other error, nil included, is
// reported and answers a zero Error, so the case's later checks still run.
func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v (%T), want a *forgeapi.Error", err, err)
		return &forgeapi.Error{}
	}
	return e
}
