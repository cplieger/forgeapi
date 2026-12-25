package gitlabwire

import (
	"bytes"
	"encoding/json"
	"time"
)

// The issue routes' wire shapes: lib/api/entities/issue.rb, issue_basic.rb
// and issuable_entity.rb at v19.6.3-ee.
type (
	// RestLabel is a label as the label routes answer it, and as the issue
	// routes do under with_labels_details (lib/api/entities/label_basic.rb).
	RestLabel struct {
		Archived               *bool  `json:"archived"`
		OpenIssuesCount        *int   `json:"open_issues_count"`
		ClosedIssuesCount      *int   `json:"closed_issues_count"`
		OpenMergeRequestsCount *int   `json:"open_merge_requests_count"`
		Name                   string `json:"name"`
		Color                  string `json:"color"`
		TextColor              string `json:"text_color"`
		Description            string `json:"description"`
		ID                     int64  `json:"id"`
	}

	// IssueLabels is an issue's labels: objects under with_labels_details,
	// names alone otherwise, as the single issue read answers them
	// (lib/api/entities/issue_basic.rb:13-19).
	IssueLabels []RestLabel

	// IssueLinks is an issue's _links object.
	IssueLinks struct {
		// ClosedAsDuplicateOf is the API address of the issue this one was
		// closed as a duplicate of, null where none or where the credential
		// cannot read it (lib/api/entities/issue.rb:38-47).
		ClosedAsDuplicateOf string `json:"closed_as_duplicate_of"`
	}

	// RestIssue is an issue record.
	RestIssue struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID               int64       `json:"id"`
		IID              int         `json:"iid"`
		ProjectID        int64       `json:"project_id"`
		Title            string      `json:"title"`
		Description      string      `json:"description"`
		State            string      `json:"state"`
		CreatedAt        time.Time   `json:"created_at"`
		UpdatedAt        time.Time   `json:"updated_at"`
		ClosedAt         *time.Time  `json:"closed_at"`
		Labels           IssueLabels `json:"labels"`
		Author           *RestUser   `json:"author"`
		Assignees        []RestUser  `json:"assignees"`
		UserNotesCount   *int        `json:"user_notes_count"`
		DueDate          string      `json:"due_date"`
		DiscussionLocked *bool       `json:"discussion_locked"`
		IssueType        string      `json:"issue_type"`
		WebURL           string      `json:"web_url"`
		Links            *IssueLinks `json:"_links"`
		MovedToID        *int64      `json:"moved_to_id"`
		References       *References `json:"references"`
	}

	// References is an issuable's references; Full is "<project path>#<iid>"
	// (lib/api/entities/issuable_references.rb:14-16).
	References struct {
		Full string `json:"full"`
	}

	// RestProjectID is a project row of a user's projects: its identity, and who
	// may use its issues and its merge requests, "disabled" for nobody
	// (lib/api/entities/project.rb).
	RestProjectID struct {
		PathWithNamespace        string `json:"path_with_namespace"`
		ID                       int64  `json:"id"`
		IssuesAccessLevel        string `json:"issues_access_level"`
		MergeRequestsAccessLevel string `json:"merge_requests_access_level"`
	}
)

// UnmarshalJSON reads either spelling of an issue's labels.
func (l *IssueLabels) UnmarshalJSON(b []byte) error {
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		*l = nil
		return nil
	}
	var names []string
	if err := json.Unmarshal(b, &names); err == nil {
		out := make(IssueLabels, 0, len(names))
		for _, n := range names {
			out = append(out, RestLabel{Name: n})
		}
		*l = out
		return nil
	}
	var rows []RestLabel
	if err := json.Unmarshal(b, &rows); err != nil {
		return err
	}
	*l = rows
	return nil
}
