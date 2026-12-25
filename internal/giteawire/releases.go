package giteawire

import "time"

// The release and tag routes' wire shapes: modules/structs/release.go,
// attachment.go and repo_tag.go at v1.27.3, v28.4.0 and Forgejo v17.0.3.
type (
	// Release is a release record. Forgejo alone sends HideArchiveLinks and
	// ArchiveDownloadCount; Gitea from 28 sends PublishedAt null for a
	// draft, before 28 and on Forgejo the creation time.
	Release struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID                   int64            `json:"id"`
		TagName              string           `json:"tag_name"`
		Target               string           `json:"target_commitish"`
		Title                string           `json:"name"`
		Note                 string           `json:"body"`
		WebURL               string           `json:"html_url"`
		HideArchiveLinks     bool             `json:"hide_archive_links"`
		IsDraft              bool             `json:"draft"`
		IsPrerelease         bool             `json:"prerelease"`
		CreatedAt            time.Time        `json:"created_at"`
		PublishedAt          *time.Time       `json:"published_at"`
		Publisher            *User            `json:"author"`
		Attachments          []Attachment     `json:"assets"`
		ArchiveDownloadCount *ArchiveDownload `json:"archive_download_count"`
	}

	// ArchiveDownload is how often a release's source archives were
	// downloaded.
	ArchiveDownload struct {
		Zip   int `json:"zip"`
		TarGz int `json:"tar_gz"`
	}

	// Attachment is a release asset record; Type is Forgejo's, attachment
	// or external.
	Attachment struct {
		Created       time.Time `json:"created_at"`
		Name          string    `json:"name"`
		DownloadURL   string    `json:"browser_download_url"`
		Type          string    `json:"type"`
		ID            int64     `json:"id"`
		Size          int64     `json:"size"`
		DownloadCount int       `json:"download_count"`
	}

	// Tag is a tag record.
	Tag struct {
		Commit *struct {
			SHA string `json:"sha"`
		} `json:"commit"`
		Name    string `json:"name"`
		Message string `json:"message"`
	}
)
