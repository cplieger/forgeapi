package security

import (
	"strconv"
	"strings"
	"time"
)

// The wire shapes of GitHub's alert records
// (https://docs.github.com/en/rest/code-scanning/code-scanning,
// https://docs.github.com/en/rest/dependabot/alerts,
// https://docs.github.com/en/rest/secret-scanning/secret-scanning).

type wireUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
	ID    int64  `json:"id"`
}

type wireRepo struct {
	FullName string `json:"full_name"`
}

type wireCodeLocation struct {
	Path        string `json:"path"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	StartColumn int    `json:"start_column"`
	EndColumn   int    `json:"end_column"`
}

type wireCodeAlert struct {
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	FixedAt          time.Time  `json:"fixed_at"`
	DismissedAt      time.Time  `json:"dismissed_at"`
	DismissedBy      *wireUser  `json:"dismissed_by"`
	ApprovedBy       *wireUser  `json:"dismissal_approved_by"`
	DismissedReason  string     `json:"dismissed_reason"`
	DismissedComment string     `json:"dismissed_comment"`
	Assignees        []wireUser `json:"assignees"`
	Tool             struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		GUID    string `json:"guid"`
	} `json:"tool"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Rule    struct {
		ID                    string   `json:"id"`
		Name                  string   `json:"name"`
		Severity              string   `json:"severity"`
		SecuritySeverityLevel string   `json:"security_severity_level"`
		Description           string   `json:"description"`
		FullDescription       string   `json:"full_description"`
		Help                  string   `json:"help"`
		HelpURI               string   `json:"help_uri"`
		Tags                  []string `json:"tags"`
	} `json:"rule"`
	LinkedPRs []struct {
		MergedAt   time.Time `json:"merged_at"`
		Repository wireRepo  `json:"repository"`
		Title      string    `json:"title"`
		State      string    `json:"state"`
		HTMLURL    string    `json:"html_url"`
		Number     int       `json:"number"`
		Draft      bool      `json:"draft"`
	} `json:"linked_pull_requests"`
	LinkedIssues []struct {
		IssueType *struct {
			Name string `json:"name"`
		} `json:"issue_type"`
		Repository wireRepo `json:"repository"`
		Title      string   `json:"title"`
		State      string   `json:"state"`
		HTMLURL    string   `json:"html_url"`
		Number     int      `json:"number"`
	} `json:"linked_issues"`
	Instance wireInstance `json:"most_recent_instance"`
	Number   int          `json:"number"`
}

type wirePackage struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
}

type wireVulnerability struct {
	Patched *struct {
		Identifier string `json:"identifier"`
	} `json:"first_patched_version"`
	Package  wirePackage `json:"package"`
	Severity string      `json:"severity"`
	Range    string      `json:"vulnerable_version_range"`
}

type wireCVSS struct {
	Vector string  `json:"vector_string"`
	Score  float64 `json:"score"`
}

// number is a JSON number GitHub may send as a string: its own description
// shows the EPSS percentile as "0.16001e0".
type number float64

// UnmarshalJSON reads a number, a string holding one, or null.
func (n *number) UnmarshalJSON(b []byte) error {
	text := string(b)
	if text == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(strings.Trim(text, `"`), 64)
	if err != nil {
		return err
	}
	*n = number(f)
	return nil
}

type wireDependabotAlert struct {
	Vulnerability    wireVulnerability `json:"security_vulnerability"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
	FixedAt          time.Time         `json:"fixed_at"`
	AutoDismissedAt  time.Time         `json:"auto_dismissed_at"`
	DismissedAt      time.Time         `json:"dismissed_at"`
	DismissedBy      *wireUser         `json:"dismissed_by"`
	DismissedReason  string            `json:"dismissed_reason"`
	DismissedComment string            `json:"dismissed_comment"`
	Assignees        []wireUser        `json:"assignees"`
	Dependency       struct {
		Package            wirePackage `json:"package"`
		ManifestPath       string      `json:"manifest_path"`
		VersionRequirement string      `json:"version_requirement"`
		Scope              string      `json:"scope"`
		Relationship       string      `json:"relationship"`
	} `json:"dependency"`
	HTMLURL  string `json:"html_url"`
	State    string `json:"state"`
	Advisory struct {
		PublishedAt    time.Time `json:"published_at"`
		UpdatedAt      time.Time `json:"updated_at"`
		WithdrawnAt    time.Time `json:"withdrawn_at"`
		CVSSSeverities struct {
			V3 *wireCVSS `json:"cvss_v3"`
			V4 *wireCVSS `json:"cvss_v4"`
		} `json:"cvss_severities"`
		EPSS *struct {
			Percentage *number `json:"percentage"`
			Percentile *number `json:"percentile"`
		} `json:"epss"`
		GHSA            string              `json:"ghsa_id"`
		CVE             string              `json:"cve_id"`
		Summary         string              `json:"summary"`
		Description     string              `json:"description"`
		Severity        string              `json:"severity"`
		Classification  string              `json:"classification"`
		Vulnerabilities []wireVulnerability `json:"vulnerabilities"`
		CWEs            []struct {
			ID   string `json:"cwe_id"`
			Name string `json:"name"`
		} `json:"cwes"`
		Identifiers []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"identifiers"`
		References []struct {
			URL string `json:"url"`
		} `json:"references"`
	} `json:"security_advisory"`
	Number int `json:"number"`
}

// wireSecretLocation is one of the fourteen place shapes GitHub answers
// for a secret, told apart by the member each requires
// (https://docs.github.com/en/rest/secret-scanning/secret-scanning#get-a-secret-scanning-alert).
type wireSecretLocation struct {
	Path                        string  `json:"path"`
	BlobSHA                     string  `json:"blob_sha"`
	BlobURL                     string  `json:"blob_url"`
	CommitSHA                   string  `json:"commit_sha"`
	CommitURL                   string  `json:"commit_url"`
	PageURL                     string  `json:"page_url"`
	HTMLURL                     string  `json:"html_url"`
	IssueTitleURL               string  `json:"issue_title_url"`
	IssueBodyURL                string  `json:"issue_body_url"`
	IssueCommentURL             string  `json:"issue_comment_url"`
	DiscussionTitleURL          string  `json:"discussion_title_url"`
	DiscussionBodyURL           string  `json:"discussion_body_url"`
	DiscussionCommentURL        string  `json:"discussion_comment_url"`
	PullRequestTitleURL         string  `json:"pull_request_title_url"`
	PullRequestBodyURL          string  `json:"pull_request_body_url"`
	PullRequestCommentURL       string  `json:"pull_request_comment_url"`
	PullRequestReviewURL        string  `json:"pull_request_review_url"`
	PullRequestReviewCommentURL string  `json:"pull_request_review_comment_url"`
	StartLine                   float64 `json:"start_line"`
	EndLine                     float64 `json:"end_line"`
	StartColumn                 float64 `json:"start_column"`
	EndColumn                   float64 `json:"end_column"`
	WorkflowRunID               int64   `json:"workflow_run_id"`
	JobID                       int64   `json:"job_id"`
}

type wireSecretAlert struct {
	CreatedAt         time.Time           `json:"created_at"`
	UpdatedAt         time.Time           `json:"updated_at"`
	ResolvedAt        time.Time           `json:"resolved_at"`
	ResolvedBy        *wireUser           `json:"resolved_by"`
	AssignedTo        *wireUser           `json:"assigned_to"`
	Resolution        string              `json:"resolution"`
	ResolutionComment string              `json:"resolution_comment"`
	BypassedAt        time.Time           `json:"push_protection_bypassed_at"`
	Bypassed          *bool               `json:"push_protection_bypassed"`
	BypassedBy        *wireUser           `json:"push_protection_bypassed_by"`
	Reviewer          *wireUser           `json:"push_protection_bypass_request_reviewer"`
	PubliclyLeaked    *bool               `json:"publicly_leaked"`
	MultiRepo         *bool               `json:"multi_repo"`
	Base64            *bool               `json:"is_base64_encoded"`
	First             *wireSecretLocation `json:"first_location_detected"`
	HTMLURL           string              `json:"html_url"`
	State             string              `json:"state"`
	SecretType        string              `json:"secret_type"`
	DisplayName       string              `json:"secret_type_display_name"`
	Provider          string              `json:"provider"`
	ProviderSlug      string              `json:"provider_slug"`
	ReviewerComment   string              `json:"push_protection_bypass_request_reviewer_comment"`
	RequestComment    string              `json:"push_protection_bypass_request_comment"`
	RequestURL        string              `json:"push_protection_bypass_request_html_url"`
	Validity          string              `json:"validity"`
	Number            int                 `json:"number"`
	MoreLocations     bool                `json:"has_more_locations"`
}

// wireLocation is one place a secret stands, its kind named.
type wireLocation struct {
	Type    string             `json:"type"`
	Details wireSecretLocation `json:"details"`
}

// wireInstance is one place a code-scanning alert stands.
type wireInstance struct {
	Ref         string `json:"ref"`
	AnalysisKey string `json:"analysis_key"`
	Environment string `json:"environment"`
	Category    string `json:"category"`
	State       string `json:"state"`
	CommitSHA   string `json:"commit_sha"`
	HTMLURL     string `json:"html_url"`
	Message     struct {
		Text string `json:"text"`
	} `json:"message"`
	Classifications []string         `json:"classifications"`
	Location        wireCodeLocation `json:"location"`
}

// wireProblem is GitHub's error body.
type wireProblem struct {
	Message string `json:"message"`
}

// wireRole is the repository record's permissions object: the account's
// role, whatever the token holds
// (https://docs.github.com/en/rest/repos/repos#get-a-repository).
type wireRole struct {
	Permissions *struct {
		Admin    bool `json:"admin"`
		Maintain bool `json:"maintain"`
		Push     bool `json:"push"`
	} `json:"permissions"`
}
