package forgeapi

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Each Gitea case below resolves main to filesCommit and lists its history
// at a limit of the page bound, or under WithPath of the maximum of 50 the
// connection holds.

// gtList is one commit list request: its page, its limit, and its path, ""
// for none.
type gtList struct {
	path        string
	page, limit int
}

func gtCommitsAt(at gtList) string {
	q := url.Values{"sha": {filesCommit}, "page": {strconv.Itoa(at.page)}, "limit": {strconv.Itoa(at.limit)}, "stat": {"false"}, "verification": {"false"}, "files": {"false"}}
	if at.path != "" {
		q.Set("path", at.path)
	}
	return gtAt + "commits?" + q.Encode()
}

// gtCommitID is the id of the history's row i, newest first.
func gtCommitID(i int) string { return fmt.Sprintf("%040x", 0x10+i) }

// gtSpan is rows from..to-1 of a history of total rows.
type gtSpan struct{ total, from, to int }

// gtCommitRows is the span's rows, stating its total.
func gtCommitRows(span gtSpan) giteaReply {
	var rows []string
	for i := span.from; i < span.to; i++ {
		rows = append(rows, `{"sha":"`+gtCommitID(i)+`","commit":{"message":"m","author":{"name":"a"},"committer":{}},"parents":[]}`)
	}
	return giteaReply{body: "[" + strings.Join(rows, ",") + "]", header: http.Header{"X-Total-Count": {strconv.Itoa(span.total)}}}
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
		"no_row":           gtCommitRows(gtSpan{total: 3, from: 0, to: 0}),
		"rows_past_count":  gtCommitRows(gtSpan{total: 1, from: 0, to: 2}),
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 2}): reply})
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
		"another_count":            {total: 6, second: gtCommitRows(gtSpan{total: 7, from: 3, to: 6}), code: CodeAnswerMismatch},
		"rows_no_width_explains":   {total: 5, second: gtCommitRows(gtSpan{total: 5, from: 3, to: 6}), code: CodeAnswerMismatch},
		"rows_another_width_gives": {total: 6, second: gtCommitRows(gtSpan{total: 6, from: 2, to: 4}), code: CodeCursorInvalid},
		"page_one_in_another_state": {
			total: 5, second: gtCommitRows(gtSpan{total: 5, from: 3, to: 5}), verify: gtCommitRows(gtSpan{total: 5, from: 0, to: 1}), code: CodeAnswerMismatch,
		},
		"page_one_at_another_width": {
			total: 5, second: gtCommitRows(gtSpan{total: 5, from: 3, to: 5}), verify: gtCommitRows(gtSpan{total: 5, from: 0, to: 2}), code: CodeCursorInvalid,
		},
		"page_one_stating_another_count": {
			total: 5, second: gtCommitRows(gtSpan{total: 5, from: 3, to: 5}), verify: gtCommitRows(gtSpan{total: 6, from: 0, to: 3}), code: CodeAnswerMismatch,
		},
		"an_empty_page_stating_another_count": {total: 6, second: gtCommitRows(gtSpan{total: 7, from: 0, to: 0}), code: CodeAnswerMismatch},
		"no_list":                             {total: 6, second: giteaReply{body: "null", header: http.Header{"X-Total-Count": {"6"}}}, code: CodeAnswerMismatch},
		"not_found":                           {total: 6, second: giteaReply{status: http.StatusNotFound, body: `{"message":"not found"}`}, code: CodeRepoOrPRNotVisible},
	} {
		t.Run(name, func(t *testing.T) {
			replies := map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 3}): gtCommitRows(gtSpan{total: c.total, from: 0, to: 3})}
			h := giteaCommitsHarness(t, replies)
			first, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3))
			if err != nil || first.Next == "" {
				t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation", first, err)
			}
			replies[gtCommitsAt(gtList{page: 2, limit: 3})], replies[gtCommitsAt(gtList{page: 1, limit: 3})] = c.second, c.verify
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3), WithAfter(first.Next))
			if codeOf(err) != c.code || len(page.Items) != 0 {
				t.Errorf("the resume = (%v, %v), want %s and no row", page.Items, err, c.code)
			}
			if fe, ok := errors.AsType[*Error](errOf(err)); c.code == CodeCursorInvalid && (!ok || fe.Op != "ListCommits" || fe.Status == 0) {
				t.Errorf("the resume's refusal = %+v, want it to carry the operation and the answer's status", fe)
			}
			want := []string{gtResolve, gtCommitsAt(gtList{page: 1, limit: 3}), gtCommitsAt(gtList{page: 2, limit: 3})}
			if c.verify.body != "" {
				want = append(want, want[1])
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, want) {
				t.Errorf("the walk sent %v, want %v", sent, want)
			}
		})
	}
}

// Both products answer a path no commit touched 404 right after the resolve,
// each release with its own body (routers/api/v1/repo/commits.go and
// services/context/api.go at each tag).
func TestGiteaListCommitsReadsAFirstPage404UnderAPathAsAnEmptyHistory(t *testing.T) {
	for name, body := range map[string]string{
		"forgejo_17_0_3": `{"message":"FileCommitsCount","url":"https://forge.example/api/swagger","errors":[]}`,
		"gitea_1_26_0":   `{"message":"FileCommitsCount","url":"https://forge.example/api/swagger","errors":null}`,
		"gitea_1_27_3":   `{"message":"not found","url":"https://forge.example/api/swagger"}`,
	} {
		t.Run(name, func(t *testing.T) {
			list := gtCommitsAt(gtList{page: 1, limit: 50, path: "docs/none"})
			h := giteaCommitsHarness(t, map[string]giteaReply{list: {status: http.StatusNotFound, body: body}})
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs/none"))
			if err != nil || len(page.Items) != 0 || page.Total == nil || *page.Total != 0 || page.Next != "" {
				t.Errorf("ListCommits = (%+v, %v), want an empty history, Total 0", page, err)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve, list}) {
				t.Errorf("ListCommits sent %v, want the resolve and one list read", sent)
			}
		})
	}
}

// Every other 404 is the read's own answer: without a path, on a resume, its
// read of page 1 that confirms a width included, and where the call lost the
// 404's body, cut short or read as the context ended.
func TestGiteaListCommitsReadsNoOther404AsAnEmptyHistory(t *testing.T) {
	notFound := giteaReply{status: http.StatusNotFound, body: `{"message":"not found"}`}
	t.Run("without_a_path", func(t *testing.T) {
		h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 2}): notFound})
		if _, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2)); codeOf(err) != CodeRepoOrPRNotVisible {
			t.Errorf("ListCommits without a path answered 404 = %v, want the repository's not-found refusal", err)
		}
	})
	t.Run("a_resume_into_server_page_1", func(t *testing.T) {
		replies := map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}): gtCommitRows(gtSpan{total: 6, from: 0, to: 3})}
		h := giteaCommitsHarness(t, replies)
		first, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs"))
		if err != nil || first.Next == "" {
			t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation into the rest of server page 1", first, err)
		}
		replies[gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"})] = notFound
		_, err = h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs"), WithAfter(first.Next))
		if codeOf(err) != CodeRepoOrPRNotVisible {
			t.Errorf("the resume answered 404 = %v, want the repository's not-found refusal", err)
		}
	})
	t.Run("the_read_of_page_1_that_confirms_a_width", func(t *testing.T) {
		pageOne := gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"})
		replies := map[string]giteaReply{
			pageOne: gtCommitRows(gtSpan{total: 5, from: 0, to: 3}), gtCommitsAt(gtList{page: 2, limit: 50, path: "docs"}): gtCommitRows(gtSpan{total: 5, from: 3, to: 5}),
		}
		h := giteaCommitsHarness(t, replies)
		first, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3), WithPath("docs"))
		if err != nil || first.Next == "" {
			t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation into server page 2", first, err)
		}
		replies[pageOne] = notFound
		_, err = h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3), WithPath("docs"), WithAfter(first.Next))
		if codeOf(err) != CodeRepoOrPRNotVisible {
			t.Errorf("the resume whose read of page 1 answered 404 = %v, want the repository's not-found refusal", err)
		}
	})
	t.Run("a_context_ended_while_it_is_read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		list := gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"})
		in := giteaCommitsHarness(t, map[string]giteaReply{list: notFound}).instance
		h := giteaNewHarnessOver(t, in, time.Now, WithWireTransport(cancelOnRead{base: in.server.Client().Transport, cancel: cancel, target: list}))
		page, err := h.driver.listCommits(ctx, giteaTestRef(), "main", WithPageBound(2), WithPath("docs"))
		if !errors.Is(err, context.Canceled) || page.Total != nil {
			t.Errorf("ListCommits whose context ended as its 404 was read = (%+v, %v), want %v", page, err, context.Canceled)
		}
	})
	t.Run("a_body_cut_short", func(t *testing.T) {
		cut := giteaReply{status: http.StatusNotFound, header: http.Header{"Content-Length": {"1000"}}, body: `{"message":"not found"}`}
		h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}): cut}, WithRetries(0))
		page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs"))
		if err == nil || page.Total != nil {
			t.Errorf("ListCommits whose 404 body was cut = (%+v, %v), want the lost answer refused", page, err)
		}
	})
}

// A resume into the rest of server page 1 answered with no row holds none of
// the rows the walk left there, which no page width explains.
func TestGiteaListCommitsRefusesAnEmptyResumeIntoServerPage1(t *testing.T) {
	list := gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"})
	replies := map[string]giteaReply{list: gtCommitRows(gtSpan{total: 6, from: 0, to: 3})}
	h := giteaCommitsHarness(t, replies)
	first, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs"))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation into the rest of server page 1", first, err)
	}
	replies[list] = gtCommitRows(gtSpan{total: 6, from: 0, to: 0})
	page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs"), WithAfter(first.Next))
	if codeOf(err) != CodeAnswerMismatch || len(page.Items) != 0 {
		t.Errorf("the resume answered no row = (%v, %v), want %s", page.Items, err, CodeAnswerMismatch)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve, list, list}) {
		t.Errorf("the two calls sent %v, want the resolve and page 1, then page 1 alone", sent)
	}
}

// Gitea's Link and X-PageCount count pages of the limit it may not page at,
// so the walk reads neither: a full count ends the history under a next link,
// and a short one continues without any.
func TestGiteaListCommitsIgnoresItsPagingHeaders(t *testing.T) {
	for name, c := range map[string]struct {
		header http.Header
		total  int
		next   bool
	}{
		"a_next_link_past_the_count": {header: http.Header{"Link": {`<https://forge.example/api/v1/x?page=2>; rel="next"`}, "X-Pagecount": {"3"}}, total: 3},
		"no_next_link_short_of_it":   {header: http.Header{"X-Pagecount": {"1"}}, total: 4, next: true},
	} {
		t.Run(name, func(t *testing.T) {
			reply := gtCommitRows(gtSpan{total: c.total, from: 0, to: 3})
			maps.Copy(reply.header, c.header)
			h := giteaCommitsHarness(t, map[string]giteaReply{
				gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}): reply, gtCommitsAt(gtList{page: 2, limit: 50, path: "docs"}): gtCommitRows(gtSpan{total: c.total, from: 3, to: c.total}),
			})
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(3), WithPath("docs"))
			if err != nil || len(page.Items) != 3 || (page.Next != "") != c.next {
				t.Errorf("ListCommits = (%d rows, Next %q, %v), want 3 rows and a continuation %v", len(page.Items), page.Next, err, c.next)
			}
		})
	}
}

func TestGiteaListCommitsRefusesAContinuationNamingNoRowUnsent(t *testing.T) {
	set, err := resolveHistory([]ListOption{WithPageBound(2)})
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
	t.Run("a_zero_pin", func(t *testing.T) {
		h := giteaCommitsHarness(t, map[string]giteaReply{})
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: giteaTestRef().Encode(), Ref: "main"}, &set)
		after := Cursor(pages.MintPinned(giteaCommitsPrefix, transport.Pin(strings.Repeat("0", 40)), 1, 1, 3, 2, 6))
		if _, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithAfter(after)); codeOf(err) != CodeCursorInvalid || len(h.instance.arrived()) != 0 {
			t.Errorf("ListCommits pinned to the zero id = %v after %v, want %s and nothing sent", err, h.instance.arrived(), CodeCursorInvalid)
		}
	})
}

// A continuation is the caller's to hand back, so one resuming inside a
// server page under the largest bound still serves that page's rest.
func TestGiteaListCommitsServesAPagesRestUnderTheLargestBound(t *testing.T) {
	set, err := resolveHistory([]ListOption{WithPageBound(math.MaxInt)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	h := giteaCommitsHarness(t, map[string]giteaReply{gtCommitsAt(gtList{page: 1, limit: 50}): gtCommitRows(gtSpan{total: 3, from: 0, to: 3})})
	pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: giteaTestRef().Encode(), Ref: "main"}, &set)
	after := Cursor(pages.MintPinned(giteaCommitsPrefix, transport.Pin(filesCommit), 1, 1, 3, 50, 3))
	page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(math.MaxInt), WithAfter(after))
	if want := []string{gtCommitID(1), gtCommitID(2)}; err != nil || len(page.Items) != 2 || page.Items[0].SHA != want[0] || page.Items[1].SHA != want[1] || page.Next != "" {
		t.Errorf("the resume at offset 1 = (%+v, %v), want rows %v and no continuation", page.Items, err, want)
	}
}

func TestListAllWalksAPathFilteredCommitHistory(t *testing.T) {
	h := giteaCommitsHarness(t, map[string]giteaReply{
		gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}): gtCommitRows(gtSpan{total: 4, from: 0, to: 3}),
		gtCommitsAt(gtList{page: 2, limit: 50, path: "docs"}): gtCommitRows(gtSpan{total: 4, from: 3, to: 4}),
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

// A GitHub list row names the author's account beside the git signature:
// Author is the signature's name, never the account's login or an address.
func TestGitHubListCommitsAnswersTheGitAuthorsName(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example/commits/main": resolveSHA,
		"GET /api/v3/repos/example/example/commits": `[{"sha":"` + resolveSHA + `","html_url":"` + resolveWant.WebURL + `",` +
			`"author":{"login":"ada-account","email":"ada@example.com"},"committer":{"login":"bob-account","email":"bob@example.com"},` +
			`"commit":{"author":{"name":"Ada","email":"ada@example.com","date":"2026-01-01T00:00:00Z"},` +
			`"committer":{"name":"Bob","email":"bob@example.com","date":"2026-01-02T00:00:00Z"},"message":"Fix the reader\n\nThe body.\n\nCo-authored-by: Bob <bob@example.com>"},` +
			`"parents":[{"sha":"` + resolveParent1 + `"},{"sha":"` + resolveParent2 + `"}]}]`,
	})
	page, err := h.client.ListCommits(t.Context(), githubTestRef(), "main")
	if err != nil || len(page.Items) != 1 || !sameCommit(&page.Items[0], &resolveWant) {
		t.Errorf("ListCommits = (%+v, %v), want %+v alone", page, err, resolveWant)
	}
}

// A later page answered 404 is the page's own not-found refusal on GitHub and
// GitLab, whose lists answer a path no commit touched with no row.
func TestListCommitsRefusesAResumedPageAnswered404(t *testing.T) {
	for family, open := range map[string]func(t *testing.T) (func(after Cursor) (Page[Commit], error), func()){
		"github": func(t *testing.T) (func(Cursor) (Page[Commit], error), func()) {
			const list = "GET /api/v3/repos/example/example/commits"
			h := githubNewHarness(t, map[string]string{
				"GET /api/v3/repos/example/example/commits/main": resolveSHA,
				list: `[{"sha":"` + resolveSHA + `","commit":{"message":"m"},"parents":[]}]`,
			})
			h.instance.answerHeaders(list, http.Header{"Link": {`<https://api.github.com/x?page=2>; rel="next"`}})
			return func(after Cursor) (Page[Commit], error) {
					return h.client.ListCommits(t.Context(), githubTestRef(), "main", WithPath("docs"), WithAfter(after))
				}, func() {
					h.instance.mu.Lock()
					defer h.instance.mu.Unlock()
					h.instance.routes[list], h.instance.statuses[list] = `{"message":"Not Found"}`, http.StatusNotFound
				}
		},
		"gitlab": func(t *testing.T) (func(Cursor) (Page[Commit], error), func()) {
			const list = "GET /api/v4/projects/example%2Fexample/repository/commits"
			h := gitlabNewHarness(t, map[string]string{
				list + "/main": `{"id":"` + resolveSHA + `"}`,
				list:           `[{"id":"` + resolveSHA + `","parent_ids":[]}]`,
			})
			h.instance.answerHeader("X-Next-Page", "2")
			return func(after Cursor) (Page[Commit], error) {
					return h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main", WithPath("docs"), WithAfter(after))
				}, func() {
					h.instance.mu.Lock()
					defer h.instance.mu.Unlock()
					h.instance.routes[list], h.instance.statuses[list] = `{"message":"404 Not found"}`, http.StatusNotFound
				}
		},
	} {
		t.Run(family, func(t *testing.T) {
			list, gone := open(t)
			first, err := list("")
			if err != nil || first.Next == "" {
				t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation", first, err)
			}
			gone()
			if _, err := list(first.Next); codeOf(err) != CodeRepoOrPRNotVisible {
				t.Errorf("the resume answered 404 = %v, want the repository's not-found refusal", err)
			}
		})
	}
}

func TestListCommitsEndsAtTheLastPageNumber(t *testing.T) {
	set, err := resolveHistory(nil)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	const lastSHA = "89abcdef0123456789abcdef0123456789abcdef"
	last := Partial{Reason: PartialResultWindow, Fetched: 1}
	githubRow := func(sha string) string { return `[{"sha":"` + sha + `","commit":{"message":"m"},"parents":[]}]` }
	const githubList = "GET /api/v3/repos/example/example/commits"
	github := func(t *testing.T, header http.Header) (*githubHarness, Page[Commit], error) {
		t.Helper()
		h := githubNewHarness(t, map[string]string{githubList: githubRow(resolveSHA)})
		h.instance.answerHeaders(githubList, header)
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: githubTestRef().Encode(), Ref: "main"}, &set)
		before := Cursor(pages.MintPinned(githubCommitsPrefix, transport.Pin(resolveSHA), math.MaxInt-1))
		page, err := h.client.ListCommits(t.Context(), githubTestRef(), "main", WithAfter(before))
		if sent := h.instance.query(githubList, "page"); err != nil || page.Next == "" || sent != strconv.Itoa(math.MaxInt-1) {
			t.Fatalf("ListCommits at page MaxInt-1 = (%+v, %v) sent page %s, want a continuation", page, err, sent)
		}
		if len(page.Items) != 1 || page.Items[0].SHA != resolveSHA {
			t.Errorf("ListCommits at page MaxInt-1 answered %+v, want its row %s", page.Items, resolveSHA)
		}
		h.instance.mu.Lock()
		h.instance.routes[githubList] = githubRow(lastSHA)
		h.instance.mu.Unlock()
		end, err := h.client.ListCommits(t.Context(), githubTestRef(), "main", WithAfter(page.Next))
		if sent := h.instance.query(githubList, "page"); sent != strconv.Itoa(math.MaxInt) {
			t.Errorf("ListCommits from the minted continuation sent page %s, want %d", sent, math.MaxInt)
		}
		return h, end, err
	}
	t.Run("github", func(t *testing.T) {
		_, end, err := github(t, http.Header{"Link": {`<https://api.github.com/x>; rel="next"`}})
		if err != nil || len(end.Items) != 1 || end.Items[0].SHA != lastSHA || end.Next != "" || end.Partial == nil || *end.Partial != last {
			t.Errorf("ListCommits at page MaxInt = (%+v, %v), want its row %s, no continuation and %+v", end, err, lastSHA, last)
		}
	})
	t.Run("github_sso_withheld", func(t *testing.T) {
		_, end, err := github(t, http.Header{"Link": {`<https://api.github.com/x>; rel="next"`}, "X-Github-Sso": {githubSSOPartial}})
		if err != nil || len(end.Items) != 1 || end.Items[0].SHA != lastSHA || end.Next != "" {
			t.Errorf("ListCommits at page MaxInt = (%+v, %v), want its row %s and no continuation", end, err, lastSHA)
		}
		ssoWithheld(t, "ListCommits at page MaxInt", end.Partial, 1)
	})
	// GitHub's 304 omits the Link field, so a full page revalidated at the
	// last page number ends the walk partial: rows may remain.
	t.Run("github_revalidated_full_page_without_a_link", func(t *testing.T) {
		var (
			mu   sync.Mutex
			sent []string
			tags [][]string
		)
		h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
			q, tag := r.URL.Query(), r.Header.Get("If-None-Match")
			mu.Lock()
			sent = append(sent, r.Method+" "+r.URL.EscapedPath()+"?"+q.Encode())
			tags = append(tags, slices.Clone(r.Header.Values("If-None-Match")))
			mu.Unlock()
			w.Header().Set("Etag", `W/"last"`)
			if tag == `W/"last"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			githubWrite(t, w, githubRow(lastSHA))
		})
		one, err := resolveHistory([]ListOption{WithPageBound(1)})
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: githubTestRef().Encode(), Ref: "main"}, &one)
		at := Cursor(pages.MintPinned(githubCommitsPrefix, transport.Pin(resolveSHA), math.MaxInt))
		fresh, err := h.client.ListCommits(t.Context(), githubTestRef(), "main", WithPageBound(1), WithAfter(at))
		if err != nil || len(fresh.Items) != 1 || fresh.Items[0].SHA != lastSHA || fresh.Next != "" || fresh.Partial != nil {
			t.Errorf("ListCommits of a full page at MaxInt with no Link = (%+v, %v), want its row %s and a complete end", fresh, err, lastSHA)
		}
		held, err := h.client.ListCommits(t.Context(), githubTestRef(), "main", WithPageBound(1), WithAfter(at))
		if err != nil || len(held.Items) != 1 || held.Items[0].SHA != lastSHA || held.Next != "" || held.Partial == nil || *held.Partial != last {
			t.Errorf("ListCommits of that page revalidated = (%+v, %v), want the held row %s, no continuation and %+v", held, err, lastSHA, last)
		}
		read := githubList + "?" + url.Values{"page": {strconv.Itoa(math.MaxInt)}, "per_page": {"1"}, "sha": {resolveSHA}}.Encode()
		mu.Lock()
		defer mu.Unlock()
		if want := []string{read, read}; !slices.Equal(sent, want) {
			t.Errorf("ListCommits sent %q, want %q: the pinned commit's page at MaxInt, read and then revalidated", sent, want)
		}
		if want := [][]string{nil, {`W/"last"`}}; !slices.EqualFunc(tags, want, func(a, b []string) bool { return slices.Equal(a, b) }) {
			t.Errorf("ListCommits sent If-None-Match %q, want %q: none on the read, the entity tag alone on the revalidation", tags, want)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		const list = "GET /api/v4/projects/example%2Fexample/repository/commits"
		h := gitlabNewHarness(t, map[string]string{list: `[{"id":"` + resolveSHA + `","parent_ids":[]}]`})
		sentPage := func() string {
			h.instance.mu.Lock()
			defer h.instance.mu.Unlock()
			return h.instance.queries[list].Get("page")
		}
		h.instance.answerHeader("X-Next-Page", strconv.Itoa(math.MaxInt))
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: gitlabRepoRef("example/example").Encode(), Ref: "main"}, &set)
		before := Cursor(pages.MintPinned(gitlabCommitsPrefix, transport.Pin(resolveSHA), math.MaxInt-1))
		page, err := h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main", WithAfter(before))
		if sent := sentPage(); err != nil || page.Next == "" || sent != strconv.Itoa(math.MaxInt-1) {
			t.Fatalf("ListCommits at page MaxInt-1 = (%+v, %v) sent page %s, want a continuation", page, err, sent)
		}
		if len(page.Items) != 1 || page.Items[0].SHA != resolveSHA {
			t.Errorf("ListCommits at page MaxInt-1 answered %+v, want its row %s", page.Items, resolveSHA)
		}
		h.instance.mu.Lock()
		h.instance.routes[list] = `[{"id":"` + lastSHA + `","parent_ids":[]}]`
		h.instance.mu.Unlock()
		h.instance.answerHeader("X-Next-Page", strconv.FormatUint(uint64(math.MaxInt)+1, 10))
		end, err := h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main", WithAfter(page.Next))
		if sent := sentPage(); err != nil || len(end.Items) != 1 || end.Items[0].SHA != lastSHA || end.Next != "" || end.Partial == nil || *end.Partial != last || sent != strconv.Itoa(math.MaxInt) {
			t.Errorf("ListCommits at page MaxInt = (%+v, %v) sent page %s, want its row %s, no continuation and %+v", end, err, sent, lastSHA, last)
		}
	})
}

func TestListCommitsRefusesAContinuationPinnedToTheZeroID(t *testing.T) {
	set, err := resolveHistory(nil)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	zero := transport.Pin(strings.Repeat("0", 40))
	t.Run("github", func(t *testing.T) {
		h := githubNewHarness(t, nil)
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: githubTestRef().Encode(), Ref: "main"}, &set)
		before := h.instance.arrived()
		_, err := h.client.ListCommits(t.Context(), githubTestRef(), "main", WithAfter(Cursor(pages.MintPinned(githubCommitsPrefix, zero, 2))))
		if sent := h.instance.arrived(); codeOf(err) != CodeCursorInvalid || !slices.Equal(sent, before) {
			t.Errorf("GitHub ListCommits pinned to the zero id = %v after %v, want %s and nothing sent", err, sent, CodeCursorInvalid)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		h := gitlabNewHarness(t, nil)
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: gitlabRepoRef("example/example").Encode(), Ref: "main"}, &set)
		before := h.instance.count()
		_, err := h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main", WithAfter(Cursor(pages.MintPinned(gitlabCommitsPrefix, zero, 2))))
		if sent := h.instance.count(); codeOf(err) != CodeCursorInvalid || sent != before {
			t.Errorf("GitLab ListCommits pinned to the zero id = %v after %d request(s), want %s and nothing sent", err, sent, CodeCursorInvalid)
		}
	})
}

// A history answered as JSON null is no history: only an array, empty or
// not, is a page of one.
func TestListCommitsRefusesAHistoryAnsweredNull(t *testing.T) {
	gh := githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example/commits/main": resolveSHA,
		"GET /api/v3/repos/example/example/commits":      "null",
	})
	if _, err := gh.client.ListCommits(t.Context(), githubTestRef(), "main"); codeOf(err) != CodeAnswerMismatch {
		t.Errorf("GitHub ListCommits answered null = %v, want %s", err, CodeAnswerMismatch)
	}
	const list = "GET /api/v4/projects/example%2Fexample/repository/commits"
	gl := gitlabNewHarness(t, map[string]string{list + "/main": `{"id":"` + resolveSHA + `"}`, list: "null"})
	if _, err := gl.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main"); codeOf(err) != CodeAnswerMismatch {
		t.Errorf("GitLab ListCommits answered null = %v, want %s", err, CodeAnswerMismatch)
	}
	gh = githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example/commits/main": resolveSHA,
		"GET /api/v3/repos/example/example/commits":      "[]",
	})
	if page, err := gh.client.ListCommits(t.Context(), githubTestRef(), "main"); err != nil || len(page.Items) != 0 || page.Next != "" {
		t.Errorf("GitHub ListCommits answered [] = (%+v, %v), want an empty history", page, err)
	}
	gl = gitlabNewHarness(t, map[string]string{list + "/main": `{"id":"` + resolveSHA + `"}`, list: "[]"})
	if page, err := gl.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main"); err != nil || len(page.Items) != 0 || page.Next != "" {
		t.Errorf("GitLab ListCommits answered [] = (%+v, %v), want an empty history", page, err)
	}
}

// GitLab's commit list states its next page in x-next-page or a next link
// (lib/gitlab/pagination/offset_header_builder.rb), and the walk takes it only
// as the page right after this one, so the next page's own last-page signal
// ends it.
func TestGitLabListCommitsContinuesByTheStatedNextPage(t *testing.T) {
	const list = "GET /api/v4/projects/example%2Fexample/repository/commits"
	for name, c := range map[string]struct {
		header, code string
		values, end  []string
		next         bool
	}{
		"x_next_page":     {header: "X-Next-Page", values: []string{"2"}, end: []string{""}, next: true},
		"a_next_link":     {header: "Link", values: []string{`<https://gitlab.example/api/v4/x?page=2>; rel="next"`}, end: []string{`<https://gitlab.example/api/v4/x?page=1>; rel="first"`}, next: true},
		"a_keyset_link":   {header: "Link", values: []string{`<https://gitlab.example/api/v4/x?id_after=9>; rel="next"`}, code: CodeAnswerMismatch},
		"a_page_ahead":    {header: "X-Next-Page", values: []string{"3"}, code: CodeAnswerMismatch},
		"this_page_again": {header: "X-Next-Page", values: []string{"1"}, code: CodeAnswerMismatch},
		"not_a_page":      {header: "X-Next-Page", values: []string{"two"}, code: CodeAnswerMismatch},
		"a_list_of_pages": {header: "X-Next-Page", values: []string{"2, 3"}, code: CodeAnswerMismatch},
		"empty_then_next": {header: "X-Next-Page", values: []string{"", "2"}, code: CodeAnswerMismatch},
		"next_then_empty": {header: "X-Next-Page", values: []string{"2", ""}, code: CodeAnswerMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				list + "/main": `{"id":"` + resolveSHA + `"}`,
				list:           `[{"id":"` + resolveSHA + `","parent_ids":[]}]`,
			})
			h.instance.mu.Lock()
			h.instance.headers[c.header] = c.values
			h.instance.mu.Unlock()
			page, err := h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main")
			if c.code != "" {
				if codeOf(err) != c.code {
					t.Errorf("ListCommits under %s %q = %v, want %s", c.header, c.values, err, c.code)
				}
				return
			}
			if err != nil || len(page.Items) != 1 || (page.Next != "") != c.next {
				t.Fatalf("ListCommits under %s = (%d rows, Next %q, %v), want a continuation %v", c.header, len(page.Items), page.Next, err, c.next)
			}
			if !c.next {
				return
			}
			h.instance.mu.Lock()
			h.instance.headers[c.header] = c.end
			h.instance.mu.Unlock()
			again, err := h.client.ListCommits(t.Context(), gitlabRepoRef("example/example"), "main", WithAfter(page.Next))
			h.instance.mu.Lock()
			sent := h.instance.queries[list]
			h.instance.mu.Unlock()
			if err != nil || len(again.Items) != 1 || again.Items[0].SHA != resolveSHA || again.Next != "" ||
				sent.Get("page") != "2" || sent.Get("ref_name") != resolveSHA {
				t.Errorf("the resume = (%+v, %v) sent %v, want page 2 of the pinned commit's history", again, err, sent)
			}
		})
	}
}

// Each case reads a path history of 120 or 121 commits at a bound of 50
// whose first server page held 40 rows, under the limit of 50 the client
// sent, as an instance capping its pages at 40 serves them. A stride of 40
// leaves server page 1 + (count - 1) / 40 the rest; Forgejo from 16 strides
// by its range size and cuts each range to the cap, so a range of 50 leaves
// page 3 of 120 rows 100 to 119 and page 4 of 121 none
// (modules/git/repo_commit.go CommitsByFileAndRange at v16.0.0).
func TestGiteaListCommitsTellsAPathsRangeBeforeLeavingItsFirstPage(t *testing.T) {
	notFound := giteaReply{status: http.StatusNotFound, body: `{"message":"not found"}`}
	for _, test := range []struct {
		name, code  string
		total, page int
		last        giteaReply
		cut, next   bool
	}{
		{name: "a_stride_of_its_rows", total: 120, page: 3, last: gtCommitRows(gtSpan{total: 120, from: 80, to: 120}), next: true},
		{name: "a_stride_with_a_short_last_page", total: 121, page: 4, last: gtCommitRows(gtSpan{total: 121, from: 120, to: 121}), next: true},
		{name: "a_range_of_50_cut_to_40", total: 120, page: 3, last: gtCommitRows(gtSpan{total: 120, from: 100, to: 120}), cut: true},
		{name: "a_range_past_the_history", total: 121, page: 4, last: gtCommitRows(gtSpan{total: 121, from: 0, to: 0}), cut: true},
		{name: "another_count", total: 120, page: 3, last: gtCommitRows(gtSpan{total: 121, from: 80, to: 120}), code: CodeAnswerMismatch},
		{name: "no_count", total: 120, page: 3, last: giteaReply{body: "[]"}, code: CodeAnswerMismatch},
		{name: "no_list", total: 120, page: 3, last: giteaReply{body: "null", header: http.Header{"X-Total-Count": {"120"}}}, code: CodeAnswerMismatch},
		{name: "rows_no_stride_explains", total: 120, page: 3, last: gtCommitRows(gtSpan{total: 120, from: 100, to: 125}), code: CodeAnswerMismatch},
		{name: "more_rows_than_its_stride_leaves", total: 120, page: 3, last: gtCommitRows(gtSpan{total: 120, from: 79, to: 120}), code: CodeAnswerMismatch},
		{name: "not_found", total: 120, page: 3, last: notFound, code: CodeRepoOrPRNotVisible},
	} {
		t.Run(test.name, func(t *testing.T) {
			pageOne, last := gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}), gtCommitsAt(gtList{page: test.page, limit: 50, path: "docs"})
			h := giteaCommitsHarness(t, map[string]giteaReply{pageOne: gtCommitRows(gtSpan{total: test.total, from: 0, to: 40}), last: test.last})
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(50), WithPath("docs"))
			if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve, pageOne, last}) {
				t.Errorf("ListCommits sent %v, want the resolve, server page 1 and server page %d", sent, test.page)
			}
			if test.code != "" {
				if codeOf(err) != test.code || len(page.Items) != 0 {
					t.Errorf("ListCommits = (%d rows, %v), want %s and no row", len(page.Items), err, test.code)
				}
				return
			}
			if err != nil || len(page.Items) != 40 || page.Items[0].SHA != gtCommitID(0) || page.Items[39].SHA != gtCommitID(39) || page.Total == nil || *page.Total != test.total || (page.Next != "") != test.next {
				t.Fatalf("ListCommits = (%d rows, Total %v, Next %q, %v), want rows 0 to 39 of %d, a continuation %v", len(page.Items), page.Total, page.Next, err, test.total, test.next)
			}
			switch p := page.Partial; {
			case !test.cut && p != nil:
				t.Errorf("Partial = %+v, want none", p)
			case test.cut && (p == nil || p.Reason != PartialResultWindow || p.Fetched != 40 || p.OmittedAtLeast != test.total-40):
				t.Errorf("Partial = %+v, want result_window, Fetched 40, OmittedAtLeast %d", p, test.total-40)
			}
		})
	}
}

// The read that tells the range comes only where a stride is in doubt: a
// first page of the whole history, one holding more rows than the limit sent
// (a whole range of 60 under a cap of 50, which Gitea and Forgejo before 16
// serve), a call whose slice ends inside the page, and a walk without a path
// read no further page; where a history is a whole number of strides, the
// last page full proves it. The read is billed and returns no page, so a
// budget of 1 marks the call's page pagination_cap.
func TestGiteaListCommitsReadsTheRangeOnlyWhereAStrideIsInDoubt(t *testing.T) {
	for _, test := range []struct {
		name   string
		list   gtList
		bound  int
		first  gtSpan
		probe  *gtSpan
		budget int
	}{
		{name: "the_whole_history", list: gtList{page: 1, limit: 50, path: "docs"}, bound: 50, first: gtSpan{total: 40, from: 0, to: 40}},
		{name: "a_whole_range_past_the_limit", list: gtList{page: 1, limit: 50, path: "docs"}, bound: 100, first: gtSpan{total: 120, from: 0, to: 60}},
		{name: "a_slice_inside_the_page", list: gtList{page: 1, limit: 50, path: "docs"}, bound: 10, first: gtSpan{total: 120, from: 0, to: 50}},
		{name: "no_path", list: gtList{page: 1, limit: 10}, bound: 10, first: gtSpan{total: 120, from: 0, to: 10}},
		{name: "a_history_of_whole_strides", list: gtList{page: 1, limit: 50, path: "docs"}, bound: 50, first: gtSpan{total: 100, from: 0, to: 50}, probe: &gtSpan{total: 100, from: 50, to: 100}},
		{name: "a_budget_of_one", list: gtList{page: 1, limit: 50, path: "docs"}, bound: 50, first: gtSpan{total: 100, from: 0, to: 50}, probe: &gtSpan{total: 100, from: 50, to: 100}, budget: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := map[string]giteaReply{gtCommitsAt(test.list): gtCommitRows(test.first)}
			want := []string{gtResolve, gtCommitsAt(test.list)}
			if test.probe != nil {
				probe := test.list
				probe.page = 2
				replies[gtCommitsAt(probe)] = gtCommitRows(*test.probe)
				want = append(want, gtCommitsAt(probe))
			}
			var opts []Option
			if test.budget > 0 {
				opts = append(opts, WithListPages(test.budget))
			}
			h := giteaCommitsHarness(t, replies, opts...)
			list := []ListOption{WithPageBound(test.bound)}
			if test.list.path != "" {
				list = append(list, WithPath(test.list.path))
			}
			page, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", list...)
			if sent := h.instance.arrived(); !slices.Equal(sent, want) {
				t.Errorf("ListCommits sent %v, want %v", sent, want)
			}
			rows := min(test.bound, test.first.to)
			if err != nil || len(page.Items) != rows || (page.Next == "") != (rows == test.first.total) {
				t.Fatalf("ListCommits = (%d rows, Next %q, %v), want %d rows and a continuation where rows remain", len(page.Items), page.Next, err, rows)
			}
			if capped := page.Partial != nil && page.Partial.Reason == PartialPaginationCap; capped != (test.budget == 1) || page.Partial != nil && !capped {
				t.Errorf("Partial = %+v, want pagination_cap %v and no other marker", page.Partial, test.budget == 1)
			}
		})
	}
}

// A path walk's continuation comes from a public call at a bound of 10 and
// resumes inside server page 1, the call serving its last slice reading the
// range; it is refused unsent under another bound, and under another held
// maximum before any request; under a zero page budget it comes back
// unread, marked pagination_cap. One in the encoding a walk without a path
// mints, as an earlier path walk at a bound of 50 holds with its limit the
// held maximum, is refused before any request.
func TestGiteaListCommitsResumesAPathWalkInItsOwnEncoding(t *testing.T) {
	pageOne, last := gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}), gtCommitsAt(gtList{page: 3, limit: 50, path: "docs"})
	h := giteaCommitsHarness(t, map[string]giteaReply{pageOne: gtCommitRows(gtSpan{total: 120, from: 0, to: 50}), last: gtCommitRows(gtSpan{total: 120, from: 100, to: 120})})
	opts := []ListOption{WithPageBound(10), WithPath("docs")}
	page, err := h.client.ListCommits(t.Context(), giteaTestRef(), "main", opts...)
	if err != nil || len(page.Items) != 10 || page.Next == "" {
		t.Fatalf("Setup: the first page = (%d rows, %v), want 10 and a continuation", len(page.Items), err)
	}
	first := page.Next
	for i := 1; i < 5; i++ {
		before := len(h.instance.arrived())
		page, err = h.client.ListCommits(t.Context(), giteaTestRef(), "main", append(slices.Clip(opts), WithAfter(page.Next))...)
		want := []string{pageOne}
		if i == 4 {
			want = append(want, last)
		}
		if sent := h.instance.arrived()[before:]; err != nil || len(page.Items) != 10 || page.Items[0].SHA != gtCommitID(10*i) || page.Next == "" || !slices.Equal(sent, want) {
			t.Errorf("the resume at row %d = (%d rows, %v), sent %v, want rows %d to %d, a continuation and %v", 10*i, len(page.Items), err, sent, 10*i, 10*i+9, want)
		}
	}
	t.Run("another_bound", func(t *testing.T) {
		before := len(h.instance.arrived())
		if _, err := h.client.ListCommits(t.Context(), giteaTestRef(), "main", WithPageBound(20), WithPath("docs"), WithAfter(first)); codeOf(err) != CodeCursorInvalid || len(h.instance.arrived()) != before {
			t.Errorf("the resume at a bound of 20 = %v after %v, want %s and nothing sent", err, h.instance.arrived()[before:], CodeCursorInvalid)
		}
	})
	t.Run("another_maximum", func(t *testing.T) {
		held := giteaNewHarnessOver(t, h.instance, time.Now)
		held.driver.maxItems = 40
		before := len(h.instance.arrived())
		if _, err := held.client.ListCommits(t.Context(), giteaTestRef(), "main", append(slices.Clip(opts), WithAfter(first))...); codeOf(err) != CodeCursorInvalid || len(h.instance.arrived()) != before {
			t.Errorf("the resume holding a maximum of 40 = %v after %v, want %s and nothing sent", err, h.instance.arrived()[before:], CodeCursorInvalid)
		}
	})
	t.Run("a_zero_budget", func(t *testing.T) {
		zero := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(0))
		zero.driver.maxItems = 40
		before := len(h.instance.arrived())
		page, err := zero.client.ListCommits(t.Context(), giteaTestRef(), "main", append(slices.Clip(opts), WithAfter(first))...)
		if err != nil || page.Next != first || page.Partial == nil || page.Partial.Reason != PartialPaginationCap || len(h.instance.arrived()) != before {
			t.Errorf("the resume under a zero budget = (%+v, %v), want its continuation back, pagination_cap and nothing sent", page, err)
		}
	})
	t.Run("the_other_encoding", func(t *testing.T) {
		wide := []ListOption{WithPageBound(50), WithPath("docs")}
		set, err := resolveHistory(wide)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		pages := h.driver.core.PageCall(transport.CallName{Op: "ListCommits", Scope: giteaTestRef().Encode(), Ref: "main"}, &set)
		after := Cursor(pages.MintPinned(giteaCommitsPrefix, transport.Pin(filesCommit), 2, 0, 50, 50, 120))
		before := len(h.instance.arrived())
		if _, err := h.client.ListCommits(t.Context(), giteaTestRef(), "main", append(wide, WithAfter(after))...); codeOf(err) != CodeCursorInvalid || len(h.instance.arrived()) != before {
			t.Errorf("ListCommits under WithPath after %q = %v, want %s and nothing sent", after, err, CodeCursorInvalid)
		}
	})
}
