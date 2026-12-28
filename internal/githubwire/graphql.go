package githubwire

import (
	"encoding/json"
	"slices"

	"github.com/cplieger/forgeapi/v3/internal/limits"
)

// rateLimitSelection is the budget object every query document selects, which
// is how GitHub reports what a document cost.
const rateLimitSelection = `
  rateLimit { cost limit nodeCount remaining resetAt used }`

// RepositoryRoot is the root field every repository-scoped document selects
// and answers its absence at.
const RepositoryRoot = "repository"

// Document is one named GraphQL document: its operation name, its text, and
// Absence, a nullable root field whose NOT_FOUND error is the schema's answer for
// no such node, so an envelope carrying only that error is an answer.
type Document struct {
	Name    string
	Text    string
	Absence string
}

// RepoOwned is one owner's repositories, decoded into [DocOwnerPayload].
// repositoryOwner resolves a user and an organization alike, and
// ownerAffiliations is sent because the schema defaults it to [OWNER, COLLABORATOR].
// A null privacy filters nothing, and PRIVATE counts an internal repository
// private, as isPrivate does (the schema's RepositoryOwner.repositories).
var RepoOwned = Document{
	Name:    "RepoOwned",
	Absence: "repositoryOwner",
	Text: `query RepoOwned($owner: String!, $first: Int!, $after: String, $privacy: RepositoryPrivacy) {` + rateLimitSelection + `
  repositoryOwner(login: $owner) {
    __typename login url
    ... on User { databaseId }
    ... on Organization { databaseId }
    repositories(first: $first, after: $after, ownerAffiliations: [OWNER], privacy: $privacy) {
      pageInfo { hasNextPage endCursor }
      nodes {
        databaseId nameWithOwner description url visibility isArchived isFork isTemplate isMirror isEmpty
        parent { nameWithOwner }
        createdAt updatedAt pushedAt archivedAt
        repositoryTopics(first: 20) { nodes { topic { name } } }
        defaultBranchRef { name }
        hasIssuesEnabled viewerPermission mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed
      }
    }
  }
}
`,
}

// RepoOwnedPageCeiling is the most rows [RepoOwned] asks for on one page: GitHub
// refuses a connection's first argument above 100
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api).
const RepoOwnedPageCeiling = 100

// Envelope is the GraphQL response envelope, decoded whatever the status: an
// unknown field, an unresolvable selection and a partial result all arrive at
// HTTP 200.
type Envelope struct {
	Data   json.RawMessage `json:"data"`
	Errors []DocError      `json:"errors"`
}

// CarriesData reports whether the envelope answered a payload beside its
// errors. An omitted data member leaves Data empty and one spelled null holds
// the four bytes of that literal; both are no data.
func (e *Envelope) CarriesData() bool {
	return len(e.Data) > 0 && string(e.Data) != "null"
}

// DocError is one envelope error. Path is a heterogeneous array of strings and
// integers on GitHub, so it is held raw.
type DocError struct {
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Path    json.RawMessage `json:"path"`
}

// notFoundType is the discriminator GitHub sends for a node no one holds.
const notFoundType = "NOT_FOUND"

// ForbiddenType is the discriminator GitHub sends for a node the credential
// may not read.
const ForbiddenType = "FORBIDDEN"

// OnlyAbsent reports errors that each are a NOT_FOUND at path or on the way
// to it, and at least one: what stands there does not exist.
func OnlyAbsent(errs []DocError, path ...string) bool {
	return len(errs) > 0 && !slices.ContainsFunc(errs, func(e DocError) bool { return !e.absent(path) })
}

// FailedAt reports an error that says a null at path is a value GitHub could
// not read rather than one that does not exist: one on the way there, or one
// below, since a field that fails nulls its nearest nullable parent
// (https://spec.graphql.org/October2021/#sec-Handling-Field-Errors), or one
// that names no path.
func FailedAt(errs []DocError, path ...string) bool {
	return slices.ContainsFunc(errs, func(e DocError) bool {
		at := e.ErrorPath()
		for i := range min(len(at), len(path)) {
			if at[i] != path[i] {
				return false
			}
		}
		return !e.absent(path)
	})
}

// absent reports a NOT_FOUND at path or on the way to it.
func (e *DocError) absent(path []string) bool {
	at := e.ErrorPath()
	if e.Type != notFoundType || len(at) == 0 || len(at) > len(path) {
		return false
	}
	for i := range at {
		if at[i] != path[i] {
			return false
		}
	}
	return true
}

// SaidSecondary reports whether an envelope error carries the secondary-limit
// message ([limits.SecondaryMessage]).
func SaidSecondary(errs []DocError) bool {
	return slices.ContainsFunc(errs, func(e DocError) bool { return limits.SecondaryMessage(e.Message) })
}

// LimitErrors is errs as [limits.DocumentLimited] reads them.
func LimitErrors(errs []DocError) []limits.EnvelopeError {
	out := make([]limits.EnvelopeError, len(errs))
	for i, e := range errs {
		out[i] = limits.EnvelopeError{Type: e.Type, Message: e.Message}
	}
	return out
}
