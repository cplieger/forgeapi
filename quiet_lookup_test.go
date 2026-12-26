package forgeapi_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// A read that worked leaves no warning in the log: the 404 of a route that
// asks what an owner is, or which product answers, is an answer.
func TestAReadThatWorkedWarnsNobody(t *testing.T) {
	const person, repo = "example-user", "example-user/example"
	gitea := func(product forgeapi.Product) func(*testing.T, forgeapi.Option) *forgeapi.Client {
		return func(t *testing.T, logged forgeapi.Option) *forgeapi.Client {
			f := giteatest.New(t, product)
			f.SetUser(&giteatest.User{ID: 42, Login: person})
			f.AddRepo(&giteatest.Repo{ID: 1, Owner: person, Name: "example", DefaultBranch: "main"})
			return f.Client(t, "token", logged)
		}
	}
	for _, test := range []struct {
		name   string
		family forgeapi.Family
		open   func(*testing.T, forgeapi.Option) *forgeapi.Client
	}{
		{name: "gitea", family: forgeapi.FamilyGitea, open: gitea(forgeapi.ProductGitea)},
		{name: "forgejo", family: forgeapi.FamilyGitea, open: gitea(forgeapi.ProductForgejo)},
		{name: "gitlab", family: forgeapi.FamilyGitLab, open: func(t *testing.T, logged forgeapi.Option) *forgeapi.Client {
			f := gitlabtest.New(t)
			f.SetUser(&gitlabtest.User{ID: 42, NamespaceID: 420, Username: person, Scopes: []string{"read_api"}})
			f.Add(gitlabtest.Namespace{ID: 420, Path: person, UserID: 42, Kind: forgeapi.OwnerUser})
			f.AddProject(&gitlabtest.Project{ID: 1, Path: repo, Name: "example", DefaultBranch: "main", Visibility: "private", AccessLevel: 50})
			return f.Client(t, "token", logged)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var log bytes.Buffer
			c := test.open(t, forgeapi.WithLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))))
			page, err := c.ListRepos(t.Context(), forgeapi.WithOwner(person))
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListRepos = %d repositories, %v, want 1", len(page.Items), err)
			}
			ref, err := forgeapi.RepoAt(test.family, repo)
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if _, err := c.ReadRepo(t.Context(), forgeapi.ByRef(ref)); err != nil {
				t.Fatalf("ReadRepo = %v", err)
			}
			if !strings.Contains(log.String(), "status=404") {
				t.Fatalf("Setup: the log holds no 404:\n%s", log.String())
			}
			noWarning(t, &log)
		})
	}
}

func noWarning(t *testing.T, log *bytes.Buffer) {
	t.Helper()
	for line := range strings.Lines(log.String()) {
		if strings.Contains(line, "level=WARN") {
			t.Errorf("what worked warned: %s", line)
		}
	}
}

// A connection that names no family asks for each in turn, and the 404 of one
// the instance is not of is an answer. An instance of none still warns.
func TestOpeningAnInstanceOfAnyFamilyWarnsNobody(t *testing.T) {
	open := func(t *testing.T, conn forgeapi.Connection, opts []forgeapi.Option) (*bytes.Buffer, error) {
		t.Helper()
		var log bytes.Buffer
		conn.Family, conn.Anonymous = forgeapi.FamilyUnknown, true
		c, err := forgeapi.Open(t.Context(), conn, append(opts, forgeapi.WithLogger(slog.New(slog.NewTextHandler(&log, nil))))...)
		if err == nil {
			c.Close()
		}
		return &log, err
	}
	for name, reach := range map[string]func() (forgeapi.Connection, []forgeapi.Option){
		"ghes":    githubtest.New(t, forgeapi.ProductGHES).Connection,
		"gitea":   giteatest.New(t, forgeapi.ProductGitea).Connection,
		"forgejo": giteatest.New(t, forgeapi.ProductForgejo).Connection,
	} {
		t.Run(name, func(t *testing.T) {
			conn, opts := reach()
			log, err := open(t, conn, opts)
			if err != nil {
				t.Fatalf("Open = %v", err)
			}
			noWarning(t, log)
		})
	}
	t.Run("of_none", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(srv.Close)
		log, err := open(t, forgeapi.Connection{WebBaseURL: srv.URL}, []forgeapi.Option{forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true)})
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeFamilyUndetected || strings.Count(log.String(), "level=WARN") != 1 || !strings.Contains(log.String(), "family=gitea") {
			t.Errorf("Open of an instance of no family = %v and logged %q, want %s and one warning, of the last family asked", err, log, forgeapi.CodeFamilyUndetected)
		}
	})
}
