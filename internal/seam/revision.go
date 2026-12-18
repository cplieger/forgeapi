package seam

import (
	"slices"
	"strings"
)

// ResolveRevision is the commit of commits that ref names, for a test fake:
// every forge reads a ref through git, so every fake resolves one in git's
// order (gitrevisions(7), "<refname>"): a full commit id; then refs/<ref>, so
// tags/v1, heads/main, refs/tags/v1 and refs/heads/main each name one kind;
// then the tag named ref; then the branch named ref. id and branches read a
// commit's id and the branches at it; tags maps each tag's name to the
// commit it names, an annotated tag's peeled.
func ResolveRevision[C any](commits []C, id func(*C) string, branches func(*C) []string, tags map[string]string, ref string) (C, bool) {
	find := func(match func(*C) bool) (C, bool) {
		if i := slices.IndexFunc(commits, func(c C) bool { return match(&c) }); i >= 0 {
			return commits[i], true
		}
		var none C
		return none, false
	}
	byID := func(sha string) (C, bool) { return find(func(c *C) bool { return id(c) == sha }) }
	tag := func(name string) (C, bool) {
		sha, ok := tags[name]
		if !ok {
			var none C
			return none, false
		}
		return byID(sha)
	}
	branch := func(name string) (C, bool) {
		return find(func(c *C) bool { return slices.Contains(branches(c), name) })
	}
	if c, ok := byID(ref); ok {
		return c, true
	}
	qualified := strings.TrimPrefix(ref, "refs/")
	if name, ok := strings.CutPrefix(qualified, "tags/"); ok {
		if c, ok := tag(name); ok {
			return c, true
		}
	}
	if name, ok := strings.CutPrefix(qualified, "heads/"); ok {
		if c, ok := branch(name); ok {
			return c, true
		}
	}
	if c, ok := tag(ref); ok {
		return c, true
	}
	return branch(ref)
}
