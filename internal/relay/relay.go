// Package relay reads the page position a GraphQL connection answers, its
// pageInfo, as GitHub and GitLab both write it: the Relay cursor
// connections specification, where hasNextPage is never null.
package relay

import "slices"

// PageInfo is a connection's page position, each field nil where the
// answer left it out or wrote null.
type PageInfo struct {
	EndCursor   *string `json:"endCursor"`
	HasNextPage *bool   `json:"hasNextPage"`
}

// Unstated is the refusal of a page whose position [PageInfo.Next] reads
// no verdict from.
const Unstated = "the forge answered a connection page that does not say whether more rows follow, or says so with no new cursor to read them by"

// Next is the cursor the page after p's is asked after, empty where the
// connection ends at p, and whether p states that at all: hasNextPage
// present and, where true, an endCursor neither empty nor one of sent, the
// cursors the walk has asked after.
func (p PageInfo) Next(sent ...string) (string, bool) {
	switch {
	case p.HasNextPage == nil:
		return "", false
	case !*p.HasNextPage:
		return "", true
	case p.EndCursor == nil || *p.EndCursor == "" || slices.Contains(sent, *p.EndCursor):
		return "", false
	}
	return *p.EndCursor, true
}

// Ends reports whether the connection ends at p. Only an observed
// hasNextPage false says so, so a connection read for its first page alone
// is whole only on a field the answer wrote.
func (p PageInfo) Ends() bool { return p.HasNextPage != nil && !*p.HasNextPage }

// Continues reports whether the connection goes on past p: only an observed
// hasNextPage true says so.
func (p PageInfo) Continues() bool { return p.HasNextPage != nil && *p.HasNextPage }
