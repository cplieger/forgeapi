package forgeapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"slices"
	"time"
)

// errNoAccountID is a user record answering no positive id: the account's
// quota is keyed by that id, so the answer is refused as undecodable.
var errNoAccountID = errors.New("the user record carries no positive id")

// Account is the authenticated identity on one connection.
type Account struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, the token's facts and the identity first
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
	// CreatedAt is when the account was created, zero where the forge
	// shows the token none.
	CreatedAt time.Time
	// Kind is whether the account is a person or a bot, where the forge
	// says.
	Kind AccountKind
	// Credential is what the forge calls the token this connection
	// authenticates with.
	Credential TokenKind
}

// TokenFacts is what the forge states about the token a connection carries.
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
	LastUsedIPs TokenAddresses
}

// TokenAddresses are addresses that used a token, the account holder's
// personal data, which belong in an answer to that account and in no log line
// or error. fmt, slog and encoding/json never print them: a direct rendering
// prints one fixed placeholder, and one reaching the field with no method call
// prints only a function address. [TokenAddresses.Addrs] copies them out.
type TokenAddresses struct {
	// list is a closure because fmt, on a value it reaches with no method
	// call (a bad verb, an unexported field), prints a func as its address
	// and never what it captured.
	list func() []netip.Addr
}

// newTokenAddresses holds addrs, which the caller no longer writes.
func newTokenAddresses(addrs []netip.Addr) TokenAddresses {
	if len(addrs) == 0 {
		return TokenAddresses{}
	}
	return TokenAddresses{list: func() []netip.Addr { return slices.Clone(addrs) }}
}

// Addrs returns a copy of the addresses, nil where the forge stated none.
func (a TokenAddresses) Addrs() []netip.Addr {
	if a.list == nil {
		return nil
	}
	return a.list()
}

// tokenAddressesText is what every rendering of [TokenAddresses] prints.
const tokenAddressesText = "[token addresses]"

// Format renders the addresses as the placeholder, for every verb.
func (TokenAddresses) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, tokenAddressesText) }

// MarshalJSON encodes the addresses as the placeholder.
func (TokenAddresses) MarshalJSON() ([]byte, error) { return json.Marshal(tokenAddressesText) }

// LogValue renders the addresses as the placeholder.
func (TokenAddresses) LogValue() slog.Value { return slog.StringValue(tokenAddressesText) }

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

// Visibility is who can see a repository, and the filter [WithVisibility]
// holds a repository list to. Its zero value is the unknown member, which no
// list takes.
type Visibility int

// The visibilities.
const (
	// VisibilityUnknown is the zero value: the forge named none, or one
	// outside the mapping table, which is counted and logged.
	VisibilityUnknown Visibility = iota
	// VisibilityPrivate is a repository only the accounts given access see.
	VisibilityPrivate
	// VisibilityPublic is a repository anyone sees.
	VisibilityPublic
	// VisibilityInternal is GitHub Enterprise's internal repository and
	// GitLab's internal project, which the instance's signed-in accounts
	// see, and on Gitea and Forgejo a repository that is not private under
	// an owner whose own visibility is private, which that owner's members
	// see.
	VisibilityInternal
)

// String returns the member's spelling: "unknown", "private", "public" or
// "internal".
func (v Visibility) String() string {
	return nameOf([]string{nameUnknown, githubPrivate, memberPublic, memberInternal}, v)
}

var _ fmt.Stringer = Visibility(0)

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
	// CreatedAt is when it was created.
	CreatedAt time.Time
	// PushedAt is its last push. Only GitHub sends it.
	PushedAt time.Time
	// ArchivedAt is when it was archived, zero for one that is not. GitHub
	// sends it on an owner-scoped list alone, and GitLab never.
	ArchivedAt time.Time
	// Parent is the repository it was forked from, the zero reference for
	// one that is not a fork or whose parent the route does not send.
	Parent RepoRef
	// Topics are its topics, in the forge's order.
	Topics []string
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
	// Visibility is who can see it.
	Visibility Visibility
	// Archived reports an archived repository, where every mutation is refused
	// with [CodeRepoArchived] until an operator unarchives it.
	Archived bool
	// Fork reports a fork.
	Fork bool
	// IsTemplate reports a template repository. GitLab sends none.
	IsTemplate bool
	// Mirror reports a repository mirrored from another; GitLab sends it
	// where its edition offers pull mirroring.
	Mirror bool
	// Empty reports a repository with no commit. GitHub sends it on an
	// owner-scoped list alone.
	Empty bool
}
