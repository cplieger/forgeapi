package forgeapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubDocumentPrefix opens the continuation a LIST DOCUMENT mints, which is a different
// encoding from the page-numbered one the REST lists use: the document's own cursor
// is an opaque upstream string whose bytes are outside the class
// [ValidateCursor] admits, so it crosses the surface base64url encoded.
const githubDocumentPrefix = "g"

// githubDocData is the decoded `data` of one document, which reports what the endpoint
// charged for it off the budget object every document selects.
type githubDocData interface {
	Cost() int
}

// githubDocResult is what one document execution answered beside the decoded payload: the
// cost the endpoint charged, and whether data arrived BESIDE errors, which is the
// partial success the caller marks rather than truncating or failing.
type githubDocResult struct {
	// Answer is the answer the document came on.
	Answer *transport.Response
	// Errors are the envelope errors beside the data of a partial answer.
	Errors []githubwire.DocError
	Cost   int
	// RootFailed reports a non-NOT_FOUND error on the document's absence root:
	// the root's null is then that failure.
	RootFailed bool
	Partial    bool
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
func (c *githubClient) execute(ctx context.Context, op string, doc githubwire.Document, vars map[string]any, out githubDocData) (githubDocResult, error) {
	req := declare(c.core, doc.Name, &transport.Request{
		Op:     op,
		Method: http.MethodPost,
		Body: map[string]any{
			"operationName": doc.Name,
			"query":         doc.Text,
			"variables":     vars,
		},
		Document:    true,
		AbsoluteURL: c.documentURL,
	})
	resp, err := c.core.Do(ctx, req)
	c.noteResponse(resp)
	body := githubResponseBody(resp)
	var env githubwire.Envelope
	decodeErr := transport.Decode(&req.Row, body, &env)
	decoded := decodeErr == nil
	if err != nil && (!decoded || len(env.Errors) == 0 || transport.IsThrottled(err)) {
		githubMarkSecondary(err, decoded, env.Errors)
		return githubDocResult{}, err
	}
	if !decoded {
		return githubDocResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, decodeErr)
	}
	onlyNotFound, rootFailure := doc.AbsenceOf(env.Errors)
	if len(env.Errors) > 0 && !env.CarriesData() {
		ran := req.Exchange == transport.ExchangeWrite && len(env.Data) > 0
		return c.noData(ctx, op, doc, resp, noDataAnswer{errs: env.Errors, sendErr: err, onlyNotFound: onlyNotFound, ran: ran, rootFailed: rootFailure != nil})
	}
	if err := transport.Decode(&req.Row, env.Data, out); err != nil {
		return githubDocResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, err)
	}
	result := githubDocResult{Answer: resp, Cost: out.Cost(), Partial: len(env.Errors) > 0}
	if result.Cost > 0 {
		c.core.Price(result.Cost)
	}
	if result.Partial {
		c.countEnvelope(resp, env.Errors)
		result.Errors = env.Errors
	}
	result.RootFailed = rootFailure != nil
	return result, nil
}

// githubResponseBody is the bytes of a response that may have come back with a failure,
// because the envelope is read on that arm too.
func githubResponseBody(resp *transport.Response) []byte {
	if resp == nil {
		return nil
	}
	return resp.Body
}

// noDataAnswer is an envelope carrying errors and no data, with what its exchange
// answered.
type noDataAnswer struct {
	// sendErr is the failure the exchange answered with, nil where the instance
	// answered the request.
	sendErr error
	errs    []githubwire.DocError
	// ran marks a write whose envelope has a data entry, null included.
	ran          bool
	onlyNotFound bool
	rootFailed   bool
}

// noData is what an envelope carrying errors and no data answers, in the order the
// evidence outranks itself: a throttle, an absence, the refusal the instance's own
// status earned ([githubClient.refuseRequest]), then the document's own failure
// ([githubClient.refuseDocument]). A write's null data beside an error that is no
// limit and no refusal of the request says execution began, so that last arm leaves
// the write possibly done and answers partial
// (https://spec.graphql.org/October2021/#sec-Data).
func (c *githubClient) noData(ctx context.Context, op string, doc githubwire.Document, resp *transport.Response, a noDataAnswer) (githubDocResult, error) {
	if limited := c.documentLimit(ctx, op, doc, resp, a.errs); limited != nil {
		return githubDocResult{}, limited
	}
	if a.onlyNotFound {
		c.countEnvelope(resp, a.errs)
		return githubDocResult{Answer: resp}, nil
	}
	var refused *transport.Failure
	if githubAsForgeError(a.sendErr, &refused) {
		return githubDocResult{}, c.refuseRequest(ctx, op, doc, resp, a.errs, refused)
	}
	if a.ran {
		c.countEnvelope(resp, a.errs)
		return githubDocResult{Answer: resp, Errors: a.errs, Partial: true, RootFailed: a.rootFailed}, nil
	}
	return githubDocResult{}, c.refuseDocument(ctx, op, doc, resp, a.errs)
}

// refuseDocument is the refusal an envelope carrying errors and no data earns on an
// answer the instance did not refuse, which on this product is a 200, so the failure
// is the document's own.
// [githubClient.refuseRequest] is the refused request's.
//
// The kind is the upstream one and no code is minted, which is this library's own rule
// that an unmapped combination stays upstream and is never guessed: the shapes
// measured on this product are the document's own failure rather than a classifiable
// cause, and mapping on the message text is the guess this library refuses. The
// counter carries the envelope's own type where it sent one, so a shape this reading
// does not cover is visible as that rather than as a bare upstream failure. The
// envelope's message is the instance's text, which the message never carries.
func (c *githubClient) refuseDocument(ctx context.Context, op string, doc githubwire.Document, resp *transport.Response, errs []githubwire.DocError) *transport.Failure {
	c.countEnvelope(resp, errs)
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindUpstream,
		"the "+doc.Name+" document was refused")
}

// refuseRequest is the refusal an envelope carrying errors and no data earns where the
// instance refused the REQUEST, refused being the verdict its status earned. That
// verdict stands, with its kind, code and what it says the credential lacks. The document route is untouched, since a
// refusal of the request is not the document's failure: a 403 is the credential's
// answer or a throttle's, and a 5xx is the instance's, and the next call would answer
// the document.
func (c *githubClient) refuseRequest(ctx context.Context, op string, doc githubwire.Document, resp *transport.Response, errs []githubwire.DocError, refused *transport.Failure) *transport.Failure {
	c.countEnvelope(resp, errs)
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, refused.Code, refused.Kind,
		"the "+doc.Name+" document was refused: "+transport.RefusedText(refused.Kind))
	fe.Needs, fe.RetryAfter, fe.Secondary = refused.Needs, refused.RetryAfter, refused.Secondary
	return fe
}

// documentLimit is the rate limit an envelope carrying errors and no data is, read
// as [limits.DocumentLimited] reads its envelope errors, nil
// where it is none.
func (c *githubClient) documentLimit(ctx context.Context, op string, doc githubwire.Document, resp *transport.Response, errs []githubwire.DocError) *transport.Failure {
	limited, secondary := limits.DocumentLimited(resp.Status, resp.Header, githubwire.LimitErrors(errs))
	if !limited {
		return nil
	}
	c.countEnvelope(resp, errs)
	if counters := c.core.Counters(); counters.RateLimited != nil {
		counters.RateLimited(transport.ProductGitHub)
	}
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindRateLimited,
		"the "+doc.Name+" document was rate-limited")
	fe.Secondary, fe.RetryAfter = secondary, fe.Reading.RetryAfter
	return fe
}

// githubMarkSecondary sets Secondary on a throttle whose decoded envelope errors carry
// the secondary-limit message, which rides them rather than the member the
// transport's reading takes. Only a throttle fails with envelope errors before
// they are read.
func githubMarkSecondary(err error, decoded bool, errs []githubwire.DocError) {
	var fe *transport.Failure
	if decoded && githubwire.SaidSecondary(errs) && githubAsForgeError(err, &fe) {
		fe.Secondary = true
	}
}

// countEnvelope records one document's envelope errors by the discriminator this
// product sends, so a maintainer sees WHICH shape arrived rather than a count of
// failures, in an enumeration member's shape ([transport.Conn.Enumerated]).
func (c *githubClient) countEnvelope(resp *transport.Response, errs []githubwire.DocError) {
	counters := c.core.Counters()
	if counters.EnvelopeError == nil {
		return
	}
	for _, e := range errs {
		kind := transport.Own("no-type")
		if e.Type != "" {
			kind = c.core.Enumerated(resp, e.Type)
		}
		counters.EnvelopeError(transport.ProductGitHub, kind)
	}
}

// githubEncodeAfter turns this product's own opaque list cursor into the continuation call
// mints, which crosses the surface, and decodeAfter turns it back.
//
// The cursor is base64url without padding, because the raw cursor is base64 of an
// upstream token and its standard alphabet carries bytes [ValidateCursor]
// refuses. The call's digest rides beside it, because upstream accepts the position
// in any repository's or state's connection and would resume another walk there.
func githubEncodeAfter(call transport.PageCall, cursor string) Cursor {
	if cursor == "" {
		return ""
	}
	return Cursor(call.MintPosition(githubDocumentPrefix, base64.RawURLEncoding.EncodeToString([]byte(cursor))))
}

// githubDecodeAfter recovers the upstream cursor from a continuation call minted, refusing
// one this library did not mint and one another call minted.
//
// It also refuses the PAGE-NUMBERED form, which is a real case rather than a
// defensive one: this family mints both encodings, so a caller holding one from a
// REST list can hand it to a repository's list document, and the message names the
// change.
func githubDecodeAfter(call transport.PageCall, c Cursor) (string, error) {
	if c == "" {
		return "", nil
	}
	if err := ValidateCursor(c); err != nil {
		return "", err
	}
	if strings.HasPrefix(string(c), githubSearchPrefix) {
		return "", transport.Local(CodeCursorInvalid,
			"continuation was minted by one of this family's cross-repository searches and this call reads a repository's list, so it names no position here")
	}
	if !strings.HasPrefix(string(c), githubDocumentPrefix) {
		return "", transport.Local(CodeCursorInvalid,
			"continuation was minted by one of this family's REST lists and this call reads a document, so it names no position here")
	}
	position, err := call.ResumePosition(transport.Cursor(c), githubDocumentPrefix, 1)
	if err != nil {
		return "", err
	}
	raw, err := base64.RawURLEncoding.DecodeString(position[0])
	if err != nil || len(raw) == 0 {
		return "", transport.Local(CodeCursorInvalid, "continuation is not one of this library's own")
	}
	return string(raw), nil
}

// githubNullableString is a cursor variable a document takes as null rather than as an
// empty string, because the empty string is a position upstream refuses and null is
// the first page.
func githubNullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
