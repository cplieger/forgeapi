package gitlabwire

import "time"

// The repository read routes' wire shapes: the commit entity of the
// repository commits API (doc/api/commits.md, "Get a single commit").
type (
	// Commit is a repository commit.
	Commit struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID            string    `json:"id"`
		Message       string    `json:"message"`
		AuthorName    string    `json:"author_name"`
		AuthoredDate  time.Time `json:"authored_date"`
		CommittedDate time.Time `json:"committed_date"`
		ParentIDs     []string  `json:"parent_ids"`
		WebURL        string    `json:"web_url"`
	}
)
