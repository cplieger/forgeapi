package conformance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// liveWire is a wire of this test's own for a live client, its idle
// connections closed when the test ends, since the client's Close leaves a
// replaced wire to its owner.
func liveWire(t *testing.T) *http.Transport {
	t.Helper()
	w := &http.Transport{}
	t.Cleanup(w.CloseIdleConnections)
	return w
}

// liveReadClient is a client of product p's instance at base, sending the
// lane's token where one is set, for a live case outside the table's run.
func liveReadClient(t *testing.T, p spec.Product, base, token string) *forgeapi.Client {
	t.Helper()
	opts := liveOptions(base, &counting{next: liveWire(t)})
	conn := pin(forgeapi.Connection{WebBaseURL: base, Anonymous: token == ""}, family(p))
	if token != "" {
		var err error
		if conn, err = static(conn, token, opts...); err != nil {
			t.Fatalf("Setup: NewStaticSource for %s: %v", base, err)
		}
	}
	c, err := guard(func() (*forgeapi.Client, error) { return newClient(p, conn, opts...) })
	if err != nil {
		t.Fatalf("Setup: %s client for %s: %v", p, base, err)
	}
	t.Cleanup(c.Close)
	return c
}

// A path's history read one commit a page lists the commits the subject's
// history names, newest first, each later page read from the commit the first
// resolved. On GitHub and GitLab a default project's pinned commit is a merge,
// which the history leaves out, as the fakes' walk does.
func TestLiveAPathHistoryReadsInOrderAcrossPages(t *testing.T) {
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			base := os.Getenv(liveURLVar(p))
			if base == "" {
				t.Skipf("%s is unset, so no live instance is named for %s", liveURLVar(p), p)
			}
			s := liveSubject(p)
			if err := livePaths(&s); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if s.history == nil {
				t.Skipf("%s names no history of the lane's own file %s", liveVar(p, "HISTORY"), s.file)
			}
			c := liveReadClient(t, p, base, os.Getenv(liveTokenVar(p)))
			var after forgeapi.Cursor
			for i, sha := range s.history {
				page, err := c.ListCommits(t.Context(), s.repo, s.ref, forgeapi.WithPath(s.file), forgeapi.WithPageBound(1), forgeapi.WithAfter(after))
				more := i < len(s.history)-1 || s.historyMore
				if err != nil || len(page.Items) != 1 || page.Items[0].SHA != sha || (page.Next != "") != more {
					t.Fatalf("ListCommits(%s at %s, WithPath(%s)) page %d = %+v, %v, want %s alone and a next page %t", s.repo.Selector, s.ref, s.file, i+1, page, err, sha, more)
				}
				after = page.Next
			}
		})
	}
}

// A history resumed after a push to its branch reads on from the commit its
// first page resolved. The resume waits until a fresh read starts at the
// pushed commit, so a client reading the branch afresh would show it.
func TestLiveAHistoryResumedAfterAPushReadsOnFromItsFirstCommit(t *testing.T) {
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			l, ok := sandboxLane(p)
			if !ok {
				t.Skipf("%s, %s or %s is unset, or %s names another repository, so no sandbox is named", liveURLVar(p), liveTokenVar(p), liveVar(p, "SANDBOX"), liveVar(p, "REPO"))
			}
			bracketLane(t, l)
			branch := laneName("history")
			older, err := l.createBranchWithCommit(t.Context(), branch)
			if err != nil {
				t.Fatalf("Setup: making %s: %v", branch, err)
			}
			l.later(t, "deleting the branch the case made", func(ctx context.Context) error { return l.deleteBranch(ctx, branch) })
			newer, err := l.pushTo(t.Context(), branch, "history-newer")
			if err != nil {
				t.Fatalf("Setup: pushing to %s: %v", branch, err)
			}
			c := liveReadClient(t, p, os.Getenv(liveURLVar(p)), os.Getenv(liveTokenVar(p)))
			repo := liveSubject(p).repo
			first := firstPageAt(t, c, repo, branch, newer)
			pushed, err := l.pushTo(t.Context(), branch, "history-pushed")
			if err != nil {
				t.Fatalf("Setup: pushing to %s after the first page: %v", branch, err)
			}
			firstPageAt(t, c, repo, branch, pushed)
			second, err := c.ListCommits(t.Context(), repo, branch, forgeapi.WithPageBound(1), forgeapi.WithAfter(first.Next))
			if err != nil || len(second.Items) != 1 || second.Items[0].SHA != older {
				t.Errorf("ListCommits(%s) resumed after a push of %s = %+v, %v, want %s alone, the commit before the first page's", branch, pushed, second, err, older)
			}
		})
	}
}

// A push is one request onto the branch's own head on every product and
// names no branch to start from; a new branch's commit on GitLab and the
// Gitea family is one request from the other branch's head.
func TestALanePushIsOneRequestOntoItsBranch(t *testing.T) {
	file := "/contents/forgeapi-live/" + laneName("k") + ".md"
	for _, test := range []struct {
		p                    spec.Product
		from, method, path   string
		answer, key, wantKey string
	}{
		{p: spec.GitHub, method: http.MethodPut, path: "/api/v3/repos/example/example" + file, answer: `{"commit":{"sha":"c1"}}`, key: "new_branch"},
		{p: spec.GitLab, method: http.MethodPost, path: "/api/v4/projects/example%2Fexample/repository/commits", answer: `{"id":"c1"}`, key: "start_branch"},
		{p: spec.GitLab, from: "main", method: http.MethodPost, path: "/api/v4/projects/example%2Fexample/repository/commits", answer: `{"id":"c1"}`, key: "start_branch", wantKey: "main"},
		{p: spec.Gitea, method: http.MethodPost, path: "/api/v1/repos/example/example" + file, answer: `{"commit":{"sha":"c1"}}`, key: "new_branch"},
		{p: spec.Forgejo, from: "main", method: http.MethodPost, path: "/api/v1/repos/example/example" + file, answer: `{"commit":{"sha":"c1"}}`, key: "new_branch", wantKey: "forgeapi-live-x"},
	} {
		t.Run(string(test.p)+"_from_"+test.from, func(t *testing.T) {
			var sent []string
			var body map[string]any
			l := memLane(test.p, func(w http.ResponseWriter, r *http.Request) {
				sent = append(sent, r.Method+" "+r.URL.EscapedPath())
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("Setup: decoding the commit's body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, test.answer); err != nil {
					t.Errorf("Setup: answering the commit: %v", err)
				}
			})
			got, err := l.commitFile(t.Context(), test.from, "forgeapi-live-x", laneName("k"), "commit")
			if err != nil || got != "c1" || !slices.Equal(sent, []string{test.method + " " + test.path}) {
				t.Errorf("commitFile from %q on %s = %q, %v after %q, want c1 after %s %s alone", test.from, test.p, got, err, sent, test.method, test.path)
			}
			wantBranch := "forgeapi-live-x"
			if test.p != spec.GitLab && test.from != "" {
				wantBranch = test.from
			}
			key, named := body[test.key]
			if body["branch"] != wantBranch || named != (test.wantKey != "") || named && key != test.wantKey {
				t.Errorf("commitFile from %q on %s sent branch %v and %s %v (%t), want %s and %q", test.from, test.p, body["branch"], test.key, key, named, wantBranch, test.wantKey)
			}
		})
	}
}

// firstPageAt reads branch's first page of one commit until it starts at
// head, within resultWait: a read can still answer from before a push the
// forge has answered.
func firstPageAt(t *testing.T, c *forgeapi.Client, repo forgeapi.RepoRef, branch, head string) forgeapi.Page[forgeapi.Commit] {
	t.Helper()
	deadline := time.Now().Add(resultWait)
	for {
		page, err := c.ListCommits(t.Context(), repo, branch, forgeapi.WithPageBound(1))
		switch {
		case err != nil:
			t.Fatalf("Setup: reading %s's first page: %v", branch, err)
		case len(page.Items) == 1 && page.Items[0].SHA == head && page.Next != "":
			return page
		case time.Now().After(deadline):
			t.Fatalf("Setup: %s's first page still read %+v %s after the push of %s", branch, page, resultWait, head)
		}
		if err := sleepCtx(t.Context(), lanePoll); err != nil {
			t.Fatalf("Setup: waiting for %s's first page to start at %s: %v", branch, head, err)
		}
	}
}

// The path reads take the FILE and DIR variables together, on the live
// subject, with the HISTORY variable's whole history where it names one, or
// neither, which reads the default project's pinned commit; one without the
// other, or a history short of two full ids, misnames the subject.
func TestTheLivePathReadsTakeBothVariablesOrTheDefaultProject(t *testing.T) {
	p := spec.GitHub
	d := defaultSubjects[p]
	for _, test := range []struct {
		name, file, dir, hist  string
		repo, ref, wFile, wDir string
		wantErr                string
		history                []string
		more                   bool
	}{
		{name: "neither", repo: d.repo, ref: d.at, wFile: d.file, wDir: d.dir, history: d.history[:], more: true},
		{name: "both", file: "a/b.txt", dir: "a", repo: "example/sandbox", ref: "main", wFile: "a/b.txt", wDir: "a"},
		{name: "both_with_a_history", file: "a/b.txt", dir: "a", hist: headSHA + "," + parentSHA, repo: "example/sandbox", ref: "main", wFile: "a/b.txt", wDir: "a", history: []string{headSHA, parentSHA}},
		{name: "file_alone", file: "a/b.txt", wantErr: "FILE"},
		{name: "dir_alone", dir: "a", wantErr: "DIR"},
		{name: "a_history_of_one", file: "a/b.txt", dir: "a", hist: headSHA, wantErr: "HISTORY"},
		{name: "a_history_naming_a_short_id", file: "a/b.txt", dir: "a", hist: headSHA + ",9e8d7c6", wantErr: "HISTORY"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(liveVar(p, "REPO"), "example/sandbox")
			t.Setenv(liveVar(p, "REF"), "main")
			t.Setenv(liveVar(p, "FILE"), test.file)
			t.Setenv(liveVar(p, "DIR"), test.dir)
			t.Setenv(liveVar(p, "HISTORY"), test.hist)
			s := liveSubject(p)
			err := livePaths(&s)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), liveVar(p, test.wantErr)) {
					t.Errorf("livePaths with FILE %q, DIR %q and HISTORY %q = %v, want an error naming %s", test.file, test.dir, test.hist, err, liveVar(p, test.wantErr))
				}
				return
			}
			if err != nil || s.repo.Selector != test.repo || s.ref != test.ref || s.file != test.wFile || s.dir != test.wDir || !slices.Equal(s.history, test.history) || s.historyMore != test.more {
				t.Errorf("livePaths = %v: %s at %s, %s and %s, history %q (more %t); want %s at %s, %s and %s, history %q (more %t)",
					err, s.repo.Selector, s.ref, s.file, s.dir, s.history, s.historyMore, test.repo, test.ref, test.wFile, test.wDir, test.history, test.more)
			}
		})
	}
}

// A path read's price counts the components of the path its case reads, the
// configured one live, each directory on it one listing page.
func TestAPathReadsPriceCountsItsPathsComponents(t *testing.T) {
	s := canonicalSubject(spec.GitHub)
	s.file, s.dir = "a/b/c.txt", "a/b"
	for method, want := range map[string]int{"Client.ReadFile": 3, "Client.ListDir": 2} {
		op, ok := operationFor(method)
		if !ok {
			t.Fatalf("Setup: the contract declares no case for %s", method)
		}
		if got := op.pricedNames(s); got != want {
			t.Errorf("%s's priced names on %s and %s = %d, want %d", method, s.file, s.dir, got, want)
		}
	}
}

// A live repository read holds its answer to the subject it read: the zero
// answer, or one off its subject, fails, and the subject's own passes. A
// directory page's Total is the product's to state where the table says it
// can: at least its rows, more with a next page, exactly them without.
func TestTheLiveRepoReadsHoldTheirAnswersToTheirSubject(t *testing.T) {
	s := canonicalSubject(spec.GitHub)
	s.ref = targetBranch
	file := forgeapi.File{Path: s.file, Ref: s.ref, SHA: fileBlobSHA, Size: int64(len(fileContent)), Content: []byte(fileContent)}
	row := forgeapi.DirEntry{Name: "a.txt", Path: filePath, SHA: fileBlobSHA, Kind: forgeapi.EntryFile}
	commit := forgeapi.Commit{SHA: headSHA, Parents: []string{parentSHA}}
	shortSize, offPath, offRef, outside, short := file, file, file, row, commit
	shortSize.Size--
	offPath.Path = "docs/b.txt"
	offRef.Ref = headSHA
	outside.Path = "a.txt"
	short.Parents = []string{"9e8d7c6"}
	dir := func(total *int, next forgeapi.Cursor, rows ...forgeapi.DirEntry) forgeapi.Page[forgeapi.DirEntry] {
		return forgeapi.Page[forgeapi.DirEntry]{Items: rows, Total: total, Next: next}
	}
	for _, test := range []struct {
		name    string
		p       spec.Product
		method  string
		got     any
		passing bool
	}{
		{"a_file", spec.GitHub, "Client.ReadFile", file, true},
		{"the_zero_file", spec.GitHub, "Client.ReadFile", forgeapi.File{}, false},
		{"a_size_short_of_its_bytes", spec.GitHub, "Client.ReadFile", shortSize, false},
		{"another_path", spec.GitHub, "Client.ReadFile", offPath, false},
		{"another_ref", spec.GitHub, "Client.ReadFile", offRef, false},
		{"a_listing_stating_its_total", spec.Gitea, "Client.ListDir", dir(new(1), "", row), true},
		{"a_listing_with_a_next_page", spec.Forgejo, "Client.ListDir", dir(new(2), "next", row), true},
		{"a_listing_stating_no_total_it_can_state", spec.Gitea, "Client.ListDir", dir(nil, "", row), false},
		{"a_next_page_with_no_row_left", spec.Gitea, "Client.ListDir", dir(new(1), "next", row), false},
		{"a_total_past_the_last_page", spec.Gitea, "Client.ListDir", dir(new(2), "", row), false},
		{"a_listing_whose_product_cannot_state_a_total", spec.GitHub, "Client.ListDir", dir(nil, "", row), true},
		{"the_zero_listing", spec.GitHub, "Client.ListDir", dir(nil, ""), false},
		{"a_row_outside_the_directory", spec.GitHub, "Client.ListDir", dir(nil, "", outside), false},
		{"a_history", spec.GitHub, "Client.ListCommits", forgeapi.Page[forgeapi.Commit]{Items: []forgeapi.Commit{commit}}, true},
		{"the_zero_history", spec.GitHub, "Client.ListCommits", forgeapi.Page[forgeapi.Commit]{}, false},
		{"a_short_parent", spec.GitHub, "Client.ListCommits", forgeapi.Page[forgeapi.Commit]{Items: []forgeapi.Commit{short}}, false},
		{"a_commit", spec.GitHub, "Client.ResolveRef", commit, true},
		{"the_zero_commit", spec.GitHub, "Client.ResolveRef", forgeapi.Commit{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			op, ok := operationFor(test.method)
			if !ok || op.holds == nil {
				t.Fatalf("Setup: %s declares no live holds", test.method)
			}
			e := requireEntry(t, test.p, test.method)
			if failures := op.holds(&e, s, test.got); (len(failures) == 0) != test.passing {
				t.Errorf("%s's holds on %s over %+v = %q, want passing %t", test.method, test.p, test.got, failures, test.passing)
			}
		})
	}
}

// The anonymous live lane runs what the client serves an anonymous connection,
// as SUPPORT.md marks it: the four repository reads on every product, and
// never the pull request list, which every family's client refuses unsent.
func TestTheAnonymousLiveLaneRunsWhatTheClientServesAnonymously(t *testing.T) {
	for _, p := range spec.Products {
		got := anonymousReadNames(p)
		for _, method := range []string{"Client.ReadFile", "Client.ListDir", "Client.ListCommits", "Client.ResolveRef"} {
			if !slices.Contains(got, method) {
				t.Errorf("the anonymous live lane on %s runs %q, want %s among them", p, got, method)
			}
		}
		if slices.Contains(got, "Client.ListPRs") {
			t.Errorf("the anonymous live lane on %s runs %q, want no Client.ListPRs: the client refuses it an anonymous connection", p, got)
		}
	}
}
