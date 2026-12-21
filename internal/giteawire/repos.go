package giteawire

import "time"

// The repository read routes' wire shapes: the commit record of the
// git commits route (modules/structs/repo_commit.go, Commit, RepoCommit and
// CommitMeta).
type (
	// Commit is a repository commit.
	Commit struct {
		SHA     string      `json:"sha"`
		WebURL  string      `json:"html_url"`
		Commit  RepoCommit  `json:"commit"`
		Parents []ObjectRef `json:"parents"`
	}

	// RepoCommit is a commit's git part: its message, signatures and root
	// tree.
	RepoCommit struct {
		Message   string       `json:"message"`
		Author    CommitPerson `json:"author"`
		Committer CommitPerson `json:"committer"`
		Tree      ObjectRef    `json:"tree"`
	}

	// CommitPerson is a commit's author or committer.
	CommitPerson struct {
		Date time.Time `json:"date"`
		Name string    `json:"name"`
	}

	// ObjectRef names a git object by its id: a parent commit, or a commit's
	// root tree.
	ObjectRef struct {
		SHA string `json:"sha"`
	}

	// Tree is one page of a tree object, read without recursion; Entries,
	// TotalCount and Page are nil where the answer omits them or sends null.
	Tree struct {
		Entries    *[]TreeEntry `json:"tree"`
		TotalCount *int         `json:"total_count"`
		Page       *int         `json:"page"`
		SHA        string       `json:"sha"`
	}

	// TreeEntry is one entry of a tree page, its name as Path.
	TreeEntry struct {
		Size *int64 `json:"size"`
		Path string `json:"path"`
		Mode string `json:"mode"`
		SHA  string `json:"sha"`
	}
)
