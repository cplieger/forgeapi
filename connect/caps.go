package connect

import (
	"slices"

	"github.com/cplieger/forgeapi/v3"
)

// Caps is what the check read from the forge with the candidate credential.
type Caps struct {
	Grant forgeapi.GrantCaps
	// Probed is the owner the check probed; empty where it probed none.
	Probed string
	// TokenFacts is what the forge states about the token itself, nil where it
	// states nothing; its addresses print as a placeholder.
	TokenFacts *forgeapi.TokenFacts
	// Owners is the first page of the owners the account reaches.
	Owners []forgeapi.Owner
	// Permissions are the permissions the check probed, in request order.
	Permissions []string
	Credential  forgeapi.TokenKind
	// OwnersPartial is true where Owners is not the whole list: the forge
	// marked the page partial, another page follows, or, for an App
	// installation, which reads no account, the owners were not read.
	OwnersPartial bool
}

// clone answers c with its slices unshared, so a consumer's check cannot
// change what the check answers.
func (c *Caps) clone() Caps {
	out := *c
	out.Owners, out.Permissions = slices.Clone(c.Owners), slices.Clone(c.Permissions)
	if c.TokenFacts != nil {
		facts := *c.TokenFacts
		out.TokenFacts = &facts
	}
	return out
}
