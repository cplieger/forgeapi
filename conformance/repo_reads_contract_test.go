package conformance

import (
	"context"
	"slices"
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
		method:  "Client.ReadFile",
		zero:    forgeapi.File{},
		names:   2,
		resolve: resolvePaths,
		ref:     targetBranch,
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
		method:  "Client.ListDir",
		zero:    forgeapi.Page[forgeapi.DirEntry]{},
		names:   1,
		resolve: resolvePaths,
		ref:     targetBranch,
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
		method:  "Client.ListCommits",
		zero:    forgeapi.Page[forgeapi.Commit]{},
		resolve: resolvePaths,
		ref:     targetBranch,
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

// resolvePaths points a live read at the file and directory the product's
// FILE and DIR variables name, and skips where either is unset, since no
// default project vouches for a path.
// commitWebURL is the canonical commit's web address: GitLab's route puts it
// under "/-/".
func commitWebURL(p spec.Product) string {
	if p == spec.GitLab {
		return repoWebURL + "/-/commit/" + headSHA
	}
	return repoWebURL + "/commit/" + headSHA
}

func resolvePaths(t *testing.T, _ *forgeapi.Client, s *subject) {
	t.Helper()
	file, dir := env(s.product, "FILE", ""), env(s.product, "DIR", "")
	if file == "" || dir == "" {
		t.Skipf("%s or %s is unset, so no file or directory is known to exist on the live subject", liveVar(s.product, "FILE"), liveVar(s.product, "DIR"))
	}
	s.file, s.dir = file, dir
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
