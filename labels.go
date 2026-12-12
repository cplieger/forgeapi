package forgeapi

import "strings"

// Label is one label of a repository, or one on an item.
type Label struct {
	// Name is the label's name, which the label routes address it by.
	Name string
	// Color is its colour as #rrggbb in lower case, whatever spelling the
	// forge sends, empty where it sends none or one outside that form.
	Color string
	// Description is its description.
	Description string
}

// labelColor is a forge's colour spelling as #rrggbb in lower case: GitHub
// sends six hex digits bare, the other forges with a leading #, GitLab in
// either case. Any other form reads empty.
func labelColor(raw string) string {
	hex := strings.ToLower(strings.TrimPrefix(raw, "#"))
	if len(hex) != 6 || strings.Trim(hex, "0123456789abcdef") != "" {
		return ""
	}
	return "#" + hex
}
