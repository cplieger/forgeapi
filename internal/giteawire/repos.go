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
)
