package forgeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// gitlabDocumentPath is this product's GraphQL endpoint, which sits beside the versioned
// REST root rather than under it, so it is derived from the WEB base as the one
// other absolute read this library makes is.
const gitlabDocumentPath = "/api/graphql"

// gitlabDocumentPrefix opens the continuation the LIST DOCUMENT mints, which is a
// different encoding from the page-numbered one the REST lists use: the document's
// own cursor is an opaque upstream string whose bytes are outside the class
// [ValidateCursor] admits, so it crosses the surface base64url encoded.
const gitlabDocumentPrefix = "g"

// gitlabVarFullPath is the variable every document addresses its project or namespace by.
const gitlabVarFullPath = "fullPath"

// gitlabDocument is one named GraphQL document this family ships: its operation name, its
// text and the variables its callers fill.
//
// The two pull-request documents are separate because their field sets differ at the
// collection they select: a read must not pay a list's cost and a list must not pay
// a read's. A document is not an operation, and the operations that reach each are
// named in its own doc comment below.
type gitlabDocument struct {
	name string
	text string
}

// gitlabOwnerLookup resolves an owner named by digits alone, which every namespace route of
// this product reads as a numeric id (lib/api/helpers.rb find_group,
// app/finders/user_finder.rb), to the ids those routes take. Its callers are the
// owner-scoped lists. Groups and users share one namespace of paths, so at most one
// member answers. It is sent on a connection whose other documents are refused too,
// because no REST route resolves such a name.
var gitlabOwnerLookup = gitlabDocument{
	name: "OwnerLookup",
	text: `query OwnerLookup($fullPath: ID!, $username: String!) {
  group(fullPath: $fullPath) { id }
  user(username: $username) { id }
  queryComplexity { score limit }
}
`,
}

// gitlabEnvelope is the GraphQL response envelope, decoded whenever the body is JSON
// whatever the status: an unknown field, an unresolvable selection and a complexity
// refusal all arrive at HTTP 200, so the status alone classifies none of them.
type gitlabEnvelope struct {
	Data   json.RawMessage  `json:"data"`
	Errors []gitlabDocError `json:"errors"`
}

// carriesData reports whether this envelope answered a payload beside its errors,
// which is what separates a partial success from a refusal.
//
// The two ways an envelope declines to answer are not the same bytes. An OMITTED data
// member leaves the raw message empty; a data member spelled JSON null holds the four
// bytes of that literal, so a length test alone reads the second as a payload and
// reports a refusal as partial data, handing the caller a zero value with a marker
// instead of the error the instance sent.
func (e *gitlabEnvelope) carriesData() bool {
	return len(e.Data) > 0 && string(e.Data) != "null"
}

// gitlabDocError is one envelope error. Its extensions carry this product's own
// discriminator where it sends one, which is what the counter records.
type gitlabDocError struct {
	Message    string `json:"message"`
	Extensions struct {
		Code string `json:"code"`
	} `json:"extensions"`
}

// gitlabDocResult is what one document execution answered beside the decoded payload: the
// complexity the endpoint charged, the answer it came on, and whether data arrived
// BESIDE errors, which is the partial success the caller marks rather than truncating
// or failing. Refusal is the first envelope error's message, quoted, on that answer.
type gitlabDocResult struct {
	Answer  *transport.Response
	Refusal string
	Cost    int
	Partial bool
}

// execute sends one document and decodes its data into out.
//
// What it does with the two channels is the classification rule this product needs,
// and neither alone is sufficient. The envelope is decoded whatever the status; a
// non-2xx whose body carries no envelope is mapped from the status alone, which is
// the query-timeout case; the real status is carried always; and data present beside
// errors yields the data plus the partial marker rather than a silent truncation or
// a hard failure.
func (c *gitlabClient) execute(ctx context.Context, op string, doc gitlabDocument, vars map[string]any, out any) (gitlabDocResult, error) {
	target := strings.TrimSuffix(c.core.WebBase().String(), "/") + gitlabDocumentPath
	resp, err := c.do(ctx, &transport.Request{
		Op:     op,
		Method: http.MethodPost,
		Body: map[string]any{
			"operationName": doc.name,
			"query":         doc.text,
			"variables":     vars,
		},
		Document:    true,
		Exchange:    transport.ExchangeRead,
		Replay:      transport.ReplayRead,
		AbsoluteURL: target,
	})
	body := gitlabResponseBody(resp)
	var env gitlabEnvelope
	decodeErr := transport.Decode(body, &env)
	decoded := decodeErr == nil
	if err != nil && (!decoded || len(env.Errors) == 0 || transport.IsThrottled(err)) {
		return gitlabDocResult{}, err
	}
	if !decoded {
		return gitlabDocResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, decodeErr)
	}
	if len(env.Errors) > 0 && !env.carriesData() {
		var refused *transport.Failure
		if gitlabAsForgeError(err, &refused) {
			return gitlabDocResult{}, c.refuseRequest(ctx, op, doc, resp, env.Errors, refused)
		}
		return gitlabDocResult{}, c.refuseDocument(ctx, op, doc, resp, env.Errors)
	}
	if err := transport.Decode(env.Data, out); err != nil {
		return gitlabDocResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, err)
	}
	result := gitlabDocResult{Answer: resp, Cost: gitlabComplexityOf(out), Partial: len(env.Errors) > 0}
	if result.Cost > 0 {
		c.core.Price(result.Cost)
	}
	if result.Partial {
		c.countEnvelope(resp, env.Errors)
		result.Refusal = resp.Quote(env.Errors[0].Message).String()
	}
	return result, nil
}

// gitlabResponseBody is the bytes of a response that may have come back with a failure,
// because the envelope is read on that arm too.
func gitlabResponseBody(resp *transport.Response) []byte {
	if resp == nil {
		return nil
	}
	return resp.Body
}

// refuseDocument is the refusal an envelope carrying errors and no data earns on an
// answer the instance did not refuse, so the failure is the document's own.
// [gitlabClient.refuseRequest] is the refused request's.
//
// Every shape measured on this product is the DOCUMENT's own failure rather than a
// classifiable cause: an unknown field answers 200 with an extensions code of
// undefinedField, and a complexity refusal answers 200 with a message and no
// extensions at all. So the kind is the upstream one and no code is minted, which is
// the section's own rule that an unmapped combination stays upstream and is never
// guessed; mapping on the message text is the guess this library refuses. The
// counter carries the extensions code where the product sent one, so a shape this
// reading does not cover is visible as that rather than as a bare upstream failure.
// The envelope's message is the instance's text, so it is quoted as the response's.
func (c *gitlabClient) refuseDocument(ctx context.Context, op string, doc gitlabDocument, resp *transport.Response, errs []gitlabDocError) *transport.Failure {
	c.countEnvelope(resp, errs)
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindUpstream,
		"the "+doc.name+" document was refused: "+errs[0].Message)
}

// refuseRequest is the refusal an envelope carrying errors and no data earns where the
// instance refused the REQUEST, refused being the verdict its status earned. That
// verdict stands, with its kind and code, and the envelope's own text rides the
// message. The document route is untouched, since a refusal of the request is not the
// document's failure and the next call would answer the document.
func (c *gitlabClient) refuseRequest(ctx context.Context, op string, doc gitlabDocument, resp *transport.Response, errs []gitlabDocError, refused *transport.Failure) *transport.Failure {
	c.countEnvelope(resp, errs)
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, refused.Code, refused.Kind,
		"the "+doc.name+" document was refused: "+errs[0].Message)
	fe.RetryAfter, fe.Secondary = refused.RetryAfter, refused.Secondary
	return fe
}

// countEnvelope records one document's envelope errors by the discriminator this
// product sends, so a maintainer sees WHICH shape arrived rather than a count of
// failures. The discriminator is the instance's text, so it is quoted as resp's.
func (c *gitlabClient) countEnvelope(resp *transport.Response, errs []gitlabDocError) {
	counters := c.core.Counters()
	if counters.EnvelopeError == nil {
		return
	}
	for _, e := range errs {
		kind := transport.Own("no-extensions")
		if e.Extensions.Code != "" {
			kind = resp.Quote(e.Extensions.Code)
		}
		counters.EnvelopeError(transport.ProductGitLab, kind)
	}
}

// gitlabComplexityOf is the cost the endpoint charged for the document just executed,
// read off the payload that carries it, zero where the payload carries none.
func gitlabComplexityOf(out any) int {
	if payload, ok := out.(interface{ complexity() int }); ok {
		return payload.complexity()
	}
	return 0
}
