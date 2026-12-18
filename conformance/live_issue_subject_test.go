package conformance

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// namedIssue is the issue a named live subject's issue variable names in
// these cases, a number the offline fixtures never address.
const namedIssue = 16

// readIssue is the read case built on the live subject's issue.
const readIssue = "Client.ReadIssue"

// issueInstance serves the issue read's fixture readdressed to repo and
// number, and points the live lane's URL and token for the product at it.
func issueInstance(t *testing.T, p spec.Product, repo string, number int) *recorder {
	t.Helper()
	f, err := loadFixture(p, readIssue)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	canonical := canonicalSubject(p)
	issue := "/issues/" + strconv.Itoa(canonical.issue.Number)
	for i := range f.Routes {
		path := strings.Replace(f.Routes[i].Path, "/repos/"+canonical.repo.Selector+"/", "/repos/"+repo+"/", 1)
		if head, ok := strings.CutSuffix(path, issue); ok {
			path = head + "/issues/" + strconv.Itoa(number)
		}
		f.Routes[i].Path = path
	}
	liveVersionTwice(&f)
	srv, rec := newFixtureServer(t, p, f)
	t.Setenv(liveVar(p, "URL"), srv.URL)
	t.Setenv(liveVar(p, "TOKEN"), "conformance-placeholder")
	return rec
}

// issuesRequested are the issue numbers the instance was asked for.
func issuesRequested(rec *recorder) []string {
	var out []string
	for _, req := range rec.since(0) {
		_, rest, found := strings.Cut(req.path, "/issues/")
		if !found {
			continue
		}
		number, _, _ := strings.Cut(rest, "/")
		out = append(out, number)
	}
	return out
}

// unsetLiveVar removes one of the live lane's variables for the rest of the
// case, whatever the environment the suite runs in set it to.
func unsetLiveVar(t *testing.T, p spec.Product, name string) {
	t.Helper()
	t.Setenv(liveVar(p, name), "")
	if err := os.Unsetenv(liveVar(p, name)); err != nil {
		t.Fatalf("Setup: unsetting %s: %v", liveVar(p, name), err)
	}
}

// runReadLive drives one read case through the live lane and reports whether
// it skipped.
func runReadLive(t *testing.T, p spec.Product, method string) (skipped bool) {
	t.Helper()
	e := requireEntry(t, p, method)
	op, ok := operationFor(method)
	if !ok || op.mutation {
		t.Fatalf("Setup: the contract declares no read case for %s", method)
	}
	t.Run("live", func(t *testing.T) {
		defer func() { skipped = t.Skipped() }()
		runLive(t, e, op)
	})
	return skipped
}

// A lane that names its issue has the issue read address that number.
func TestALiveReadOfOneIssueAddressesTheIssueTheLaneNames(t *testing.T) {
	p := spec.Gitea
	rec := issueInstance(t, p, selector, namedIssue)
	t.Setenv(liveVar(p, "REPO"), selector)
	t.Setenv(liveVar(p, "ISSUE"), strconv.Itoa(namedIssue))

	if skipped := runReadLive(t, p, readIssue); skipped {
		t.Fatalf("%s on %s skipped with %s naming %d, want it run", readIssue, p, liveVar(p, "ISSUE"), namedIssue)
	}
	got := issuesRequested(rec)
	if want := []string{strconv.Itoa(namedIssue)}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s on %s addressed issue(s) %v [%s], want %v, the one %s names", readIssue, p, got, strings.Join(rec.requests(), ", "), want, liveVar(p, "ISSUE"))
	}
}

// No default project vouches for an issue at any number, so with the issue
// variable unset the read skips before any request, on a named subject and
// on the default one.
func TestALiveReadOfOneIssueSkipsWhereTheLaneNamesNone(t *testing.T) {
	p := spec.Gitea
	for name, repo := range map[string]string{"named_subject": selector, "default_subject": ""} {
		t.Run(name, func(t *testing.T) {
			rec := issueInstance(t, p, selector, canonicalSubject(p).issue.Number)
			if repo == "" {
				unsetLiveVar(t, p, "REPO")
			} else {
				t.Setenv(liveVar(p, "REPO"), repo)
			}
			unsetLiveVar(t, p, "ISSUE")

			if skipped := runReadLive(t, p, readIssue); !skipped {
				t.Errorf("%s on %s ran with %s unset, want it skipped", readIssue, p, liveVar(p, "ISSUE"))
			}
			if n := rec.count(); n != 0 {
				t.Errorf("the instance received %d request(s) [%s], want none", n, strings.Join(rec.requests(), ", "))
			}
		})
	}
}

// liveSetupCase names, in a child process of this test binary, the read case
// the child drives through the live lane; it is unset in the run the suite
// makes.
const liveSetupCase = "FORGEAPI_CONFORMANCE_LIVE_SETUP_CASE"

// liveRequestsLine opens the line on which a child reports how many requests
// its instance received.
const liveRequestsLine = "the instance received requests: "

// childEnviron is the environment of a child run of this test binary: every
// live lane variable removed, so the child reads only the ones its case sets,
// and the race detector's exit sleep (one second by default) turned off,
// keeping any other GORACE option.
func childEnviron(environ []string) []string {
	var out []string
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "FORGEAPI_LIVE_") {
			out = append(out, kv)
		}
	}
	return append(out, "GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
}

// An issue variable that is set and names no positive number fails the read's
// setup before any request rather than skipping it. A failed setup ends its
// whole test, so each case runs in a child process of this test binary, whose
// output and exit status are what the lane itself would see.
func TestALiveReadOfOneIssueFailsItsSetupOnAMalformedNumber(t *testing.T) {
	p := spec.Gitea
	if os.Getenv(liveSetupCase) == readIssue {
		rec := issueInstance(t, p, selector, namedIssue)
		runReadLive(t, p, readIssue)
		t.Logf("%s%d", liveRequestsLine, rec.count())
		return
	}
	for name, raw := range map[string]string{"not_a_number": "sixteen", "zero": "0", "negative": "-3"} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0],
				"-test.run=^TestALiveReadOfOneIssueFailsItsSetupOnAMalformedNumber$", "-test.v")
			cmd.Env = append(childEnviron(os.Environ()),
				liveSetupCase+"="+readIssue, liveVar(p, "REPO")+"="+selector, liveVar(p, "ISSUE")+"="+raw)
			out, err := cmd.CombinedOutput()
			text := string(out)
			if _, failed := errors.AsType[*exec.ExitError](err); !failed {
				t.Fatalf("%s with %s=%q = exit %v, want the case to fail its setup:\n%s", readIssue, liveVar(p, "ISSUE"), raw, err, text)
			}
			if strings.Contains(text, "--- SKIP") {
				t.Errorf("%s with %s=%q skipped, want its setup to fail:\n%s", readIssue, liveVar(p, "ISSUE"), raw, text)
			}
			for _, want := range []string{
				"--- FAIL: TestALiveReadOfOneIssueFailsItsSetupOnAMalformedNumber/live",
				liveVar(p, "ISSUE") + " = " + strconv.Quote(raw),
				liveRequestsLine + "0",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("%s with %s=%q printed no %q:\n%s", readIssue, liveVar(p, "ISSUE"), raw, want, text)
				}
			}
		})
	}
}

// A live owner case resolves the namespace the lane's repository sits in on
// each product, a group path on GitLab, and the canonical login offline.
func TestALiveOwnerCaseResolvesTheNamespaceOfTheLanesRepository(t *testing.T) {
	for _, test := range []struct {
		product spec.Product
		repo    string
		want    string
	}{
		{spec.GitHub, "cplieger-bot/forgeapi-sandbox", "cplieger-bot"},
		{spec.GitLab, "forgeapi-live/nested/sandbox", "forgeapi-live/nested"},
		{spec.Gitea, "forgeapi-live/sandbox", "forgeapi-live"},
		{spec.Forgejo, "forgeapi-live/sandbox", "forgeapi-live"},
	} {
		t.Run(string(test.product), func(t *testing.T) {
			t.Setenv(liveVar(test.product, "REPO"), test.repo)
			if got := liveSubject(test.product).owner; got != test.want {
				t.Errorf("the live subject on %s under the repository %q resolves owner %q, want %q", test.product, test.repo, got, test.want)
			}
			if got := canonicalSubject(test.product).owner; got != owner {
				t.Errorf("the offline subject on %s resolves owner %q, want %q, the login every fixture carries", test.product, got, owner)
			}
		})
	}
}
