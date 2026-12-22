package security

import (
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The wire shapes of the findings documents, as GitLab's schema types them
// (ee/app/graphql/types/vulnerability_type.rb and the types it names at
// v19.6.3-ee). Only selected fields are declared.

// wirePage is one findings page: under project or group, or at the root
// with the instance dashboard's count.
type wirePage struct {
	Project         *wireScope `json:"project"`
	Group           *wireScope `json:"group"`
	Vulnerabilities *wireNodes `json:"vulnerabilities"`
	Dashboard       *struct {
		Count *wireCount `json:"vulnerabilitySeveritiesCount"`
	} `json:"instanceSecurityDashboard"`
}

type wireNodes struct {
	PageInfo seam.PageInfo       `json:"pageInfo"`
	Nodes    []wireVulnerability `json:"nodes"`
}

type wireScope struct {
	Count           *wireCount `json:"vulnerabilitySeveritiesCount"`
	ID              string     `json:"id"`
	Vulnerabilities wireNodes  `json:"vulnerabilities"`
}

// wireCount is the scope's count per severity, each field an Int with
// fallback 0 (ee/app/graphql/types/vulnerability_severities_count_type.rb).
type wireCount struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Info     int `json:"info"`
	Unknown  int `json:"unknown"`
}

// sum is the count's total, [forgeapi.CountUnknown] where GitLab answered
// none.
func (c *wireCount) sum() int {
	if c == nil {
		return forgeapi.CountUnknown
	}
	return c.Critical + c.High + c.Medium + c.Low + c.Info + c.Unknown
}

type wirePerson struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// person is p with the number its global id ends in, nil where GitLab
// named none.
func (p *wirePerson) person() *Person {
	if p == nil {
		return nil
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(p.ID, "gid://gitlab/User/"), 10, 64)
	return &Person{Username: p.Username, ID: id}
}

type wireIdentifier struct {
	ExternalType string `json:"externalType"`
	ExternalID   string `json:"externalId"`
	Name         string `json:"name"`
	URL          string `json:"url"`
}

// wireLocation is every location fragment's fields in one shape: the
// fragments select the same names on their own types.
type wireLocation struct {
	StartLine *string `json:"startLine"`
	EndLine   *string `json:"endLine"`
	File      string  `json:"file"`
	Image     string  `json:"image"`
	// Hostname, Path, Param and RequestMethod are a DAST location's.
	Hostname      string `json:"hostname"`
	Path          string `json:"path"`
	Param         string `json:"param"`
	RequestMethod string `json:"requestMethod"`
	Dependency    struct {
		Package struct {
			Name string `json:"name"`
		} `json:"package"`
		Version string `json:"version"`
	} `json:"dependency"`
}

type wireMR struct {
	IID    string `json:"iid"`
	Title  string `json:"title"`
	State  string `json:"state"`
	WebURL string `json:"webUrl"`
}

type wireTokenStatus struct {
	Status string `json:"status"`
}

func (s *wireTokenStatus) status() string {
	if s == nil {
		return ""
	}
	return s.Status
}

type wireVulnerability struct {
	DetectedAt      time.Time        `json:"detectedAt"`
	UpdatedAt       *time.Time       `json:"updatedAt"`
	ConfirmedAt     *time.Time       `json:"confirmedAt"`
	ResolvedAt      *time.Time       `json:"resolvedAt"`
	DismissedAt     *time.Time       `json:"dismissedAt"`
	ConfirmedBy     *wirePerson      `json:"confirmedBy"`
	ResolvedBy      *wirePerson      `json:"resolvedBy"`
	DismissedBy     *wirePerson      `json:"dismissedBy"`
	FalsePositive   *bool            `json:"falsePositive"`
	TokenStatus     *wireTokenStatus `json:"findingTokenStatus"`
	MergeRequest    *wireMR          `json:"mergeRequest"`
	Location        wireLocation     `json:"location"`
	Primary         wireIdentifier   `json:"primaryIdentifier"`
	Title           string           `json:"title"`
	ID              string           `json:"id"`
	Severity        string           `json:"severity"`
	State           string           `json:"state"`
	ReportType      string           `json:"reportType"`
	WebURL          string           `json:"webUrl"`
	StateComment    string           `json:"stateComment"`
	DismissalReason string           `json:"dismissalReason"`
	DueDate         string           `json:"dueDate"`
	Scanner         struct {
		Name string `json:"name"`
	} `json:"scanner"`
	Project struct {
		FullPath string `json:"fullPath"`
	} `json:"project"`
	MergeRequests *struct {
		PageInfo seam.PageInfo `json:"pageInfo"`
		Nodes    []wireMR      `json:"nodes"`
	} `json:"mergeRequests"`
	External struct {
		PageInfo seam.PageInfo `json:"pageInfo"`
		Nodes    []struct {
			ExternalIssue struct {
				Tracker   string `json:"externalTracker"`
				Reference string `json:"relativeReference"`
				Title     string `json:"title"`
				Status    string `json:"status"`
				WebURL    string `json:"webUrl"`
			} `json:"externalIssue"`
		} `json:"nodes"`
	} `json:"externalIssueLinks"`
	IssueLinks struct {
		PageInfo seam.PageInfo `json:"pageInfo"`
		Nodes    []struct {
			LinkType string `json:"linkType"`
			Issue    wireMR `json:"issue"`
		} `json:"nodes"`
	} `json:"issueLinks"`
	CVSS []struct {
		Vendor       string  `json:"vendor"`
		Vector       string  `json:"vector"`
		Severity     string  `json:"severity"`
		Version      float64 `json:"version"`
		BaseScore    float64 `json:"baseScore"`
		OverallScore float64 `json:"overallScore"`
	} `json:"cvss"`
	Identifiers             []wireIdentifier `json:"identifiers"`
	ResolvedOnDefaultBranch bool             `json:"resolvedOnDefaultBranch"`
	PresentOnDefaultBranch  bool             `json:"presentOnDefaultBranch"`
}

// wireWrite is a state mutation's payload
// (ee/app/graphql/mutations/concerns/mutations/vulnerability_state_transitions.rb:14-31
// at v19.6.3-ee).
type wireWrite struct {
	Vulnerability *wireVulnerability `json:"vulnerability"`
	Errors        []string           `json:"errors"`
}
