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

// on reports whether the error's path starts at the root field named.
func (e *DocError) on(field string) bool {
	var path []json.RawMessage
	var first string
	return json.Unmarshal(e.Path, &path) == nil && len(path) > 0 &&
		json.Unmarshal(path[0], &first) == nil && first == field
}

// OnlyAbsent reports an envelope whose every error is a NOT_FOUND on the
// document's nullable root.
func (d *Document) OnlyAbsent(errs []DocError) bool {
	return d.Absence != "" && len(errs) > 0 && !slices.ContainsFunc(errs, func(e DocError) bool { return e.Type != notFoundType || !e.on(d.Absence) })
}

// Failed reports an error that is no NOT_FOUND: a null beside it may be a
// value GitHub could not read rather than one that does not exist, since a
// field that fails nulls its nearest nullable parent
// (https://spec.graphql.org/October2021/#sec-Handling-Field-Errors).
func Failed(errs []DocError) bool {
	return slices.ContainsFunc(errs, func(e DocError) bool { return e.Type != notFoundType })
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
