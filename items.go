package forgeapi

import (
	"errors"
	"log/slog"
	"net/netip"
	"time"
)

// errNoAccountID is a user record answering no positive id: the account's
// quota is keyed by that id, so the answer is refused as undecodable.
var errNoAccountID = errors.New("the user record carries no positive id")

// Account is the authenticated identity on one connection.
type Account struct {
	// TokenFacts is what the forge states about the token itself: GitLab's
	// token route for a personal, group or project token. It is nil where the
	// family states nothing or the route answered no record.
	TokenFacts *TokenFacts
	// Login is the account name, which is also the username a git credential
	// helper hands over on the family that expects one.
	Login string
	// Name is the display name where the instance exposes one.
	Name string
	// Email is the account email where the instance exposes one.
	Email string
	// WebURL is the account's page on the instance.
	WebURL string
	// Scopes are the granted scopes where the family reports them, which is
	// what makes a grant capability evidence rather than inference. It is nil
	// where the family does not.
	Scopes []string
	// ID is the account's numeric id on the instance, positive, which a
	// rename does not change.
	ID int64
	// Credential is what the forge calls the token this connection
	// authenticates with.
	Credential TokenKind
}

// TokenFacts is what the forge states about the token a connection carries.
// LastUsedIPs are the addresses that used the token, the account holder's
// personal data, which belong in an answer to that account and in no log line
// or error.
type TokenFacts struct {
	// Created is the token's minting instant.
	Created time.Time
	// LastUsed is the instant the token was last used, zero where never.
	LastUsed time.Time
	// Expires is the day the token expires, at midnight UTC, zero for a
	// token that never does.
	Expires time.Time
	// LastUsedIPs are at most five addresses the forge saw the token used
	// from, an answer that is not an IP address left out.
	LastUsedIPs []netip.Addr
}

// LogValue renders f as a fixed placeholder, so a logged Account carries no
// address.
func (*TokenFacts) LogValue() slog.Value { return slog.StringValue("[token facts]") }

// OwnerKind is what an owner is on its forge.
type OwnerKind int

// The owner kinds. OwnerOrg is a GitHub organization, a GitLab group or
// subgroup, or a Gitea or Forgejo organization. A repository's owner is
// OwnerUnknown on Forgejo and on Gitea before 28 where the instance refuses the
// token the owner read, as it does a token without the organization or user
// scope; its ForgeID and Login are the record's.
const (
	OwnerUnknown OwnerKind = iota
	OwnerUser
	OwnerOrg
)

// Owner is a user or an organization that owns repositories.
type Owner struct {
	// Login is the owner's name, on GitLab the namespace's full path
	// ("group/subgroup").
	Login string
	// WebURL is the owner's page on the instance.
	WebURL string
	// ForgeID is the owner's numeric id on the instance, positive, which a
	// rename does not change.
	ForgeID int64
	Kind    OwnerKind
}

// Visibility is the filter [WithVisibility] holds a repository list to. Its
// zero value is the unknown member, which no list takes.
type Visibility int

// The visibilities. VisibilityPrivate is every repository whose
// [Repository.Private] is true, an internal one included, and
// VisibilityPublic every other.
const (
	VisibilityUnknown Visibility = iota
	VisibilityPrivate
	VisibilityPublic
)

// Repository is one repository a connection can reach.
type Repository struct {
	// Ref addresses it.
	Ref RepoRef
	// Description is the repository description.
	Description string
	// WebURL is its page on the instance.
	WebURL string
	// CloneURL is the HTTPS clone URL, whose origin is the one a credential
	// helper answers for.
	CloneURL string
	// UpdatedAt is the last update the instance reported, zero where it
	// reported none.
	UpdatedAt time.Time
	// Affordances is what this repository allows, including its default
	// branch. It is the repository-scoped capability record and carries its own
	// evidence semantics.
	Affordances RepoAffordances
	// Owner is the user or organization that owns it.
	Owner Owner
	// ForgeID is the repository's numeric id on the instance, positive, which
	// a rename and a transfer keep while they change [RepoRef.ID]: it is the
	// key that re-finds a repository through [ByForgeID].
	ForgeID int64
	// Private reports a private repository.
	Private bool
	// Archived reports an archived repository, where every mutation is refused
	// with [CodeRepoArchived] until an operator unarchives it.
	Archived bool
	// Fork reports a fork.
	Fork bool
}
