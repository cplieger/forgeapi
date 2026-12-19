package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Each Gitea case below resolves main to filesCommit and lists its history
// at a limit of the page bound, the connection holding a maximum of 50.

func gtCommitsAt(page, limit int, path string) string {
	q := url.Values{"sha": {filesCommit}, "page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(limit)}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}}
	if path != "" {
		q.Set("path", path)
	}
	return gtAt + "commits?" + q.Encode()
}

// gtCommitID is the id of the history's row i, newest first.
func gtCommitID(i int) string { return strings.Repeat("0", 38) + strconv.Itoa(10+i) }

// gtCommitRows is rows from..to-1 of the history, stating total.
func gtCommitRows(total, from, to int) giteaReply {
	var rows []string
	for i := from; i < to; i++ {
		rows = append(rows, `{"sha":"`+gtCommitID(i)+`","commit":{"message":"m","author":{"name":"a"},"committer":{}},"parents":[]}`)
	}
	return giteaReply{body: "[" + strings.Join(rows, ",") + "]", header: http.Header{"X-Total-Count": {strconv.Itoa(total)}}}
}

func giteaCommitsHarness(t *testing.T, replies map[string]giteaReply, opts ...Option) *giteaHarness {
	t.Helper()
	replies[gtResolve] = giteaReply{body: `{"sha":"` + filesCommit + `","parents":[]}`}
	h := giteaTargetHarness(t, replies, opts...)
	h.driver.maxItems = 50
	return h
}

func codeOf(err error) string {
	if fe, ok := errors.AsType[*Error](errOf(err)); ok {
		return fe.Code
	}
	return ""
}

func TestGiteaListCommitsRefusesAFirstPageItsCountDoesNotExplain(t *testing.T) {
	for name, reply := range map[string]giteaReply{
		"no_count":         {body: "[]"},
		"a_count_no_count": {body: "[]", header: http.Header{"X-Total-Count": {"many"}}},
		"no_row":           gtCommitRows(3, 0, 0),
		"rows_past_count":  gtCommitRows(1, 0, 2),
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(1, 2, ""): reply})
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2))
			if codeOf(err) != CodeAnswerMismatch || len(page.Items) != 0 {
				t.Errorf("ListCommits = (%+v, %v), want %s", page, err, CodeAnswerMismatch)
			}
		})
	}
}

// Each case walks a history whose first page holds three rows, the server's
// width, then answers its second page, after the first page's slice of
// three; verify is page 1 as read again, where two widths fit.
func TestGiteaListCommitsRefusesAResumedPageNoWalkOfItsWidthExplains(t *testing.T) {
	for name, c := range map[string]struct {
		code           string
		second, verify giteaReply
		total          int
	}{
		"another_count":            {total: 6, second: gtCommitRows(7, 3, 6), code: CodeAnswerMismatch},
		"rows_no_width_explains":   {total: 5, second: gtCommitRows(5, 3, 6), code: CodeAnswerMismatch},
		"rows_another_width_gives": {total: 6, second: gtCommitRows(6, 2, 4), code: CodeCursorInvalid},
		"page_one_in_another_state": {
			total: 5, second: gtCommitRows(5, 3, 5), verify: gtCommitRows(5, 0, 1), code: CodeAnswerMismatch,
		},
		"page_one_at_another_width": {
			total: 5, second: gtCommitRows(5, 3, 5), verify: gtCommitRows(5, 0, 2), code: CodeCursorInvalid,
		},
		"not_found": {total: 6, second: giteaReply{status: http.StatusNotFound, body: `{"message":"not found"}`}, code: CodeRepoOrPRNotVisible},
	} {
		t.Run(name, func(t *testing.T) {
			replies := map[string]giteaReply{gtCommitsAt(1, 3, ""): gtCommitRows(c.total, 0, 3)}
			h := giteaCommitsHarness(t, replies)
			first, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3))
			if err != nil || first.Next == "" {
				t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation", first, err)
			}
			replies[gtCommitsAt(2, 3, "")], replies[gtCommitsAt(1, 3, "")] = c.second, c.verify
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3), WithAfter(first.Next))
			if codeOf(err) != c.code || len(page.Items) != 0 {
				t.Errorf("the resume = (%v, %v), want %s and no row", page.Items, err, c.code)
			}
		})
	}
}

// Both products answer a path no commit touched 404 right after the resolve:
// Forgejo 17.0.3 and Gitea 1.26.0 with the message FileCommitsCount, Gitea
// 1.27.3 with a plain "not found". Without a path, a 404 is the repository's.
func TestGiteaListCommitsReadsAFirstPage404UnderAPathAsAnEmptyHistory(t *testing.T) {
	for name, body := range map[string]string{
		"forgejo_17_0_3_and_gitea_1_26_0": `{"message":"FileCommitsCount","url":"https://forge.example/api/swagger","errors":null}`,
		"gitea_1_27_3":                    `{"message":"not found","url":"https://forge.example/api/swagger"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(1, 2, "docs/none"): {status: http.StatusNotFound, body: body}})
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs/none"))
			if err != nil || len(page.Items) != 0 || page.Total == nil || *page.Total != 0 || page.Next != "" {
				t.Errorf("ListCommits = (%+v, %v), want an empty history, Total 0", page, err)
			}
		})
	}
	h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(1, 2, ""): {status: http.StatusNotFound, body: `{"message":"not found"}`}})
	if _, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2)); codeOf(err) != CodeRepoOrPRNotVisible {
		t.Errorf("ListCommits without a path answered 404 = %v, want the repository's not-found refusal", err)
	}
}

func TestGiteaListCommitsRefusesAContinuationNamingNoRowUnsent(t *testing.T) {
	set, err := resolveHistory("main", []ListOption{WithPageBound(2)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for name, n := range map[string][]int{
		"no_limit":            {1, 0, 3, 0, 6},
		"limit_past_bound":    {1, 0, 3, 3, 6},
		"no_width":            {1, 0, 0, 2, 6},
		"width_past_total":    {1, 0, 7, 2, 6},
		"no_page":             {0, 0, 3, 2, 6},
		"offset_at_width":     {1, 3, 3, 2, 6},
		"offset_below_zero":   {1, -1, 3, 2, 6},
		"page_past_the_total": {3, 0, 3, 2, 6},
		"row_past_the_total":  {2, 2, 4, 2, 6},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaCommitsHarness(t, map[string]giteaReply{})
			pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: giteaTestRef().Encode(), Ref: "main"}, &set)
			after := Cursor(pages.MintPinned(giteaCommitsPrefix, transport.Pin(filesCommit), n...))
			if _, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithAfter(after)); codeOf(err) != CodeCursorInvalid {
				t.Errorf("ListCommits after %q = %v, want %s", after, err, CodeCursorInvalid)
			}
			if sent := h.instance.arrived(); len(sent) != 0 {
				t.Errorf("the refused resume sent %v, want nothing", sent)
			}
		})
	}
}

func TestListAllWalksAPathFilteredCommitHistory(t *testing.T) {
	h := giteaCommitsHarness(t, map[string]giteaReply{
		gtCommitsAt(1, 3, "docs"): gtCommitRows(4, 0, 3),
		gtCommitsAt(2, 3, "docs"): gtCommitRows(4, 3, 4),
	})
	got, err := ListAll(t.Context(), func(ctx context.Context, opts ...ListOption) (Page[Commit], error) {
		return h.client.ListCommits(ctx, giteaTestRef(), "main", opts...)
	}, func(c Commit) string { return c.SHA }, WithPageBound(3), WithPath("docs"))
	want := []string{gtCommitID(0), gtCommitID(1), gtCommitID(2), gtCommitID(3)}
	if ids := slices.Collect(func(yield func(string) bool) {
		for _, c := range got {
			if !yield(c.SHA) {
				return
			}
		}
	}); err != nil || !slices.Equal(ids, want) {
		t.Errorf("ListAll over ListCommits under WithPath = (%v, %v), want %v", ids, err, want)
	}
}

func TestListCommitsRefusesOptionsOutsideItsFormUnsent(t *testing.T) {
	clients := map[string]func(t *testing.T) (func(ref string, opts ...ListOption) error, func() []string){
		"github": func(t *testing.T) (func(string, ...ListOption) error, func() []string) {
			h := githubNewHarness(t, nil)
			return func(ref string, opts ...ListOption) error {
				_, err := h.client.ListCommits(t.Context(), githubTestRef(), ref, opts...)
				return err
			}, h.instance.arrived
		},
		"gitlab": func(t *testing.T) (func(string, ...ListOption) error, func() []string) {
			h := gitlabNewHarness(t, nil)
			return func(ref string, opts ...ListOption) error {
				_, err := h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), ref, opts...)
				return err
			}, h.instance.arrived
		},
		"gitea": func(t *testing.T) (func(string, ...ListOption) error, func() []string) {
			h := giteaCommitsHarness(t, map[string]giteaReply{})
			return func(ref string, opts ...ListOption) error {
				_, err := h.client.ListCommits(t.Context(), giteaTestRef(), ref, opts...)
				return err
			}, h.instance.arrived
		},
	}
	cases := map[string]struct {
		ref  string
		opts []ListOption
		code string
	}{
		"a_ref_outside_the_form":  {ref: "bad ref", code: CodeRefInvalid},
		"since":                   {ref: "main", opts: []ListOption{WithSince(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))}, code: CodeListSinceInvalid},
		"the_empty_path":          {ref: "main", opts: []ListOption{WithPath("")}, code: CodeRequestInvalid},
		"a_path_outside_the_form": {ref: "main", opts: []ListOption{WithPath("docs/../a")}, code: CodeRequestInvalid},
		"an_owner":                {ref: "main", opts: []ListOption{WithOwner("example")}, code: CodeRequestInvalid},
	}
	for family, open := range clients {
		for name, c := range cases {
			t.Run(family+"/"+name, func(t *testing.T) {
				list, sent := open(t)
				if err := list(c.ref, c.opts...); codeOf(err) != c.code {
					t.Errorf("ListCommits = %v, want %s", err, c.code)
				}
				if got := sent(); len(got) != 0 {
					t.Errorf("the refused call sent %v, want nothing", got)
				}
			})
		}
	}
}

// GitHub's commit list schema allows a null git author and committer.
func TestGitHubListCommitsAnswersANullSignatureAsZero(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example/commits/main": resolveSHA,
		"GET /api/v3/repos/example/example/commits": `[{"sha":"` + resolveSHA + `","html_url":"` + resolveWant.WebURL + `",` +
			`"commit":{"author":null,"committer":null,"message":"m"},"parents":[{"sha":"` + resolveParent1 + `"}]}]`,
	})
	page, err := h.client.ListCommits(t.Context(), githubTestRef(), "main")
	want := Commit{SHA: resolveSHA, Message: "m", WebURL: resolveWant.WebURL, Parents: []string{resolveParent1}}
	if err != nil || len(page.Items) != 1 || !sameCommit(&page.Items[0], &want) || page.Next != "" || page.Total != nil {
		t.Errorf("ListCommits = (%+v, %v), want %+v alone, no author and zero times", page, err, want)
	}
}
