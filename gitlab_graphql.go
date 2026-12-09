package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// gitlabDocumentPrefix opens the continuation the LIST DOCUMENT mints, which is a
// different encoding from the page-numbered one the REST lists use: the document's
// own cursor is an opaque upstream string whose bytes are outside the class
// [ValidateCursor] admits, so it crosses the surface base64url encoded.
const gitlabDocumentPrefix = "g"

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
func (c *gitlabClient) execute(ctx context.Context, op string, doc gitlabwire.Document, vars map[string]any, out any) (gitlabDocResult, error) {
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
	resp, err := c.do(ctx, req)
	body := gitlabResponseBody(resp)
	var env gitlabwire.Envelope
	decodeErr := transport.Decode(&req.Row, body, &env)
	decoded := decodeErr == nil
	if err != nil && (!decoded || len(env.Errors) == 0 || transport.IsThrottled(err)) {
		return gitlabDocResult{}, err
	}
	if !decoded {
		return gitlabDocResult{}, c.core.FailDecode(ctx, op, transport.Document(http.MethodPost), resp, decodeErr)
	}
	if fe := c.deniedDocument(ctx, op, resp, env.Errors); fe != nil {
		return gitlabDocResult{}, fe
	}
	if len(env.Errors) > 0 && !env.CarriesData() {
		var refused *transport.Failure
		if gitlabAsForgeError(err, &refused) {
			return gitlabDocResult{}, c.refuseRequest(ctx, op, doc, resp, env.Errors, refused)
		}
		return gitlabDocResult{}, c.refuseDocument(ctx, op, doc, resp, env.Errors)
	}
	if err := transport.Decode(&req.Row, env.Data, out); err != nil {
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

// deniedDocument is GitLab's fine-grained denial where an envelope entry is
// one, with data beside it or without, and nil otherwise: the token lacks a
// permission, so the data beside it is not the whole answer.
func (c *gitlabClient) deniedDocument(ctx context.Context, op string, resp *transport.Response, errs []gitlabwire.DocError) *transport.Failure {
	for _, e := range errs {
		needs, ok := gitlabwire.Denied(e.Message)
		if !ok {
			continue
		}
		c.countEnvelope(resp, errs)
		fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, codes.ScopeInsufficient, codes.KindForbidden, e.Message)
		fe.Form = transport.FormGranular
		for _, need := range needs {
			fe.Needs = append(fe.Needs, resp.Quote(need))
		}
		c.rememberRefusal(fe)
		return fe
	}
	return nil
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
func (c *gitlabClient) refuseDocument(ctx context.Context, op string, doc gitlabwire.Document, resp *transport.Response, errs []gitlabwire.DocError) *transport.Failure {
	c.countEnvelope(resp, errs)
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindUpstream,
		"the "+doc.Name+" document was refused: "+errs[0].Message)
}

// refuseRequest is the refusal an envelope carrying errors and no data earns where the
// instance refused the REQUEST, refused being the verdict its status earned. That
// verdict stands, with its kind and code, and the envelope's own text rides the
// message. The document route is untouched, since a refusal of the request is not the
// document's failure and the next call would answer the document.
func (c *gitlabClient) refuseRequest(ctx context.Context, op string, doc gitlabwire.Document, resp *transport.Response, errs []gitlabwire.DocError, refused *transport.Failure) *transport.Failure {
	c.countEnvelope(resp, errs)
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, refused.Code, refused.Kind,
		"the "+doc.Name+" document was refused: "+errs[0].Message)
	fe.RetryAfter, fe.Secondary = refused.RetryAfter, refused.Secondary
	return fe
}

// countEnvelope records one document's envelope errors by the discriminator this
// product sends, so a maintainer sees WHICH shape arrived rather than a count of
// failures. The discriminator is the instance's text, so it is quoted as resp's.
func (c *gitlabClient) countEnvelope(resp *transport.Response, errs []gitlabwire.DocError) {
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
	if payload, ok := out.(interface{ Complexity() int }); ok {
		return payload.Complexity()
	}
	return 0
}
