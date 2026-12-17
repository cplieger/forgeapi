package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	resolveSHA     = "0123456789abcdef0123456789abcdef01234567"
	resolveParent1 = "1111111111111111111111111111111111111111"
	resolveParent2 = "2222222222222222222222222222222222222222"
)

// resolveWant is the commit every family's fake below answers.
var resolveWant = Commit{
	SHA: resolveSHA, Message: "Fix the reader\n\nThe body.", Author: "Ada",
	AuthoredAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	CommittedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	WebURL:      "https://forge.example/example/example/commit/" + resolveSHA,
	Parents:     []string{resolveParent1, resolveParent2},
}

func sameCommit(got, want *Commit) bool {
	return got.SHA == want.SHA && got.Message == want.Message && got.Author == want.Author &&
		got.AuthoredAt.Equal(want.AuthoredAt) && got.CommittedAt.Equal(want.CommittedAt) &&
		got.WebURL == want.WebURL && slices.Equal(got.Parents, want.Parents)
}

// withoutPin is the requests a GitHub fake saw past the versions read.
func withoutPin(requests []string) []string {
	return slices.DeleteFunc(slices.Clone(requests), func(r string) bool { return r == "GET /api/v3/versions" })
}

func TestResolveRefAnswersTheCommitARefNames(t *testing.T) {
	const (
		ghResolve = "GET /api/v3/repos/example/example/commits/release%2Fv1"
		ghCommit  = "GET /api/v3/repos/example/example/git/commits/" + resolveSHA
		glResolve = "GET /api/v4/projects/example%2Fexample/repository/commits/release%2Fv1"
		gtResolve = "GET /api/v1/repos/example/example/git/commits/release%2Fv1"
	)
	t.Run("github", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{
			ghResolve: resolveSHA,
			ghCommit: `{"sha":"` + resolveSHA + `","html_url":"` + resolveWant.WebURL + `","author":{"name":"Ada","date":"2026-01-01T00:00:00Z"},` +
				`"committer":{"name":"Bob","date":"2026-01-02T00:00:00Z"},"message":"Fix the reader\n\nThe body.","tree":{"sha":"` + resolveParent1 + `"},` +
				`"parents":[{"sha":"` + resolveParent1 + `"},{"sha":"` + resolveParent2 + `"}]}`,
		})
		got, err := h.client.ResolveRef(t.Context(), githubTestRef(), "release/v1")
		if err != nil || !sameCommit(&got, &resolveWant) {
			t.Fatalf("ResolveRef = (%+v, %v), want %+v", got, err, resolveWant)
		}
		if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{ghResolve, ghCommit}) {
			t.Errorf("ResolveRef sent %v, want the id read, then the commit object read", sent)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{
			glResolve: `{"id":"` + resolveSHA + `","message":"Fix the reader\n\nThe body.","author_name":"Ada","authored_date":"2026-01-01T00:00:00Z",` +
				`"committed_date":"2026-01-02T00:00:00Z","parent_ids":["` + resolveParent1 + `","` + resolveParent2 + `"],"web_url":"` + resolveWant.WebURL + `"}`,
		})
		got, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "release/v1")
		if err != nil || !sameCommit(&got, &resolveWant) {
			t.Fatalf("ResolveRef = (%+v, %v), want %+v", got, err, resolveWant)
		}
		if q := h.instance.queries[glResolve]; q.Get("stats") != "false" {
			t.Errorf("ResolveRef sent %v, want stats=false", q)
		}
	})
	t.Run("gitea", func(t *testing.T) {
		h := giteaNewHarness(t, map[string]string{
			gtResolve: `{"sha":"` + resolveSHA + `","html_url":"` + resolveWant.WebURL + `","commit":{"message":"Fix the reader\n\nThe body.",` +
				`"author":{"name":"Ada","date":"2026-01-01T00:00:00Z"},"committer":{"name":"Bob","date":"2026-01-02T00:00:00Z"}},` +
				`"parents":[{"sha":"` + resolveParent1 + `"},{"sha":"` + resolveParent2 + `"}]}`,
		})
		got, err := h.client.ResolveRef(t.Context(), giteaTestRef(), "release/v1")
		if err != nil || !sameCommit(&got, &resolveWant) {
			t.Fatalf("ResolveRef = (%+v, %v), want %+v", got, err, resolveWant)
		}
		if q := h.instance.queries[gtResolve]; q.Get("stat") != "false" || q.Get("verification") != "false" || q.Get("files") != "false" {
			t.Errorf("ResolveRef sent %v, want stat, verification and files false", q)
		}
	})
}

func TestResolveRefRefusesAnAnswerNamingNoFullCommitID(t *testing.T) {
	const (
		ghResolve = "GET /api/v3/repos/example/example/commits/main"
		ghCommit  = "GET /api/v3/repos/example/example/git/commits/" + resolveSHA
	)
	mismatch := func(t *testing.T, err error) {
		t.Helper()
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
			t.Errorf("ResolveRef = %v, want answer_mismatch, KindUpstream", err)
		}
	}
	t.Run("github short id", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{ghResolve: resolveSHA[:12]})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		mismatch(t, err)
		if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{ghResolve}) {
			t.Errorf("ResolveRef sent %v, want the id read alone", sent)
		}
	})
	t.Run("github id with a newline", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{ghResolve: resolveSHA + "\n"})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		mismatch(t, err)
	})
	t.Run("github object of another commit", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{ghResolve: resolveSHA, ghCommit: `{"sha":"` + resolveParent1 + `"}`})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		mismatch(t, err)
	})
	t.Run("gitlab", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/main": `{"id":"` + strings.ToUpper(resolveSHA) + `"}`})
		_, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "main")
		mismatch(t, err)
	})
	t.Run("gitea", func(t *testing.T) {
		h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/git/commits/main": `{"sha":""}`})
		_, err := h.client.ResolveRef(t.Context(), giteaTestRef(), "main")
		mismatch(t, err)
	})
}

func TestResolveRefRefusesARefOutsideTheFormUnsent(t *testing.T) {
	for _, ref := range []string{"", "a b", "../user", "main/", "tags/../x"} {
		github := githubNewHarness(t, nil)
		gitlab := gitlabNewHarness(t, nil)
		gitea := giteaNewHarness(t, nil)
		for name, try := range map[string]func() (int, error){
			"github": func() (int, error) {
				_, err := github.client.ResolveRef(t.Context(), githubTestRef(), ref)
				return len(github.instance.arrived()), err
			},
			"gitlab": func() (int, error) {
				_, err := gitlab.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), ref)
				return len(gitlab.instance.arrived()), err
			},
			"gitea": func() (int, error) {
				_, err := gitea.client.ResolveRef(t.Context(), giteaTestRef(), ref)
				return len(gitea.instance.arrived()), err
			},
		} {
			sent, err := try()
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRefInvalid || sent != 0 {
				t.Errorf("%s ResolveRef(%q) = %v with %d sent, want ref_invalid with nothing sent", name, ref, err, sent)
			}
		}
	}
}

func TestGitHubResolveRefOnAMovedRepositoryRefusesWithItsNewHome(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v3/repos/example/example/commits/main":
			http.Redirect(w, r, "/api/v3/repositories/77/commits/main", http.StatusMovedPermanently)
		case "/api/v3/repositories/77/commits/main":
			githubWrite(t, w, resolveSHA)
		case "/api/v3/repositories/77":
			githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != 77 ||
		fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
		t.Fatalf("ResolveRef on a renamed repository = %v, want %s naming example/renamed", err, CodeRepoRefStale)
	}
}

func TestGitHubResolveRefKeepsARefusalWhoseBodyIsOverTheIDCap(t *testing.T) {
	const resolve = "GET /api/v3/repos/example/example/commits/gone"
	h := githubNewHarness(t, map[string]string{resolve: `{"message":"Not Found","documentation_url":"` + strings.Repeat("x", 200) + `"}`})
	h.instance.statuses[resolve] = http.StatusNotFound
	_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "gone")
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != KindNotFound || fe.Code == CodeResponseTooLarge {
		t.Errorf("ResolveRef of a missing ref whose 404 body is over 128 bytes = %v, want KindNotFound: the id cap bounds a 200 body only", err)
	}
}
