package security_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

// Expected values: the findings documents' answers are GitLab's own rules
// at v19.6.3-ee (ee/app/graphql/types/vulnerability_type.rb,
// ee/app/graphql/resolvers/vulnerabilities_resolver.rb:234,
// lib/gitlab/graphql/authz/granular_scope_authorization.rb:68-71,
// ee/lib/api/vulnerabilities.rb:25-57, lib/api/api.rb:156-157) and
// graphql-ruby 2.6.10's static validation errors, which the fake
// reproduces; each case names the GitLab answer it stands for.

const (
	token    = "glpat-example"
	metadata = "GET /metadata"
	document = "POST /graphql"
)

var (
	project  = forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/app"}
	detected = time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
)

// instance is a fake GitLab holding group/app, id 7, inside group "group",
// with vs.
func instance(t *testing.T, vs ...gitlabtest.Vulnerability) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.Add(gitlabtest.Namespace{ID: 3, Path: "group", Name: "group", Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: 7, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40})
	for i := range vs {
		f.Security.Add(&vs[i])
	}
	return f
}

// sast is a detected SAST finding in path at severity.
func sast(path, severity string) gitlabtest.Vulnerability {
	return gitlabtest.Vulnerability{
		Project: path, Title: "SQL injection", Severity: severity, State: "DETECTED", ReportType: "SAST",
		Scanner: "Semgrep", PrimaryID: "CWE-89", PrimaryName: "CWE-89", File: "app/db.go", StartLine: 12, EndLine: 14,
		DetectedAt: detected,
	}
}

// documents is the findings documents f received after the first from.
func documents(f *gitlabtest.Fake, from int) []gitlabtest.Request {
	var out []gitlabtest.Request
	for _, r := range f.Requests()[from:] {
		if r.Route == document {
			out = append(out, r)
		}
	}
	return out
}

// sentQuery is a document request's text.
func sentQuery(t *testing.T, r gitlabtest.Request) string {
	t.Helper()
	var body struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatalf("the document body %q: %v", r.Body, err)
	}
	return body.Query
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

// reportTypes is the reportType list a document sends.
func reportTypes(query string) string {
	_, rest, _ := strings.Cut(query, "reportType: [")
	list, _, _ := strings.Cut(rest, "]")
	return list
}

// fmtAll is every field of v, nested ones included.
func fmtAll(v any) string { return fmt.Sprintf("%+v", v) }

var classNames = map[security.Class]string{security.ClassCode: "code", security.ClassDependency: "dependency", security.ClassSecret: "secret"}
