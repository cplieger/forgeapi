package githubwire

import "time"

// The release and tag routes' wire shapes: the release, release-asset, tag
// and git-ref schemas of the 2026-03-10 description
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10).
type (
	// RestRelease is a release record.
	RestRelease struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID          int64       `json:"id"`
		TagName     string      `json:"tag_name"`
		Target      string      `json:"target_commitish"`
		Name        string      `json:"name"`
		Body        string      `json:"body"`
		WebURL      string      `json:"html_url"`
		UploadURL   string      `json:"upload_url"`
		Draft       bool        `json:"draft"`
		Prerelease  bool        `json:"prerelease"`
		Immutable   bool        `json:"immutable"`
		CreatedAt   time.Time   `json:"created_at"`
		PublishedAt *time.Time  `json:"published_at"`
		UpdatedAt   *time.Time  `json:"updated_at"`
		Author      *RestUser   `json:"author"`
		Assets      []RestAsset `json:"assets"`
	}

	// RestAsset is a release asset record.
	RestAsset struct {
		CreatedAt     time.Time `json:"created_at"`
		UpdatedAt     time.Time `json:"updated_at"`
		Name          string    `json:"name"`
		ContentType   string    `json:"content_type"`
		DownloadURL   string    `json:"browser_download_url"`
		ID            int64     `json:"id"`
		Size          int64     `json:"size"`
		DownloadCount int       `json:"download_count"`
	}

	// RestTag is a row of the tag list.
	RestTag struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}

	// RestCommitID is a commit record's id, all a tag's target needs.
	RestCommitID struct {
		SHA string `json:"sha"`
	}

	// RestTagObject is an annotated tag's tag object as its creation
	// answers it
	// (https://docs.github.com/en/rest/git/tags?apiVersion=2026-03-10#create-a-tag-object).
	RestTagObject struct {
		SHA     string `json:"sha"`
		Message string `json:"message"`
	}

	// RestRef is a git reference, a row of the matching-refs list: its
	// object is the commit a lightweight tag names, or an annotated tag's
	// own tag object.
	RestRef struct {
		Ref    string `json:"ref"`
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
)
