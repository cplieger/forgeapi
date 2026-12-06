package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/githublimit"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// documentPrefix opens the continuation a LIST DOCUMENT mints, which is a different
// encoding from the page-numbered one the REST lists use: the document's own cursor
// is an opaque upstream string whose bytes are outside the class
// [forgeapi.ValidateCursor] admits, so it crosses the surface base64url encoded.
const documentPrefix = "g"

// searchPrefix opens the continuation the two cross-repository SEARCHES mint. It is
// apart from [documentPrefix] because it carries a fact more than a position: the
// rows the walk has been served, which a page ending short of the search's stated
// total reports in [forgeapi.PartialResultWindow]'s count. So a repository list
// handed one would resume from a position in a different connection, and a search
// handed a repository list's would count a walk it never saw.
const searchPrefix = "s"

// rateLimitSelection is the budget object every query document selects, which is how
// this product reports what a document cost. What the credential has left and when
// its window renews arrive in the response's rate-limit headers, as on REST.
const rateLimitSelection = `
  rateLimit { cost limit nodeCount remaining resetAt used }`

// document is one named GraphQL document this family ships: its operation name, its
// text, and whether it is a mutation, which the transport governs as a write. A
// document is not an operation, and the operations that reach each are named in its
// own comment below.
//
// absence names a nullable root field whose NOT_FOUND error is the schema's answer for
// no such node, so an envelope carrying only that error is an answer, not a refusal.
type document struct {
	name     string
	text     string
	absence  string
	mutation bool
}

// repoOwned is one owner's repositories, whose caller is [Client.ListRepos] under an
// owner scope. repositoryOwner resolves a user and an organization alike, and
// ownerAffiliations is sent because the schema defaults it to [OWNER, COLLABORATOR].
var repoOwned = document{
	name:    "RepoOwned",
	absence: "repositoryOwner",
	text: `query RepoOwned($owner: String!, $first: Int!, $after: String) {` + rateLimitSelection + `
  repositoryOwner(login: $owner) {
    repositories(first: $first, after: $after, ownerAffiliations: [OWNER]) {
      pageInfo { hasNextPage endCursor }
      nodes {
        nameWithOwner description url isPrivate isArchived isFork updatedAt
        defaultBranchRef { name }
        hasIssuesEnabled viewerPermission mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed
      }
    }
  }
}
`,
}

// repoOwnedPageCeiling is the most rows [repoOwned] asks for on one page: this
// product refuses a connection's first argument above 100
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api).
const repoOwnedPageCeiling = 100

// envelope is the GraphQL response envelope, decoded whenever the body is JSON
// whatever the status: an unknown field, an unresolvable selection and a partial
// result all arrive at HTTP 200, so the status alone classifies none of them.
type envelope struct {
	Data   json.RawMessage `json:"data"`
	Errors []docError      `json:"errors"`
}

// carriesData reports whether this envelope answered a payload beside its errors,
// which is what separates a partial success from a refusal.
//
// The two ways an envelope declines to answer are not the same bytes. An OMITTED data
// member leaves the raw message empty; a data member spelled JSON null holds the four
// bytes of that literal, so a length test alone reads the second as a payload and
// reports a refusal as partial data.
func (e *envelope) carriesData() bool {
	return len(e.Data) > 0 && string(e.Data) != "null"
}

// docError is one envelope error. Its path is a HETEROGENEOUS array of strings and
// integers on this product, measured, which is why it is held as raw JSON rather than
// as a typed list that would fail to decode the other element type.
type docError struct {
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Path    json.RawMessage `json:"path"`
}

// notFoundType is the discriminator this product sends for a node no one holds.
const notFoundType = "NOT_FOUND"

// on reports whether this error's path starts at the root field named.
func (e *docError) on(field string) bool {
	var path []json.RawMessage
	var first string
	return json.Unmarshal(e.Path, &path) == nil && len(path) > 0 &&
		json.Unmarshal(path[0], &first) == nil && first == field
}

// absenceOf reads an envelope's errors against the document's nullable root: whether
// every error is a NOT_FOUND on it, and the first other error on it, which is a
// resolver failure that nulled the root rather than an absence.
func (d *document) absenceOf(errs []docError) (onlyNotFound bool, failure *docError) {
	if d.absence == "" || len(errs) == 0 {
		return false, nil
	}
	onlyNotFound = true
	for i := range errs {
		absent := errs[i].Type == notFoundType && errs[i].on(d.absence)
		onlyNotFound = onlyNotFound && absent
		if failure == nil && !absent && errs[i].on(d.absence) {
			failure = &errs[i]
		}
	}
	return onlyNotFound, failure
}

// docData is the decoded `data` of one document, which reports what the endpoint
// charged for it off the budget object every document selects.
type docData interface {
	cost() int
}

// docResult is what one document execution answered beside the decoded payload: the
// cost the endpoint charged, and whether data arrived BESIDE errors, which is the
// partial success the caller marks rather than truncating or failing.
type docResult struct {
	// Answer is the answer the document came on.
	Answer *transport.Response
	// Refusal is the first envelope error's message, quoted, on a partial answer: a
	// mutation whose payload is null beside an error is refused by that error.
	Refusal string
	// RootFailure is the quoted message of a non-NOT_FOUND error on the document's
	// absence root, empty where none arrived: the root's null is then that failure.
	RootFailure string
	// errors are the envelope errors of a partial answer, which a caller places
	// against the rows they fell in (see [docResult.placed]).
	errors  []docError
	Cost    int
	Partial bool
}

// execute sends one document and decodes its data into out.
//
// What it does with the two channels is the classification rule this product needs,
// and neither alone is sufficient. The envelope is decoded whatever the status; a
// non-2xx whose body carries no envelope is mapped from the status alone; the real
// status is carried always; and data present beside errors yields the data plus the
// partial marker, which on this product is a MEASURED shape rather than a defensive
// one, since a selection needing context the caller cannot supply answers 200 with the
// scalars populated and one error per nulled node.
//
// It carries no header of this family's own. The date version this family pins names
// a REST API version, so the pin belongs to the two REST helpers and sending it here
// would name a REST version on a surface that has none.
func (c *Client) execute(ctx context.Context, op string, doc document, vars map[string]any, out docData) (docResult, error) {
	resp, err := c.core.Do(ctx, &transport.Request{
		Op:     op,
		Method: http.MethodPost,
		Body: map[string]any{
			"operationName": doc.name,
			"query":         doc.text,
			"variables":     vars,
		},
		Document:    true,
		Mutation:    doc.mutation,
		AbsoluteURL: c.documentURL,
	})
	c.noteResponse(resp)
	body := responseBody(resp)
	var env envelope
	decodeErr := transport.Decode(body, &env)
	decoded := decodeErr == nil
	if err != nil && (!decoded || len(env.Errors) == 0 || transport.IsThrottled(err)) {
		markSecondary(err, decoded, env.Errors)
		return docResult{}, err
	}
	if !decoded {
		return docResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, decodeErr)
	}
	onlyNotFound, rootFailure := doc.absenceOf(env.Errors)
	if len(env.Errors) > 0 && !env.carriesData() {
		return c.noData(ctx, op, doc, resp, env.Errors, err, onlyNotFound)
	}
	if err := transport.Decode(env.Data, out); err != nil {
		return docResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, err)
	}
	result := docResult{Answer: resp, Cost: out.cost(), Partial: len(env.Errors) > 0}
	if result.Cost > 0 {
		c.core.Price(result.Cost)
	}
	if result.Partial {
		c.countEnvelope(resp, env.Errors)
		result.Refusal = resp.Quote(env.Errors[0].Message).String()
		result.errors = env.Errors
	}
	if rootFailure != nil {
		result.RootFailure = resp.Quote(rootFailure.Message).String()
	}
	return result, nil
}

// responseBody is the bytes of a response that may have come back with a failure,
// because the envelope is read on that arm too.
func responseBody(resp *transport.Response) []byte {
	if resp == nil {
		return nil
	}
	return resp.Body
}

// noData is what an envelope carrying errors and no data answers, in the order the
// evidence outranks itself: a throttle, an absence, the refusal the instance's own
// status earned ([Client.refuseRequest]), then the document's own failure
// ([Client.refuseDocument]). sendErr is the failure the exchange answered with,
// nil where the instance answered the request.
func (c *Client) noData(ctx context.Context, op string, doc document, resp *transport.Response,
	errs []docError, sendErr error, onlyNotFound bool,
) (docResult, error) {
	if limited := c.documentLimit(ctx, op, doc, resp, errs); limited != nil {
		return docResult{}, limited
	}
	if onlyNotFound {
		c.countEnvelope(resp, errs)
		return docResult{Answer: resp}, nil
	}
	var refused *transport.Failure
	if asForgeError(sendErr, &refused) {
		return docResult{}, c.refuseRequest(ctx, op, doc, resp, errs, refused)
	}
	return docResult{}, c.refuseDocument(ctx, op, doc, resp, errs)
}

// refuseDocument is the refusal an envelope carrying errors and no data earns on an
// answer the instance did not refuse, which on this product is a 200, so the failure
// is the document's own.
// [Client.refuseRequest] is the refused request's.
//
// The kind is the upstream one and no code is minted, which is this library's own rule
// that an unmapped combination stays upstream and is never guessed: the shapes
// measured on this product are the document's own failure rather than a classifiable
// cause, and mapping on the message text is the guess this library refuses. The
// counter carries the envelope's own type where it sent one, so a shape this reading
// does not cover is visible as that rather than as a bare upstream failure. The
// envelope's message is the instance's text, so it is quoted as the response's.
func (c *Client) refuseDocument(ctx context.Context, op string, doc document, resp *transport.Response, errs []docError) *transport.Failure {
	c.countEnvelope(resp, errs)
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindUpstream,
		"the "+doc.name+" document was refused: "+errs[0].Message)
}

// refuseRequest is the refusal an envelope carrying errors and no data earns where the
// instance refused the REQUEST, refused being the verdict its status earned. That
// verdict stands, with its kind, code and what it says the credential lacks, and the
// envelope's own text rides the message. The document route is untouched, since a
// refusal of the request is not the document's failure: a 403 is the credential's
// answer or a throttle's, and a 5xx is the instance's, and the next call would answer
// the document.
func (c *Client) refuseRequest(ctx context.Context, op string, doc document, resp *transport.Response, errs []docError, refused *transport.Failure) *transport.Failure {
	c.countEnvelope(resp, errs)
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, refused.Code, refused.Kind,
		"the "+doc.name+" document was refused: "+errs[0].Message)
	fe.Needs, fe.RetryAfter, fe.Secondary = refused.Needs, refused.RetryAfter, refused.Secondary
	return fe
}

// documentLimit is the rate limit an envelope carrying errors and no data is, read
// as [githublimit.DocumentLimited] reads it with any envelope error's message, nil
// where it is none.
func (c *Client) documentLimit(ctx context.Context, op string, doc document, resp *transport.Response, errs []docError) *transport.Failure {
	limited, secondary := githublimit.DocumentLimited(resp.Status, resp.Header, saidSecondary(errs))
	if !limited {
		return nil
	}
	c.countEnvelope(resp, errs)
	if counters := c.core.Counters(); counters.RateLimited != nil {
		counters.RateLimited(transport.ProductGitHub)
	}
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindRateLimited,
		"the "+doc.name+" document was rate-limited: "+errs[0].Message)
	fe.Secondary, fe.RetryAfter = secondary, transport.RetryAfter(resp.Header)
	return fe
}

// markSecondary sets Secondary on a throttle whose decoded envelope errors carry
// the secondary-limit message, which rides them rather than the member the
// transport's reading takes. Only a throttle fails with envelope errors before
// they are read.
func markSecondary(err error, decoded bool, errs []docError) {
	var fe *transport.Failure
	if decoded && saidSecondary(errs) && asForgeError(err, &fe) {
		fe.Secondary = true
	}
}

// saidSecondary reports whether an envelope error carries the secondary-limit
// message ([githublimit.SecondaryMessage]).
func saidSecondary(errs []docError) bool {
	return slices.ContainsFunc(errs, func(e docError) bool { return githublimit.SecondaryMessage(e.Message) })
}

// countEnvelope records one document's envelope errors by the discriminator this
// product sends, so a maintainer sees WHICH shape arrived rather than a count of
// failures. The discriminator is the instance's text, so it is quoted as resp's.
func (c *Client) countEnvelope(resp *transport.Response, errs []docError) {
	counters := c.core.Counters()
	if counters.EnvelopeError == nil {
		return
	}
	for _, e := range errs {
		kind := transport.Own("no-type")
		if e.Type != "" {
			kind = resp.Quote(e.Type)
		}
		counters.EnvelopeError(transport.ProductGitHub, kind)
	}
}

// encodeAfter turns this product's own opaque list cursor into the continuation call
// mints, which crosses the surface, and decodeAfter turns it back.
//
// The cursor is base64url without padding, because the raw cursor is base64 of an
// upstream token and its standard alphabet carries bytes [forgeapi.ValidateCursor]
// refuses. The call's digest rides beside it, because upstream accepts the position
// in any repository's or state's connection and would resume another walk there.
func encodeAfter(call transport.PageCall, cursor string) forgeapi.Cursor {
	if cursor == "" {
		return ""
	}
	return forgeapi.Cursor(call.MintPosition(documentPrefix, base64.RawURLEncoding.EncodeToString([]byte(cursor))))
}

// decodeAfter recovers the upstream cursor from a continuation call minted, refusing
// one this library did not mint and one another call minted.
//
// It also refuses the PAGE-NUMBERED form and a search's, which is a real case rather
// than a defensive one: this family mints all three encodings, so a caller holding one
// from a REST list or a cross-repository search can hand it to a repository's list
// document, and the message names the change.
func decodeAfter(call transport.PageCall, c forgeapi.Cursor) (string, error) {
	if c == "" {
		return "", nil
	}
	if err := forgeapi.ValidateCursor(c); err != nil {
		return "", err
	}
	if strings.HasPrefix(string(c), searchPrefix) {
		return "", transport.Local(forgeapi.CodeCursorInvalid,
			"continuation was minted by one of this family's cross-repository searches and this call reads a repository's list, so it names no position here")
	}
	if !strings.HasPrefix(string(c), documentPrefix) {
		return "", transport.Local(forgeapi.CodeCursorInvalid,
			"continuation was minted by one of this family's REST lists and this call reads a document, so it names no position here")
	}
	position, err := call.ResumePosition(transport.Cursor(c), documentPrefix, 1)
	if err != nil {
		return "", err
	}
	raw, err := base64.RawURLEncoding.DecodeString(position[0])
	if err != nil || len(raw) == 0 {
		return "", transport.Local(forgeapi.CodeCursorInvalid, "continuation is not one of this library's own")
	}
	return string(raw), nil
}

// nullableString is a cursor variable a document takes as null rather than as an
// empty string, because the empty string is a position upstream refuses and null is
// the first page.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
