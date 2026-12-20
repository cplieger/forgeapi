package conformance

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The canonical commit's message and parent, beside headSHA, and the file
// its docs directory holds: its path, its blob's id (git hash-object of its
// content) and its content.
const (
	commitMessage = "Example commit.\n\nThe example body."
	parentSHA     = "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"
	dirPath       = "docs"
	filePath      = "docs/a.txt"
	fileBlobSHA   = "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"
	fileContent   = "hello"
	dirTreeSHA    = "65829399355e5929e44741d637d52c614ac21bc3"
)

var repoReadOperations = []operation{
	{
		method: "Client.ReadFile",
		zero:   forgeapi.File{},
		path:   func(s subject) string { return s.file },
		holds:  fileHolds,
		ref:    targetBranch,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReadFile(ctx, s.repo, forgeapi.TreePath{Ref: s.ref, Path: s.file})
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.File)
			return []check{
				eq("Path", g.Path, filePath),
				eq("Ref", g.Ref, targetBranch),
				eq("SHA", g.SHA, fileBlobSHA),
				eq("Size", g.Size, int64(len(fileContent))),
				eq("Content", string(g.Content), fileContent),
			}
		},
	},
	{
		method: "Client.ListDir",
		zero:   forgeapi.Page[forgeapi.DirEntry]{},
		path:   func(s subject) string { return s.dir },
		holds:  dirHolds,
		ref:    targetBranch,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListDir(ctx, s.repo, forgeapi.TreePath{Ref: s.ref, Path: s.dir})
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.DirEntry]).Items) },
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.DirEntry])
			row := first(g.Items)
			return []check{
				eq("Items[].Name", row.Name, "a.txt"),
				eq("Items[].Path", row.Path, filePath),
				eq("Items[].SHA", row.SHA, fileBlobSHA),
				eq("Items[].Kind", row.Kind, forgeapi.EntryFile),
				absent("Items[].Size", row.Size, int64(len(fileContent)), int64(forgeapi.CountUnknown)),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}
		},
	},
	{
		method: "Client.ListCommits",
		zero:   forgeapi.Page[forgeapi.Commit]{},
		path:   func(s subject) string { return s.file },
		holds:  historyHolds,
		ref:    targetBranch,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListCommits(ctx, s.repo, s.ref, forgeapi.WithPath(s.file))
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.Commit]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.Commit])
			row := first(g.Items)
			return []check{
				eq("Items[].SHA", row.SHA, headSHA),
				eq("Items[].Message", row.Message, commitMessage),
				eq("Items[].Author", row.Author, accountName),
				eq("Items[].AuthoredAt", row.AuthoredAt, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
				eq("Items[].CommittedAt", row.CommittedAt, updatedAt),
				eq("Items[].WebURL", row.WebURL, commitWebURL(p)),
				eq("Items[].Parents", row.Parents, []string{parentSHA}),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("Total", g.Total, new(1)),
			}
		},
	},
	{
		method: "Client.ResolveRef",
		zero:   forgeapi.Commit{},
		holds: func(_ *spec.Entry, _ subject, got any) []string {
			return commitHolds("ResolveRef's commit", got.(forgeapi.Commit))
		},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ResolveRef(ctx, s.repo, s.ref)
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Commit)
			return []check{
				eq("SHA", g.SHA, headSHA),
				eq("Message", g.Message, commitMessage),
				eq("Author", g.Author, accountName),
				eq("AuthoredAt", g.AuthoredAt, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
				eq("CommittedAt", g.CommittedAt, updatedAt),
				eq("WebURL", g.WebURL, commitWebURL(p)),
				eq("Parents", g.Parents, []string{parentSHA}),
			}
		},
	},
}

func commitWebURL(p spec.Product) string {
	if p == spec.GitLab {
		return repoWebURL + "/-/commit/" + headSHA
	}
	return repoWebURL + "/commit/" + headSHA
}

// livePaths points a live path read at the file and directory the FILE and
// DIR variables name on the live subject, with the file's whole history where
// HISTORY lists it, or, where both are unset, at the product's default project
// at its pinned commit. A lane naming one without the other, or a history that
// is not two full ids or more, misnames its subject: an error, not a skip.
func livePaths(s *subject) error {
	file, dir := env(s.product, "FILE", ""), env(s.product, "DIR", "")
	switch {
	case file != "" && dir != "":
		s.file, s.dir = file, dir
		return liveHistory(s)
	case file == "" && dir == "":
		d := defaultSubjects[s.product]
		s.repo, s.ref, s.file, s.dir = liveRepo(s.product, d.repo), d.at, d.file, d.dir
		s.history, s.historyMore = d.history[:], true
		return nil
	}
	return fmt.Errorf("%s = %q and %s = %q, want both set, naming a file and a directory on the live subject, or neither",
		liveVar(s.product, "FILE"), file, liveVar(s.product, "DIR"), dir)
}

// liveHistory reads the HISTORY variable onto s: the configured file's whole
// history at the ref, newest first, its full commit ids comma-separated.
func liveHistory(s *subject) error {
	raw := env(s.product, "HISTORY", "")
	if raw == "" {
		return nil
	}
	ids := strings.Split(raw, ",")
	if len(ids) < 2 || slices.ContainsFunc(ids, func(id string) bool { return !objectID(id) }) {
		return fmt.Errorf("%s = %q, want the file's whole history at the ref, two full commit ids or more, newest first", liveVar(s.product, "HISTORY"), raw)
	}
	s.history = ids
	return nil
}

// fileHolds is what a live file read must hold of the file it read: the
// path and ref it was asked for, a full blob id, and a size that counts its
// bytes.
func fileHolds(_ *spec.Entry, s subject, got any) []string {
	g := got.(forgeapi.File)
	if g.Path == s.file && g.Ref == s.ref && objectID(g.SHA) && g.Size == int64(len(g.Content)) {
		return nil
	}
	return []string{fmt.Sprintf("ReadFile(%s at %s) = Path %q, Ref %q, SHA %q, Size %d for %d bytes, want that path and ref, a full blob id and the size of its bytes",
		s.file, s.ref, g.Path, g.Ref, g.SHA, g.Size, len(g.Content))}
}

// dirHolds is what a live directory page must hold of the directory it read:
// a row at least, since git keeps no empty tree, each one path component
// under the directory with a full object id, and, where the table does not
// say the product cannot state one, a Total: more than the first page's rows
// with a next page, exactly them without.
func dirHolds(e *spec.Entry, s subject, got any) []string {
	g := got.(forgeapi.Page[forgeapi.DirEntry])
	if len(g.Items) == 0 {
		return []string{fmt.Sprintf("ListDir(%s at %s) answered no row, want its entries: git keeps no empty tree", s.dir, s.ref)}
	}
	var out []string
	for _, row := range g.Items {
		if row.Name == "" || strings.Contains(row.Name, "/") || row.Path != s.dir+"/"+row.Name || !objectID(row.SHA) {
			out = append(out, fmt.Sprintf("ListDir(%s at %s) row %+v, want one path component under %s and a full object id", s.dir, s.ref, row, s.dir))
		}
	}
	if d, departs := departureFor(e, "Total"); departs && d.Kind == spec.CannotSupply {
		return out
	}
	switch t := g.Total; {
	case t == nil:
		out = append(out, fmt.Sprintf("ListDir(%s at %s) stated no Total, want one: the table says %s states it", s.dir, s.ref, e.Product))
	case g.Next != "" && *t <= len(g.Items), g.Next == "" && *t != len(g.Items):
		out = append(out, fmt.Sprintf("ListDir(%s at %s) = Total %d for %d row(s) and Next %q, want more than the rows with a next page, exactly them without", s.dir, s.ref, *t, len(g.Items), g.Next))
	}
	return out
}

// historyHolds is what a live history page must hold: a row at least, since
// the commit that made the file at the ref touched it, each a commit with full
// ids.
func historyHolds(_ *spec.Entry, s subject, got any) []string {
	g := got.(forgeapi.Page[forgeapi.Commit])
	if len(g.Items) == 0 {
		return []string{fmt.Sprintf("ListCommits(%s, WithPath(%s)) answered no row, want the file's history", s.ref, s.file)}
	}
	var out []string
	for i := range g.Items {
		out = append(out, commitHolds("ListCommits' row", g.Items[i])...)
	}
	return out
}

// commitHolds is what a live commit must hold: a full id of its own and of
// each parent.
func commitHolds(what string, c forgeapi.Commit) []string {
	if objectID(c.SHA) && !slices.ContainsFunc(c.Parents, func(id string) bool { return !objectID(id) }) {
		return nil
	}
	return []string{fmt.Sprintf("%s SHA %q with parents %q, want full object ids", what, c.SHA, c.Parents)}
}

// objectID reports whether id is a full git object id, SHA-1's or SHA-256's,
// in the lowercase hex every product answers.
func objectID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && strings.Trim(id, "0123456789abcdef") == ""
}

// A root listing reads at the listing's page size, which the family's ListDir
// fixture states for its directory: GitHub's tree read takes none.
func TestListDirOfTheEmptyPathListsTheRoot(t *testing.T) {
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			f, err := loadFixture(p, "Client.ListDir")
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			client, rec := fixtureClient(t, p, f)
			before := rec.count()
			page, err := client.ListDir(t.Context(), repoRef(p), forgeapi.TreePath{Ref: targetBranch})
			want := []forgeapi.DirEntry{{Name: dirPath, Path: dirPath, SHA: dirTreeSHA, Kind: forgeapi.EntryDir, Size: int64(forgeapi.CountUnknown)}}
			if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Partial != nil {
				t.Errorf("ListDir(%s, the root) on %s = %+v, %v, want %+v alone and no continuation", targetBranch, p, page, err, want)
			}
			sent := rec.since(before)
			if len(sent) == 0 {
				t.Fatalf("ListDir(%s, the root) on %s sent nothing, want the root listing", targetBranch, p)
			}
			last := sent[len(sent)-1]
			if size, sized := last.query.Get("per_page"), last.query.Has("per_page"); p == spec.GitHub && sized || p != spec.GitHub && size != "100" {
				t.Errorf("ListDir(%s, the root) on %s listed it with %s?%s, want per_page=100, or none on GitHub", targetBranch, p, last, last.query.Encode())
			}
		})
	}
}
