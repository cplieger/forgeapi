package transport

import (
	"regexp"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// maxNeedBytes bounds one label a refusal names; the longest in GitLab's
// permission catalog, "Container Registry Protection Tag Rule: Create", is 46
// bytes.
const maxNeedBytes = 64

// gitlabActions are the actions GitLab's granular permission labels name, each
// a permission file's name titleized
// (config/authz/permission_groups/assignable_permissions/*/*/<action>.yml,
// app/services/authz/tokens/authorize_granular_scopes_service.rb
// permission_labels), measured at gitlab-org/gitlab 1e54dc43. A label naming
// another action is dropped, so the text after the colon is never the forge's
// free text.
var gitlabActions = []string{
	"Activate", "Add", "Apply", "Approve", "Archive", "Assign", "Award", "Ban", "Block", "Cancel",
	"Clear", "Create", "Deactivate", "Delete", "Deprovision", "Disable Two Factor", "Dismiss",
	"Download", "Drop", "Enable", "Execute", "Follow", "Fork", "Increment", "Lock", "Log", "Mark",
	"Merge", "Promote", "Protect", "Provision", "Publish", "Purge", "Push", "Read", "Read Email",
	"Read Starred", "Refresh", "Reject", "Render", "Renew Secret", "Repair", "Replay", "Report",
	"Resend", "Reset", "Resolve", "Restart", "Restore", "Resume", "Retry", "Revoke", "Rewrite",
	"Rotate", "Run", "Share", "Start", "Stop", "Subscribe", "Test", "Track", "Transfer", "Trigger",
	"Unban", "Unblock", "Unfollow", "Update", "Use", "Validate", "Verify", "Write",
}

// needForms are the shapes a label of what a credential lacks takes: a GitHub
// or GitLab scope ("repo", "read:org", "read_api"), GitHub permissions
// ("pull_requests=write", alternatives joined by ";"), and GitLab's granular
// permission, a resource name and one of [gitlabActions] ("Merge Request:
// Read"). None admits "/", ".", "@" or "%", so no path, host, address or
// encoded secret reads as a label.
var needForms = []*regexp.Regexp{
	regexp.MustCompile(`^[a-z][a-z0-9_]*(:[a-z][a-z0-9_]*)?$`),
	regexp.MustCompile(`^[a-z][a-z0-9_]*=(read|write|admin)(; ?[a-z][a-z0-9_]*=(read|write|admin))*$`),
	regexp.MustCompile(`^[A-Za-z]+( [A-Za-z]+)*: (` + strings.Join(gitlabActions, "|") + `)$`),
}

// Needed is the labels of needs that have a label's shape ([needForms]) and
// hold no secret answer's exchange carried ([Conn.quoterOf]), in order; any
// other text a refusal named is dropped. A label is the forge's name of a
// permission or scope, so it is kept as sent.
func (c *Conn) Needed(answer *Response, needs []string) []Quoted {
	q := c.quoterOf(answer)
	var kept []Quoted
	for _, need := range needs {
		if len(need) <= maxNeedBytes && needShaped(need) && !q.holds(need) {
			kept = append(kept, own(need))
		}
	}
	return kept
}

func needShaped(need string) bool {
	for _, form := range needForms {
		if form.MatchString(need) {
			return true
		}
	}
	return false
}

// ScopeText is the message of a scope refusal: the library's words for its
// kind, then the labels [Needed] kept, where it kept any.
func ScopeText(needs []Quoted) string {
	text := RefusedText(codes.KindForbidden)
	if len(needs) == 0 {
		return text
	}
	return text + "; it needs " + Labels(needs)
}

// Labels is needs joined by ", ".
func Labels(needs []Quoted) string {
	labels := make([]string, len(needs))
	for i, need := range needs {
		labels[i] = need.String()
	}
	return strings.Join(labels, ", ")
}

// maxTokenBytes bounds an enumeration value or a request id this library
// passes on; GitHub's request ids are about 40 bytes.
const maxTokenBytes = 64

// tokenOther stands in for an enumeration value or a content type without a
// shape this library passes on.
const tokenOther = "other"

var (
	enumShape      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	requestIDShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_-]*$`)
)

// Enumerated is value where it has an enumeration member's shape (letters,
// digits, "_" and "-", leading with a letter, at most [maxTokenBytes]) and holds
// no secret answer's exchange carried ([Conn.quoterOf]), and "other" for
// anything else, so a label or log value never carries free text or a token.
func (c *Conn) Enumerated(answer *Response, value string) Quoted {
	if len(value) <= maxTokenBytes && enumShape.MatchString(value) && !c.quoterOf(answer).holds(value) {
		return own(value)
	}
	return own(tokenOther)
}

// requestID is id where it has a request id's shape and holds no secret q
// redacts, empty otherwise.
func requestID(q *quoter, id string) Quoted {
	if len(id) <= maxTokenBytes && requestIDShape.MatchString(id) && !q.holds(id) {
		return own(id)
	}
	return Quoted{}
}

// mediaTypes are the media types a forge or its proxy answers that a decode
// line names; any other is [tokenOther].
var mediaTypes = []string{
	"application/json", "application/problem+json", "application/graphql-response+json",
	"application/xml", "application/octet-stream", "text/html", "text/plain", "text/xml",
}

// mediaType is header's media type without parameters where it is one of
// [mediaTypes], "other" for any other, and empty for none.
func mediaType(header string) Quoted {
	if strings.TrimSpace(header) == "" {
		return Quoted{}
	}
	media, _, _ := strings.Cut(header, ";")
	media = strings.ToLower(strings.TrimSpace(media))
	if slices.Contains(mediaTypes, media) {
		return own(media)
	}
	return own(tokenOther)
}
