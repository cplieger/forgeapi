package forgeapi

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	resolveSHA     = "0123456789abcdef0123456789abcdef01234567"
	resolveParent1 = "1111111111111111111111111111111111111111"
	resolveParent2 = "2222222222222222222222222222222222222222"
)

// resolveWant is the commit every family's fake below answers, its message
// with a trailer. Each answer also carries the signatures' addresses, and
// Gitea's the accounts' logins, which Author never answers.
var resolveWant = Commit{
	SHA: resolveSHA, Message: "Fix the reader\n\nThe body.\n\nCo-authored-by: Bob <bob@example.com>", Author: "Ada",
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
			ghCommit: `{"sha":"` + resolveSHA + `","html_url":"` + resolveWant.WebURL + `","author":{"name":"Ada","email":"ada@example.com","date":"2026-01-01T00:00:00Z"},` +
				`"committer":{"name":"Bob","email":"bob@example.com","date":"2026-01-02T00:00:00Z"},"message":"Fix the reader\n\nThe body.\n\nCo-authored-by: Bob <bob@example.com>","tree":{"sha":"` + resolveParent1 + `"},` +
				`"parents":[{"sha":"` + resolveParent1 + `"},{"sha":"` + resolveParent2 + `"}]}`,
		})
		got, err := h.client.ResolveRef(t.Context(), githubTestRef(), "release/v1")
		if err != nil || !sameCommit(&got, &resolveWant) {
			t.Errorf("ResolveRef = (%+v, %v), want %+v", got, err, resolveWant)
		}
		if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{ghResolve, ghCommit}) {
			t.Errorf("ResolveRef sent %v, want the id read, then the commit object read", sent)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{
			glResolve: `{"id":"` + resolveSHA + `","message":"Fix the reader\n\nThe body.\n\nCo-authored-by: Bob <bob@example.com>","author_name":"Ada","author_email":"ada@example.com",` +
				`"committer_name":"Bob","committer_email":"bob@example.com","authored_date":"2026-01-01T00:00:00Z",` +
				`"committed_date":"2026-01-02T00:00:00Z","parent_ids":["` + resolveParent1 + `","` + resolveParent2 + `"],"web_url":"` + resolveWant.WebURL + `"}`,
		})
		got, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "release/v1")
		if err != nil || !sameCommit(&got, &resolveWant) {
			t.Errorf("ResolveRef = (%+v, %v), want %+v", got, err, resolveWant)
		}
		h.instance.mu.Lock()
		q := h.instance.queries[glResolve]
		h.instance.mu.Unlock()
		if q.Get("stats") != "false" {
			t.Errorf("ResolveRef sent %v, want stats=false", q)
		}
	})
	t.Run("gitea", func(t *testing.T) {
		h := giteaNewHarness(t, map[string]string{
			gtResolve: `{"sha":"` + resolveSHA + `","html_url":"` + resolveWant.WebURL + `","commit":{"message":"Fix the reader\n\nThe body.\n\nCo-authored-by: Bob <bob@example.com>",` +
				`"author":{"name":"Ada","email":"ada@example.com","date":"2026-01-01T00:00:00Z"},"committer":{"name":"Bob","email":"bob@example.com","date":"2026-01-02T00:00:00Z"}},` +
				`"author":{"login":"ada-account","email":"ada@example.com"},"committer":{"login":"bob-account","email":"bob@example.com"},` +
				`"parents":[{"sha":"` + resolveParent1 + `"},{"sha":"` + resolveParent2 + `"}]}`,
		})
		got, err := h.client.ResolveRef(t.Context(), giteaTestRef(), "release/v1")
		if err != nil || !sameCommit(&got, &resolveWant) {
			t.Errorf("ResolveRef = (%+v, %v), want %+v", got, err, resolveWant)
		}
		h.instance.mu.Lock()
		q := h.instance.queries[gtResolve]
		h.instance.mu.Unlock()
		if q.Get("stat") != "false" || q.Get("verification") != "false" || q.Get("files") != "false" {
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
	t.Run("github object of the other width", func(t *testing.T) {
		sha256 := strings.Repeat("0123456789abcdef", 4)
		for _, ids := range [][2]string{{resolveSHA, sha256}, {sha256, resolveSHA}} {
			h := githubNewHarness(t, map[string]string{ghResolve: ids[0], "GET /api/v3/repos/example/example/git/commits/" + ids[0]: `{"sha":"` + ids[1] + `"}`})
			_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
			mismatch(t, err)
		}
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
	zero := strings.Repeat("0", 40)
	t.Run("github all-zero id", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{ghResolve: zero})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		mismatch(t, err)
		if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{ghResolve}) {
			t.Errorf("ResolveRef sent %v, want the id read alone", sent)
		}
	})
	t.Run("gitlab all-zero id", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/main": `{"id":"` + zero + `"}`})
		_, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "main")
		mismatch(t, err)
	})
	t.Run("gitea all-zero id", func(t *testing.T) {
		h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/git/commits/main": `{"sha":"` + zero + `"}`})
		_, err := h.client.ResolveRef(t.Context(), giteaTestRef(), "main")
		mismatch(t, err)
	})
	t.Run("gitea all-zero parent", func(t *testing.T) {
		h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/git/commits/main": `{"sha":"` + resolveSHA + `","parents":[{"sha":"` + zero + `"}]}`})
		_, err := h.client.ResolveRef(t.Context(), giteaTestRef(), "main")
		mismatch(t, err)
	})
	t.Run("github all-zero parent", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{ghResolve: resolveSHA, ghCommit: `{"sha":"` + resolveSHA + `","parents":[{"sha":"` + zero + `"}]}`})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		mismatch(t, err)
	})
	t.Run("github short parent", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{ghResolve: resolveSHA, ghCommit: `{"sha":"` + resolveSHA + `","parents":[{"sha":"` + resolveParent1[:7] + `"}]}`})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		mismatch(t, err)
	})
	t.Run("gitlab uppercase parent", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/main": `{"id":"` + resolveSHA + `","parent_ids":["` + strings.ToUpper(resolveSHA) + `"]}`})
		_, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "main")
		mismatch(t, err)
	})
	t.Run("gitea empty parent", func(t *testing.T) {
		h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/git/commits/main": `{"sha":"` + resolveSHA + `","parents":[{"sha":""}]}`})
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
	for _, ref := range []string{"main", "feature/x"} {
		escaped := strings.ReplaceAll(ref, "/", "%2F")
		h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.EscapedPath() {
			case "/api/v3/repos/example/example/commits/" + escaped:
				http.Redirect(w, r, "/api/v3/repositories/77/commits/"+escaped, http.StatusMovedPermanently)
			case "/api/v3/repositories/77/commits/" + escaped:
				githubWrite(t, w, resolveSHA)
			case "/api/v3/repositories/77":
				githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		})
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), ref)
		var fe *Error
		if !githubAsError(err, &fe) || fe.Code != CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != 77 ||
			fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
			t.Errorf("ResolveRef(%q) on a renamed repository = %v, want %s naming example/renamed", ref, err, CodeRepoRefStale)
		}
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

// GitHub's commit route answers the commit's id alone, as text, only under the
// application/vnd.github.sha media type; the git commit object is JSON.
func TestGitHubResolveRefAsksForTheIDByItsMediaType(t *testing.T) {
	var mu sync.Mutex
	accepts := map[string]string{}
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		accepts[r.URL.EscapedPath()] = r.Header.Get("Accept")
		mu.Unlock()
		switch r.URL.EscapedPath() {
		case "/api/v3/repos/example/example/commits/main":
			githubWrite(t, w, resolveSHA)
		case "/api/v3/repos/example/example/git/commits/" + resolveSHA:
			githubWrite(t, w, `{"sha":"`+resolveSHA+`"}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	if _, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main"); err != nil {
		t.Errorf("ResolveRef = %v, want the commit", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := accepts["/api/v3/repos/example/example/commits/main"]; got != "application/vnd.github.sha" {
		t.Errorf("the id read asked for %q, want application/vnd.github.sha", got)
	}
	if got := accepts["/api/v3/repos/example/example/git/commits/"+resolveSHA]; got != "application/json" {
		t.Errorf("the commit object read asked for %q, want application/json", got)
	}
}

func TestGitHubResolveRefRefusesAnIDAnswerOverItsCapUnread(t *testing.T) {
	const resolve = "GET /api/v3/repos/example/example/commits/main"
	h := githubNewHarness(t, map[string]string{resolve: strings.Repeat("a", 129)})
	_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeResponseTooLarge {
		t.Errorf("ResolveRef whose id answer is 129 bytes = %v, want %s", err, CodeResponseTooLarge)
	}
	if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{resolve}) {
		t.Errorf("ResolveRef sent %v, want the id read alone", sent)
	}
}

func TestResolveRefAnswersASHA256Commit(t *testing.T) {
	sha := strings.Repeat("0123456789abcdef", 4)
	t.Run("github", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{
			"GET /api/v3/repos/example/example/commits/main":       sha,
			"GET /api/v3/repos/example/example/git/commits/" + sha: `{"sha":"` + sha + `","parents":[{"sha":"` + sha + `"}]}`,
		})
		got, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
		if err != nil || got.SHA != sha || !slices.Equal(got.Parents, []string{sha}) {
			t.Errorf("ResolveRef = (%+v, %v), want the 64-digit id and its parent", got, err)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/main": `{"id":"` + sha + `"}`})
		got, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "main")
		if err != nil || got.SHA != sha {
			t.Errorf("ResolveRef = (%+v, %v), want the 64-digit id", got, err)
		}
	})
}

// A hex name of the other width than the answer's is a ref name in that
// repository, as git reads a name by the repository's hash width: a
// 64-digit branch name of a SHA-1 repository and a 40-digit one of a
// SHA-256 repository each name their commit.
func TestResolveRefReadsAHexNameOfTheOtherWidthAsARefName(t *testing.T) {
	long, sha256 := strings.Repeat("5", 64), strings.Repeat("0123456789abcdef", 4)
	for _, test := range []struct{ ref, answer string }{{long, resolveSHA}, {resolveParent1, sha256}} {
		h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/" + test.ref: `{"id":"` + test.answer + `"}`})
		if got, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), test.ref); err != nil || got.SHA != test.answer {
			t.Errorf("ResolveRef(%s) = (%+v, %v), want the commit %s", test.ref, got, err, test.answer)
		}
	}
}

// A ref the repository does not hold answers 404 with no redirect, and that
// stays not found.
func TestResolveRefOfARefTheRepositoryLacksIsNotFound(t *testing.T) {
	notFound := func(t *testing.T, err error) {
		t.Helper()
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != KindNotFound || fe.Moved != nil {
			t.Errorf("ResolveRef of a missing ref = %v, want KindNotFound naming no move", err)
		}
	}
	t.Run("gitlab", func(t *testing.T) {
		const route = "GET /api/v4/projects/example%2Fexample/repository/commits/gone"
		h := gitlabNewHarness(t, map[string]string{route: `{"message":"404 Commit Not Found"}`})
		h.instance.statuses[route] = http.StatusNotFound
		_, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), "gone")
		notFound(t, err)
	})
	t.Run("github", func(t *testing.T) {
		const route = "GET /api/v3/repos/example/example/commits/gone"
		h := githubNewHarness(t, map[string]string{route: `{"message":"No commit found for SHA: gone","documentation_url":"https://docs.github.com/rest/commits/commits#get-a-commit","status":"422"}`})
		h.instance.statuses[route] = http.StatusUnprocessableEntity
		_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "gone")
		notFound(t, err)
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRefInvalid {
			t.Errorf("ResolveRef of a missing ref = %v, want %s", err, CodeRefInvalid)
		}
		if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{route}) {
			t.Errorf("ResolveRef sent %v, want the id read alone", sent)
		}
	})
	t.Run("gitea", func(t *testing.T) {
		const route = "GET /api/v1/repos/" + giteaTestSelector + "/git/commits/gone"
		m := giteaNewMovedServer(t, map[string]giteaReply{route: {status: http.StatusNotFound, body: `{"message":"object does not exist [id: gone, rel_path: ]"}`}})
		_, err := m.clientAt(t, m.server.URL).ResolveRef(t.Context(), giteaTestRef(), "gone")
		notFound(t, err)
		m.mu.Lock()
		sent := slices.Clone(m.sent)
		m.mu.Unlock()
		if !slices.Equal(sent, []string{route}) {
			t.Errorf("ResolveRef sent %v, want the commit read alone", sent)
		}
	})
}

var fullIDSpellings = func() (out []struct{ asked, id, other string }) {
	sha256, other256 := strings.Repeat("0123456789abcdef", 4), strings.Repeat("fedcba9876543210", 4)
	for _, ids := range [][2]string{{resolveSHA, resolveParent1}, {sha256, other256}} {
		for _, asked := range []string{ids[0], strings.ToUpper(ids[0]), strings.ToUpper(ids[0][:20]) + ids[0][20:]} {
			out = append(out, struct{ asked, id, other string }{asked, ids[0], ids[1]})
		}
	}
	return out
}()

// A full commit id asked for, its hex digits in either case, names its own
// commit, so an answer naming another well-formed id of its width is
// refused.
func TestResolveRefRefusesAnotherCommitThanAFullIDAskedFor(t *testing.T) {
	mismatch := func(t *testing.T, asked string, err error) {
		t.Helper()
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
			t.Errorf("ResolveRef(%s) = %v, want answer_mismatch, KindUpstream", asked, err)
		}
	}
	for _, test := range fullIDSpellings {
		t.Run("github", func(t *testing.T) {
			resolve := "GET /api/v3/repos/example/example/commits/" + test.asked
			h := githubNewHarness(t, map[string]string{resolve: test.other})
			_, err := h.client.ResolveRef(t.Context(), githubTestRef(), test.asked)
			mismatch(t, test.asked, err)
			if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{resolve}) {
				t.Errorf("ResolveRef(%s) sent %v, want the id read alone", test.asked, sent)
			}
		})
		t.Run("gitlab", func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/" + test.asked: `{"id":"` + test.other + `"}`})
			_, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), test.asked)
			mismatch(t, test.asked, err)
		})
		for product, forgejo := range map[string]bool{"gitea": false, "forgejo": true} {
			t.Run(product, func(t *testing.T) {
				h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/git/commits/" + test.asked: `{"sha":"` + test.other + `"}`})
				h.named(forgejo)
				_, err := h.client.ResolveRef(t.Context(), giteaTestRef(), test.asked)
				mismatch(t, test.asked, err)
			})
		}
	}
}

// A full commit id asked for in upper or mixed case names the commit its
// lower case names, as git reads hex digits in either case (object-name.c
// get_oid_hex), so the forge's lower-case id answers it.
func TestResolveRefAnswersAFullIDAskedInAnyCase(t *testing.T) {
	type spelling struct{ asked, id string }
	answered := func(t *testing.T, want spelling, got Commit, err error) {
		t.Helper()
		if err != nil || got.SHA != want.id {
			t.Errorf("ResolveRef(%s) = (%+v, %v), want the commit %s", want.asked, got, err, want.id)
		}
	}
	for _, test := range fullIDSpellings {
		t.Run("github", func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				"GET /api/v3/repos/example/example/commits/" + test.asked:  test.id,
				"GET /api/v3/repos/example/example/git/commits/" + test.id: `{"sha":"` + test.id + `"}`,
			})
			got, err := h.client.ResolveRef(t.Context(), githubTestRef(), test.asked)
			answered(t, spelling{asked: test.asked, id: test.id}, got, err)
		})
		t.Run("gitlab", func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/repository/commits/" + test.asked: `{"id":"` + test.id + `"}`})
			got, err := h.client.ResolveRef(t.Context(), gitlabRepoRef("example/example"), test.asked)
			answered(t, spelling{asked: test.asked, id: test.id}, got, err)
		})
		for product, forgejo := range map[string]bool{"gitea": false, "forgejo": true} {
			t.Run(product, func(t *testing.T) {
				h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/git/commits/" + test.asked: `{"sha":"` + test.id + `"}`})
				h.named(forgejo)
				got, err := h.client.ResolveRef(t.Context(), giteaTestRef(), test.asked)
				answered(t, spelling{asked: test.asked, id: test.id}, got, err)
			})
		}
	}
}

// resolveObject is the git commit object GitHub answers for resolveSHA.
const resolveObject = `{"sha":"` + resolveSHA + `","parents":[{"sha":"` + resolveParent1 + `"}]}`

// A move met on GitHub's second read is refused as on the first: the object
// read's hop is followed, then the new home is read once.
func TestGitHubResolveRefRefusesAMoveMetOnTheObjectRead(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v3/repos/example/example/commits/main":
			githubWrite(t, w, resolveSHA)
		case "/api/v3/repos/example/example/git/commits/" + resolveSHA:
			http.Redirect(w, r, "/api/v3/repositories/77/git/commits/"+resolveSHA, http.StatusMovedPermanently)
		case "/api/v3/repositories/77/git/commits/" + resolveSHA:
			githubWrite(t, w, resolveObject)
		case "/api/v3/repositories/77":
			githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "main")
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != 77 ||
		fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
		t.Errorf("ResolveRef on a repository renamed between its reads = %v, want %s naming example/renamed", err, CodeRepoRefStale)
	}
	want := []string{
		"GET /api/v3/repos/example/example/commits/main", "GET /api/v3/repos/example/example/git/commits/" + resolveSHA,
		"GET /api/v3/repositories/77/git/commits/" + resolveSHA, "GET /api/v3/repositories/77",
	}
	if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, want) {
		t.Errorf("ResolveRef sent %v, want %v", sent, want)
	}
}

// Both products answer a moved repository's old path with a 301 to its new
// path; the new home is read there once.
// Gitea's RedirectToRepo rewrites only the owner and name of the escaped path.
func TestGiteaResolveRefOnAMovedRepositoryRefusesWithItsNewHome(t *testing.T) {
	for _, forgejo := range []bool{false, true} {
		for _, ref := range []string{"main", "feature/x"} {
			t.Run(fmt.Sprintf("%s_forgejo_%t", strings.ReplaceAll(ref, "/", "_"), forgejo), func(t *testing.T) {
				commits := "/git/commits/" + strings.ReplaceAll(ref, "/", "%2F")
				m := giteaNewMovedServer(t, map[string]giteaReply{
					"GET /api/v1/repos/" + giteaTestSelector + commits:  {location: "/api/v1/repos/" + giteaMovedSelector + commits},
					"GET /api/v1/repos/" + giteaMovedSelector + commits: {body: `{"sha":"` + resolveSHA + `"}`},
					"GET /api/v1/repos/" + giteaMovedSelector:           {body: giteaMovedRow},
				})
				c := m.clientAt(t, m.server.URL)
				c.d.(*giteaClient).named(forgejo)
				_, err := c.ResolveRef(t.Context(), giteaTestRef(), ref)
				fe := giteaStaleRefusal(t, "ResolveRef on a moved repository", err)
				if fe.Moved == nil || fe.Moved.ForgeID != 7 || fe.Moved.To == nil || fe.Moved.To.Ref.Selector != giteaMovedSelector {
					t.Errorf("ResolveRef(%q) on a moved repository (forgejo %t) = move %+v, want forge id 7 and new home %q", ref, forgejo, fe.Moved, giteaMovedSelector)
				}
				want := []string{
					"GET /api/v1/repos/" + giteaTestSelector + commits, "GET /api/v1/repos/" + giteaMovedSelector + commits,
					"GET /api/v1/repos/" + giteaMovedSelector,
				}
				m.mu.Lock()
				sent := slices.Clone(m.sent)
				m.mu.Unlock()
				if !slices.Equal(sent, want) {
					t.Errorf("ResolveRef(%q) (forgejo %t) sent %v, want %v", ref, forgejo, sent, want)
				}
			})
		}
	}
}
