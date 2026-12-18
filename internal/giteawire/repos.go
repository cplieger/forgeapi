package giteawire

import "time"

// The repository read routes' wire shapes: the commit record of the
// git commits route (modules/structs/repo_commit.go, Commit and RepoCommit).
type (
	// Commit is a repository commit.
	Commit struct {
		SHA     string         `json:"sha"`
		WebURL  string         `json:"html_url"`
		Commit  RepoCommit     `json:"commit"`
		Parents []CommitParent `json:"parents"`
	}

	// RepoCommit is a commit's git part: its message and signatures.
	RepoCommit struct {
		Message   string       `json:"message"`
		Author    CommitPerson `json:"author"`
		Committer CommitPerson `json:"committer"`
	}

	// CommitPerson is a commit's author or committer.
	CommitPerson struct {
		Date time.Time `json:"date"`
		Name string    `json:"name"`
	}

	// CommitParent names one parent commit.
	CommitParent struct {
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
