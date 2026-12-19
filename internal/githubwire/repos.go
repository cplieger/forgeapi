package githubwire

import "time"

// The repository read routes' wire shapes: the git commit and git tree
// schemas of the 2026-03-10 description
// (https://docs.github.com/en/rest/git/commits?apiVersion=2026-03-10#get-a-commit-object,
// https://docs.github.com/en/rest/git/trees?apiVersion=2026-03-10#get-a-tree).
type (
	// GitCommit is a git commit object: the commit with no diff.
	GitCommit struct {
		SHA       string         `json:"sha"`
		WebURL    string         `json:"html_url"`
		Author    GitSignature   `json:"author"`
		Committer GitSignature   `json:"committer"`
		Message   string         `json:"message"`
		Tree      GitObjectRef   `json:"tree"`
		Parents   []GitObjectRef `json:"parents"`
	}

	// ListedCommit is one row of the commit list
	// (https://docs.github.com/en/rest/commits/commits#list-commits), whose
	// schema allows a null git author and committer.
	ListedCommit struct {
		SHA    string `json:"sha"`
		WebURL string `json:"html_url"`
		Commit struct {
			Author    *GitSignature `json:"author"`
			Committer *GitSignature `json:"committer"`
			Message   string        `json:"message"`
		} `json:"commit"`
		Parents []GitObjectRef `json:"parents"`
	}

	// GitSignature is a git commit's author or committer.
	GitSignature struct {
		Date time.Time `json:"date"`
		Name string    `json:"name"`
	}

	// GitObjectRef names one git object by its id.
	GitObjectRef struct {
		SHA string `json:"sha"`
	}

	// GitTree is one tree object, read without recursion; Entries and
	// Truncated are nil where the answer omits them or sends null.
	GitTree struct {
		Entries   *[]GitTreeEntry `json:"tree"`
		Truncated *bool           `json:"truncated"`
		SHA       string          `json:"sha"`
	}

	// GitTreeEntry is one entry of a tree; Size is stated for a blob alone.
	GitTreeEntry struct {
		Size *int64 `json:"size"`
		Path string `json:"path"`
		Mode string `json:"mode"`
		SHA  string `json:"sha"`
	}
)
