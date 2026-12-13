// Package githubwire holds GitHub's wire layer: the JSON shapes its REST routes
// and GraphQL documents answer, the documents' texts and envelope, the error
// mapping and the API-root derivation. It needs no type of the root package.
package githubwire

import "time"

// The GraphQL wire shapes. No struct serves both transports: a pull request's
// head is `headRefOid` on a document and `head.sha` over REST, its labels a
// connection here and an array there, so one shared struct decodes neither.
type (
	// DocPageInfo is a connection's page position.
	DocPageInfo struct {
		EndCursor   string `json:"endCursor"`
		HasNextPage bool   `json:"hasNextPage"`
	}

	// DocRateLimit is the budget object every document selects.
	DocRateLimit struct {
		Cost int `json:"cost"`
	}

	// DocRefName is a ref selected for its name.
	DocRefName struct {
		Name string `json:"name"`
	}

	// DocOwnedRepo is one node of an owner's repositories connection, which
	// carries the three merge flags the REST listing row omits.
	DocOwnedRepo struct { //nolint:govet // fieldalignment: the field order is the document's own selection order, so a reader compares this type against the query it decodes
		DatabaseID         int64       `json:"databaseId"`
		NameWithOwner      string      `json:"nameWithOwner"`
		Description        string      `json:"description"`
		URL                string      `json:"url"`
		Visibility         string      `json:"visibility"`
		IsArchived         bool        `json:"isArchived"`
		IsFork             bool        `json:"isFork"`
		IsTemplate         bool        `json:"isTemplate"`
		IsMirror           bool        `json:"isMirror"`
		IsEmpty            bool        `json:"isEmpty"`
		Parent             *DocParent  `json:"parent"`
		CreatedAt          time.Time   `json:"createdAt"`
		UpdatedAt          time.Time   `json:"updatedAt"`
		PushedAt           *time.Time  `json:"pushedAt"`
		ArchivedAt         *time.Time  `json:"archivedAt"`
		Topics             DocTopics   `json:"repositoryTopics"`
		DefaultBranchRef   *DocRefName `json:"defaultBranchRef"`
		HasIssuesEnabled   *bool       `json:"hasIssuesEnabled"`
		ViewerPermission   string      `json:"viewerPermission"`
		MergeCommitAllowed *bool       `json:"mergeCommitAllowed"`
		SquashMergeAllowed *bool       `json:"squashMergeAllowed"`
		RebaseMergeAllowed *bool       `json:"rebaseMergeAllowed"`
	}

	// DocParent is a fork's parent repository.
	DocParent struct {
		NameWithOwner string `json:"nameWithOwner"`
	}

	// DocTopics is a repository's topics connection, every topic one page
	// holds: GitHub takes at most 20 topics a repository
	// (https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/classifying-your-repository-with-topics).
	DocTopics struct {
		Nodes []struct {
			Topic struct {
				Name string `json:"name"`
			} `json:"topic"`
		} `json:"nodes"`
	}

	// DocOwnedRepos is one page of an owner's repositories connection.
	DocOwnedRepos struct {
		PageInfo DocPageInfo    `json:"pageInfo"`
		Nodes    []DocOwnedRepo `json:"nodes"`
	}

	// DocOwnerPayload is the decoded `data` of [RepoOwned]. Owner is a pointer
	// because the schema declares it nullable, and null answers a login no user
	// or organization holds.
	DocOwnerPayload struct {
		RateLimit *DocRateLimit `json:"rateLimit"`
		Owner     *DocRepoOwner `json:"repositoryOwner"`
	}

	// DocRepoOwner is the owner [RepoOwned] names, a User or an Organization
	// by its typename.
	DocRepoOwner struct { //nolint:govet // fieldalignment: the field order is the document's own selection order, so a reader compares this type against the query it decodes
		Typename     string         `json:"__typename"`
		Login        string         `json:"login"`
		URL          string         `json:"url"`
		DatabaseID   int64          `json:"databaseId"`
		Repositories *DocOwnedRepos `json:"repositories"`
	}
)

// Cost is what the endpoint charged for the document.
func (p *DocOwnerPayload) Cost() int {
	return p.RateLimit.charged()
}

// charged is the cost one budget object reports, zero where the document
// selected none.
func (r *DocRateLimit) charged() int {
	if r == nil {
		return 0
	}
	return r.Cost
}

// The REST wire shapes.
type (
	// RestUser is a user record: the authenticated user's, an owner's, or a
	// repository record's owner.
	RestUser struct {
		// CreatedAt is the account's creation, which the private-user
		// record the own-account read answers carries.
		CreatedAt time.Time `json:"created_at"`
		Login     string    `json:"login"`
		Name      string    `json:"name"`
		Email     string    `json:"email"`
		WebURL    string    `json:"html_url"`
		Type      string    `json:"type"`
		ID        int64     `json:"id"`
	}

	// RestOrg is a row of the authenticated user's organizations, which
	// carries no page URL.
	RestOrg struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	}

	// RestInstallations is one page of the installations an App user token
	// reaches.
	RestInstallations struct {
		Installations []RestInstallation `json:"installations"`
	}

	// RestInstallation is one installation; its account is a user, an
	// organization, or an enterprise, which carries a slug and no login.
	RestInstallation struct {
		Account *RestAccount `json:"account"`
	}

	// RestAccount is an installation's account.
	RestAccount struct {
		Login  string `json:"login"`
		Slug   string `json:"slug"`
		WebURL string `json:"html_url"`
		Type   string `json:"type"`
		ID     int64  `json:"id"`
	}

	// RestPermissions is a repository record's permission object.
	RestPermissions struct {
		Push bool `json:"push"`
	}

	// RestRepo is a repository record.
	RestRepo struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID            int64            `json:"id"`
		FullName      string           `json:"full_name"`
		Owner         RestUser         `json:"owner"`
		Description   string           `json:"description"`
		WebURL        string           `json:"html_url"`
		CloneURL      string           `json:"clone_url"`
		CreatedAt     time.Time        `json:"created_at"`
		UpdatedAt     time.Time        `json:"updated_at"`
		PushedAt      *time.Time       `json:"pushed_at"`
		Private       bool             `json:"private"`
		Visibility    string           `json:"visibility"`
		Archived      bool             `json:"archived"`
		Fork          bool             `json:"fork"`
		IsTemplate    bool             `json:"is_template"`
		MirrorURL     string           `json:"mirror_url"`
		Topics        []string         `json:"topics"`
		Parent        *RestRepoName    `json:"parent"`
		DefaultBranch string           `json:"default_branch"`
		HasIssues     *bool            `json:"has_issues"`
		Permissions   *RestPermissions `json:"permissions"`
		// Pointers because the minimal repository representation a listing
		// row carries omits all three, which is unknown rather than false.
		AllowMergeCommit *bool `json:"allow_merge_commit"`
		AllowSquashMerge *bool `json:"allow_squash_merge"`
		AllowRebaseMerge *bool `json:"allow_rebase_merge"`
	}

	// RestRepoName is a repository named alone, a fork's parent.
	RestRepoName struct {
		FullName string `json:"full_name"`
	}

	// RestMeta is the metadata endpoint's answer. InstalledVersion is what an
	// Enterprise Server reports and github.com omits.
	RestMeta struct {
		InstalledVersion string `json:"installed_version"`
	}
)

// ExposedStrategies is the merge strategies a repository's record switches on,
// in the spelling GitHub's merge route takes, in the record's flag order.
func ExposedStrategies(r *RestRepo) []string {
	var out []string
	for _, pair := range []struct {
		flag *bool
		name string
	}{
		{r.AllowMergeCommit, "merge"},
		{r.AllowSquashMerge, "squash"},
		{r.AllowRebaseMerge, "rebase"},
	} {
		if pair.flag != nil && *pair.flag {
			out = append(out, pair.name)
		}
	}
	return out
}
