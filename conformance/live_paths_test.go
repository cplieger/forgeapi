package conformance

import (
	"context"
	"encoding/json"
	"fmt"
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
// history names, newest first, each page by the cursor of the page before,
// which keeps the commit the first resolved. A default names three, so a first
// page's cursor and a resumed page's are both followed.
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
// pushed commit, so the push is visible: a client that resolved the branch
// afresh would then answer the formerly newest commit, not the older one.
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

// The path reads' variables pick their subject, and a setting that misnames
// it is refused, naming each variable at fault.
func TestTheLivePathReadsTakeBothVariablesOrTheDefaultProject(t *testing.T) {
	p := spec.GitHub
	d := defaultSubjects[p]
	pair, sha256ID, sha256Parent := []string{"FILE", "DIR"}, strings.Repeat("e", 64), strings.Repeat("d", 64)
	for _, test := range []struct {
		name, file, dir, hist        string
		repo, ref, wFile, wDir, blob string
		wantNames                    []string
		history                      []string
		entry                        int
		more                         bool
	}{
		{name: "none", repo: d.repo, ref: d.at, wFile: d.file, wDir: d.dir, blob: d.blob, history: d.history[:], more: true},
		{name: "both", file: "a/b.txt", dir: "a", repo: "example/sandbox", ref: "main", wFile: "a/b.txt", wDir: "a"},
		{name: "both_with_a_history", file: "a/b.txt", dir: "a", hist: headSHA + "," + parentSHA, repo: "example/sandbox", ref: "main", wFile: "a/b.txt", wDir: "a", history: []string{headSHA, parentSHA}},
		{name: "file_alone", file: "a/b.txt", wantNames: pair},
		{name: "dir_alone", dir: "a", wantNames: pair},
		{name: "a_history_alone", hist: headSHA + "," + parentSHA, wantNames: []string{"HISTORY", "FILE", "DIR"}},
		{name: "a_sha256_history", file: "a/b.txt", dir: "a", hist: sha256ID + "," + sha256Parent, repo: "example/sandbox", ref: "main", wFile: "a/b.txt", wDir: "a", history: []string{sha256ID, sha256Parent}},
		{name: "a_history_of_one", file: "a/b.txt", dir: "a", hist: headSHA, wantNames: []string{"HISTORY"}},
		{name: "a_history_naming_a_short_id", file: "a/b.txt", dir: "a", hist: headSHA + ",9e8d7c6", wantNames: []string{"HISTORY"}, entry: 2},
		{name: "a_history_naming_an_uppercase_id", file: "a/b.txt", dir: "a", hist: headSHA + "," + strings.ToUpper(parentSHA), wantNames: []string{"HISTORY"}, entry: 2},
		{name: "a_history_naming_the_null_id", file: "a/b.txt", dir: "a", hist: headSHA + "," + strings.Repeat("0", 40), wantNames: []string{"HISTORY"}, entry: 2},
		{name: "a_history_naming_a_commit_twice", file: "a/b.txt", dir: "a", hist: headSHA + "," + parentSHA + "," + headSHA, wantNames: []string{"HISTORY"}, entry: 3},
		{name: "a_history_of_two_widths", file: "a/b.txt", dir: "a", hist: headSHA + "," + sha256ID, wantNames: []string{"HISTORY"}, entry: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(liveVar(p, "REPO"), "example/sandbox")
			t.Setenv(liveVar(p, "REF"), "main")
			t.Setenv(liveVar(p, "FILE"), test.file)
			t.Setenv(liveVar(p, "DIR"), test.dir)
			t.Setenv(liveVar(p, "HISTORY"), test.hist)
			s := liveSubject(p)
			err := livePaths(&s)
			if test.wantNames != nil {
				want := make([]string, 0, len(test.wantNames)+1)
				for _, name := range test.wantNames {
					want = append(want, liveVar(p, name))
				}
				if test.entry > 0 {
					want = append(want, fmt.Sprintf("entry %d ", test.entry))
				}
				for _, w := range want {
					if err == nil || !strings.Contains(err.Error(), w) {
						t.Errorf("livePaths with FILE %q, DIR %q and HISTORY %q = %v, want an error naming %q", test.file, test.dir, test.hist, err, w)
					}
				}
				return
			}
			if err != nil || s.repo.Selector != test.repo || s.ref != test.ref || s.file != test.wFile || s.dir != test.wDir || s.blob != test.blob || !slices.Equal(s.history, test.history) || s.historyMore != test.more {
				t.Errorf("livePaths = %v: %s at %s, %s and %s, blob %q, history %q (more %t); want %s at %s, %s and %s, blob %q, history %q (more %t)",
					err, s.repo.Selector, s.ref, s.file, s.dir, s.blob, s.history, s.historyMore, test.repo, test.ref, test.wFile, test.wDir, test.blob, test.history, test.more)
			}
		})
	}
}

// Every default records its file: a full blob id, a pinned commit, three
// distinct commits of the file's history, and the file below its directory.
func TestEveryDefaultSubjectRecordsItsFile(t *testing.T) {
	for p, d := range defaultSubjects {
		ids := d.history[:]
		if !objectID(d.blob) || !objectID(d.at) || slices.ContainsFunc(ids, func(id string) bool { return !objectID(id) }) ||
			len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) || !strings.HasPrefix(d.file, d.dir+"/") {
			t.Errorf("the %s default records blob %q at %q, history %q, file %s in %s; want full ids, three distinct commits and the file below its directory", p, d.blob, d.at, ids, d.file, d.dir)
		}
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

// A live repository read of a subject that records its file holds the
// answer to that record.
func TestTheLiveRepoReadsHoldARecordedSubjectToItsRecord(t *testing.T) {
	s := canonicalSubject(spec.GitHub)
	s.ref, s.blob = targetBranch, fileBlobSHA
	s.history, s.historyMore = []string{headSHA, parentSHA}, true
	whole, deep := s, s
	whole.historyMore = false
	deep.file = dirPath + "/sub/b.txt"
	file := forgeapi.File{Path: s.file, Ref: s.ref, SHA: fileBlobSHA, Size: int64(len(fileContent)), Content: []byte(fileContent)}
	otherBlob := file
	otherBlob.SHA = dirTreeSHA
	row := forgeapi.DirEntry{Name: "a.txt", Path: filePath, SHA: fileBlobSHA, Kind: forgeapi.EntryFile}
	sub := forgeapi.DirEntry{Name: "sub", Path: dirPath + "/sub", SHA: dirTreeSHA, Kind: forgeapi.EntryDir}
	otherRow, rowAsDir, subFile := row, row, sub
	otherRow.SHA, rowAsDir.Kind, subFile.Kind = dirTreeSHA, forgeapi.EntryDir, forgeapi.EntryFile
	dir := func(rows ...forgeapi.DirEntry) forgeapi.Page[forgeapi.DirEntry] {
		return forgeapi.Page[forgeapi.DirEntry]{Items: rows}
	}
	history := func(next forgeapi.Cursor, ids ...string) forgeapi.Page[forgeapi.Commit] {
		page := forgeapi.Page[forgeapi.Commit]{Next: next}
		for _, id := range ids {
			page.Items = append(page.Items, forgeapi.Commit{SHA: id})
		}
		return page
	}
	older := strings.Repeat("c", 40)
	for _, test := range []struct {
		name    string
		s       subject
		method  string
		got     any
		passing bool
	}{
		{"its_blob", s, "Client.ReadFile", file, true},
		{"another_blob", s, "Client.ReadFile", otherBlob, false},
		{"its_file_row", s, "Client.ListDir", dir(sub, row), true},
		{"its_file_under_another_blob", s, "Client.ListDir", dir(otherRow), false},
		{"its_file_listed_as_a_directory", s, "Client.ListDir", dir(rowAsDir), false},
		{"no_row_for_its_file", s, "Client.ListDir", dir(sub), false},
		{"the_directory_on_its_path", deep, "Client.ListDir", dir(row, sub), true},
		{"a_file_where_its_path_has_a_directory", deep, "Client.ListDir", dir(subFile), false},
		{"its_history_and_older_ones", s, "Client.ListCommits", history("", headSHA, parentSHA, older), true},
		{"a_history_starting_off_its_record", s, "Client.ListCommits", history("", parentSHA, headSHA), false},
		{"a_history_leaving_its_record_second", s, "Client.ListCommits", history("", headSHA, older), false},
		{"its_whole_history", whole, "Client.ListCommits", history("", headSHA, parentSHA), true},
		{"a_last_page_short_of_its_whole_history", whole, "Client.ListCommits", history("", headSHA), false},
		{"a_page_of_its_whole_history_with_more", whole, "Client.ListCommits", history("next", headSHA), true},
		{"a_page_past_its_whole_history_with_more", whole, "Client.ListCommits", history("next", headSHA, parentSHA, older), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			op, ok := operationFor(test.method)
			if !ok || op.holds == nil {
				t.Fatalf("Setup: %s declares no live holds", test.method)
			}
			e := requireEntry(t, spec.GitHub, test.method)
			if failures := op.holds(&e, test.s, test.got); (len(failures) == 0) != test.passing {
				t.Errorf("%s's holds on %s, %s over %+v = %q, want passing %t", test.method, test.s.file, test.s.dir, test.got, failures, test.passing)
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
