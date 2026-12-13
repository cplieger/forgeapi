package gitlabwire

import "time"

// The release and tag routes' wire shapes: lib/api/entities/release.rb,
// basic_release_details.rb, releases/link.rb and tag.rb at v19.6.3-ee.
type (
	// RestRelease is a release record.
	RestRelease struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		Name            string     `json:"name"`
		TagName         string     `json:"tag_name"`
		Description     string     `json:"description"`
		CreatedAt       time.Time  `json:"created_at"`
		ReleasedAt      *time.Time `json:"released_at"`
		UpcomingRelease bool       `json:"upcoming_release"`
		Author          *RestUser  `json:"author"`
		Commit          *struct {
			ID string `json:"id"`
		} `json:"commit"`
		Assets struct {
			Links []RestReleaseLink `json:"links"`
		} `json:"assets"`
		Links struct {
			Self string `json:"self"`
		} `json:"_links"`
	}

	// RestReleaseLink is one link a release carries.
	RestReleaseLink struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		LinkType string `json:"link_type"`
		ID       int64  `json:"id"`
	}

	// RestTag is a tag record.
	RestTag struct {
		CreatedAt *time.Time `json:"created_at"`
		Commit    *struct {
			ID string `json:"id"`
		} `json:"commit"`
		Name      string `json:"name"`
		Message   string `json:"message"`
		Protected bool   `json:"protected"`
	}
)
