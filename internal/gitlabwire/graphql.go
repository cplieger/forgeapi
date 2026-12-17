package gitlabwire

import (
	"encoding/json"
	"net/url"
	"strings"
)

// GitLab serves its GraphQL endpoint beside the versioned REST root, on the
// same origin: https://docs.gitlab.com/api/graphql/ and /api/rest/.
const (
	restPath     = "/api/v4"
	documentPath = "/api/graphql"
)

// DocumentURL is where a connection whose REST root is api posts its GraphQL
// documents: api with its final /api/v4 replaced by /api/graphql, the mount
// spelled as api escapes it. ok is false for a root not ending in /api/v4,
// which names no document endpoint.
func DocumentURL(api *url.URL) (string, bool) {
	mount, ok := strings.CutSuffix(strings.TrimSuffix(api.EscapedPath(), "/"), restPath)
	if !ok {
		return "", false
	}
	return api.Scheme + "://" + api.Host + mount + documentPath, true
}

// VarFullPath is the variable every document addresses its project or namespace by.
const VarFullPath = "fullPath"

// Document is one named GraphQL document: its operation name and its text.
type Document struct {
	Name string
	Text string
}

// OwnerLookup resolves an owner by name to its group or user id; it decodes
// into [OwnerPayload]. The routes of an owner named by digits alone take it,
// since every namespace route reads such a name as a numeric id
// (lib/api/helpers.rb find_group, app/finders/user_finder.rb), and so does the
// cross-repository issue list's owner scope, since GitLab answers it for any
// group or user the token can see. Groups and users share one namespace of
// paths, so at most one member answers.
var OwnerLookup = Document{
	Name: "OwnerLookup",
	Text: `query OwnerLookup($fullPath: ID!, $username: String!) {
  group(fullPath: $fullPath) { id fullPath webUrl }
  user(username: $username) { id username webUrl namespace { id } }
  queryComplexity { score limit }
}
`,
}

// CurrentNamespace reads the authenticated user's personal namespace, whose
// id is the one every namespace route and group shares, unlike the user's
// own id; it decodes into [CurrentPayload]. No REST route answers it in one
// request (lib/api/entities/user_public.rb exposes no namespace id).
var CurrentNamespace = Document{
	Name: "CurrentNamespace",
	Text: `query CurrentNamespace {
  currentUser { webUrl namespace { id fullPath } }
  queryComplexity { score limit }
}
`,
}

// Envelope is the GraphQL response envelope, decoded whatever the status: an
// unknown field, an unresolvable selection and a complexity refusal all arrive
// at HTTP 200.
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

// SchemaCodes is graphql-ruby 2.6.10's static-validation codes for a name
// a document uses that the schema lacks, the version GitLab's Gemfile.lock
// pins (lib/graphql/static_validation/rules/fields_are_defined_on_type_error.rb,
// fragment_types_exist_error.rb, arguments_are_defined_error.rb,
// argument_literals_are_compatible_error.rb, variables_are_input_types_error.rb,
// variables_are_used_and_defined_error.rb). variableNotUsed is one because a
// missing field's arguments are never visited, so a variable only it uses
// reads as unused.
var SchemaCodes = []string{"undefinedField", "undefinedType", "argumentNotAccepted", "argumentLiteralsIncompatible", "variableRequiresValidType", "variableNotUsed"}

// DocError is one envelope error. Extensions carry GitLab's own discriminator
// where it sends one.
type DocError struct {
	Message    string `json:"message"`
	Extensions struct {
		Code string `json:"code"`
	} `json:"extensions"`
	Path json.RawMessage `json:"path"`
}
