package connect

import "github.com/cplieger/forgeapi/v3"

// Caps is what the check read from the forge with the candidate credential.
type Caps struct {
	Grant forgeapi.GrantCaps
	// Owners is the first page of the owners the account reaches.
	Owners []forgeapi.Owner
	// Permissions are the permissions the check probed, in request order.
	Permissions []string
	Credential  forgeapi.TokenKind
	// OwnersPartial is true where Owners is not the whole list: the forge
	// marked the page partial or another page follows.
	OwnersPartial bool
}
