package github

import "github.com/cplieger/forgeapi/v4"

// The roles this family claims, asserted at compile time beside the type that
// claims them, so a method added to a published role stops compiling here.
var (
	_ forgeapi.Identity     = (*Client)(nil)
	_ forgeapi.Repos        = (*Client)(nil)
	_ forgeapi.Capabilities = (*Client)(nil)
	_ forgeapi.Governor     = (*Client)(nil)
)
