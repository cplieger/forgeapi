package seam

import (
	"slices"
	"strings"
	"time"
)

// Revisions is a test fake's commits of one repository as git names them:
// every forge reads a ref through git, so a fake route resolves the ref forms
// its forge's route takes with one of [Revisions.Revision],
// [Revisions.Branch] and [Revisions.Commit]. ID and Branches read a commit's
// id, lowercase hex, and the branches it lists; Tags maps each tag's name to
// the commit it names, an annotated tag's peeled, and is nil where the route
// takes no tag; Head is the default branch, which HEAD names.
type Revisions[C any] struct {
	ID       func(*C) string
	Branches func(*C) []string
	Tags     map[string]string
	Head     string
	Commits  []C
}

// minAbbrev is the fewest hex digits git takes as an abbreviated commit id
// (git-rev-parse(1), "--short").
const minAbbrev = 4

// Revision is the commit ref names in git's order (gitrevisions(7)): a full
// commit id, in either case, which names that commit or none, no ref of
// that name; then HEAD, the default branch's commit; then refs/<ref>, so
// tags/v1, heads/main, refs/tags/v1 and refs/heads/main each name one kind;
// then the tag named ref; then the branch named ref; then the one commit
// whose id ref abbreviates, an ambiguous abbreviation naming none.
func (v Revisions[C]) Revision(ref string) (C, bool) {
	if fullID(ref) {
		return v.full(ref)
	}
	if ref == "HEAD" {
		return v.Branch(v.Head)
	}
	qualified := strings.TrimPrefix(ref, "refs/")
	if name, ok := strings.CutPrefix(qualified, "tags/"); ok {
		if c, ok := v.Tag(name); ok {
			return c, true
		}
	}
	if name, ok := strings.CutPrefix(qualified, "heads/"); ok {
		if c, ok := v.Branch(name); ok {
			return c, true
		}
	}
	if c, ok := v.Tag(ref); ok {
		return c, true
	}
	if c, ok := v.Branch(ref); ok {
		return c, true
	}
	return v.abbreviated(ref)
}

// Branch is the commit at the branch named name, for a route that takes a
// branch alone: the last of Commits listing it, since git keeps a branch at
// one commit, so a commit added on a branch moves it there, as a push does.
func (v Revisions[C]) Branch(name string) (C, bool) {
	for i := len(v.Commits) - 1; i >= 0; i-- {
		if slices.Contains(v.Branches(&v.Commits[i]), name) {
			return v.Commits[i], true
		}
	}
	var none C
	return none, false
}

// Commit is the commit id names, full or abbreviated, in either case, for a
// route that takes a commit id alone.
func (v Revisions[C]) Commit(id string) (C, bool) {
	if c, ok := v.full(id); ok {
		return c, true
	}
	return v.abbreviated(id)
}

// Object is the commit whose whole id id is, in either case, for a route
// that takes a whole object id alone, as git's data routes do.
func (v Revisions[C]) Object(id string) (C, bool) {
	if !fullID(id) {
		var none C
		return none, false
	}
	return v.full(id)
}

// fullID reports whether id is a whole object id, 40 hex digits in either
// case, which git reads as that object's name alone (object-name.c
// get_oid_basic); the fakes hold SHA-1 repositories alone.
func fullID(id string) bool {
	return len(id) == 40 && strings.Trim(strings.ToLower(id), "0123456789abcdef") == ""
}

// full is the commit whose whole id is id, its hex digits in either case.
func (v Revisions[C]) full(id string) (C, bool) {
	id = strings.ToLower(id)
	return v.find(func(c *C) bool { return v.ID(c) == id })
}

// abbreviated is the one commit whose id starts with prefix, at least
// [minAbbrev] hex digits in either case; none where two commits do, a
// commit the fake holds twice counting once.
func (v Revisions[C]) abbreviated(prefix string) (C, bool) {
	var none C
	prefix = strings.ToLower(prefix)
	if len(prefix) < minAbbrev || strings.Trim(prefix, "0123456789abcdef") != "" {
		return none, false
	}
	match := -1
	for i := range v.Commits {
		id := v.ID(&v.Commits[i])
		if !strings.HasPrefix(id, prefix) {
			continue
		}
		if match >= 0 && v.ID(&v.Commits[match]) != id {
			return none, false
		}
		match = i
	}
	if match < 0 {
		return none, false
	}
	return v.Commits[match], true
}

// Tag is the commit the tag named name names, for a route that takes a tag
// alone.
func (v Revisions[C]) Tag(name string) (C, bool) {
	sha, ok := v.Tags[name]
	if !ok {
		var none C
		return none, false
	}
	return v.find(func(c *C) bool { return v.ID(c) == sha })
}

func (v Revisions[C]) find(match func(*C) bool) (C, bool) {
	if i := slices.IndexFunc(v.Commits, func(c C) bool { return match(&c) }); i >= 0 {
		return v.Commits[i], true
	}
	var none C
	return none, false
}

// History is the commits the commit whose id is from reaches along its
// parents, from included, each once, newest first by committed, the walk's
// order breaking a tie. With at set, it holds only those whose entry at
// at's path differs from their first parent's, a root commit's from none,
// as git log -- path lists them, with no merge simplification past the
// first parent and no rename followed.
func (v Revisions[C]) History(from string, parents func(*C) []string, committed func(*C) time.Time, at func(*C) string) []C {
	var history []C
	seen := map[string]bool{}
	for queue := []string{from}; len(queue) > 0; queue = queue[1:] {
		c, ok := v.full(queue[0])
		if !ok || seen[v.ID(&c)] {
			continue
		}
		seen[v.ID(&c)] = true
		history = append(history, c)
		queue = append(queue, parents(&c)...)
	}
	slices.SortStableFunc(history, func(a, b C) int { return committed(&b).Compare(committed(&a)) })
	if at == nil {
		return history
	}
	return slices.DeleteFunc(history, func(c C) bool {
		before := ""
		if up := parents(&c); len(up) > 0 {
			if p, ok := v.full(up[0]); ok {
				before = at(&p)
			}
		}
		return at(&c) == before
	})
}
