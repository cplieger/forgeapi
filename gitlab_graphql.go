package forgeapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabDocumentPrefix opens the continuation the LIST DOCUMENT mints, which is a
// different encoding from the page-numbered one the REST lists use: the document's
// own cursor is an opaque upstream string whose bytes are outside the class
// [ValidateCursor] admits, so it crosses the surface base64url encoded.
const gitlabDocumentPrefix = "g"

// gitlabDocResult is what one document execution answered beside the decoded payload: the
// complexity the endpoint charged, the answer it came on, and whether data arrived
// BESIDE errors, which is the partial success the caller marks rather than truncating
// or failing.
type gitlabDocResult struct {
	Answer  *transport.Response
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
	if !env.CarriesData() {
		return gitlabDocResult{}, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), resp, errDocumentNoData)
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
		kept := c.core.Needed(resp, needs)
		fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, codes.ScopeInsufficient, codes.KindForbidden, transport.ScopeText(kept))
		fe.Form, fe.Needs = transport.FormGranular, kept
		c.rememberRefusal(fe)
		return fe
	}
	return nil
}

// refuseDocument is the refusal an envelope carrying errors and no data earns on an
// answer the instance did not refuse, so the failure is the document's own.
// [gitlabClient.refuseRequest] is the refused request's. A schema refusal is
// [CodeSchemaRefused]; every other shape, such as a complexity refusal with a
// message and no extensions, stays upstream with no code, since mapping on
// the message text is a guess. The counter carries the extensions code where
// the instance sent one, and an upstream failure's message never carries the
// instance's text.
func (c *gitlabClient) refuseDocument(ctx context.Context, op string, doc gitlabwire.Document, resp *transport.Response, errs []gitlabwire.DocError) *transport.Failure {
	c.countEnvelope(resp, errs)
	if fe := c.schemaRefused(ctx, op, doc.Name, resp, errs); fe != nil {
		return fe
	}
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, "", codes.KindUpstream,
		"the "+doc.Name+" document was refused")
}

// schemaRefused is [CodeSchemaRefused] for an answer with no data whose
// every entry carries one of [gitlabwire.SchemaCodes], its evidence the
// entries' messages; nil for any other answer.
func (c *gitlabClient) schemaRefused(ctx context.Context, op, name string, resp *transport.Response, errs []gitlabwire.DocError) *transport.Failure {
	said := make([]string, 0, len(errs))
	for _, e := range errs {
		if !slices.Contains(gitlabwire.SchemaCodes, e.Extensions.Code) {
			return nil
		}
		said = append(said, e.Message)
	}
	if len(said) == 0 {
		return nil
	}
	detail := resp.Quote(strings.Join(said, "; "))
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, codes.SchemaRefused, codes.KindUnsupported,
		"the "+name+" document names what this instance's schema lacks: "+detail.String())
	fe.Evidence = transport.Evidence{Source: string(EvidenceResponseBody), Detail: detail}
	return fe
}

// refuseRequest is the refusal an envelope carrying errors and no data earns where the
// instance refused the REQUEST, refused being the verdict its status earned. That
// verdict stands, with its kind and code. The document route is untouched, since a refusal of the request is not the
// document's failure and the next call would answer the document.
func (c *gitlabClient) refuseRequest(ctx context.Context, op string, doc gitlabwire.Document, resp *transport.Response, errs []gitlabwire.DocError, refused *transport.Failure) *transport.Failure {
	c.countEnvelope(resp, errs)
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, refused.Code, refused.Kind,
		"the "+doc.Name+" document was refused: "+transport.RefusedText(refused.Kind))
	fe.RetryAfter, fe.Secondary = refused.RetryAfter, refused.Secondary
	return fe
}

// countEnvelope records one document's envelope errors by the discriminator this
// product sends, so a maintainer sees WHICH shape arrived rather than a count of
// failures, in an enumeration member's shape ([transport.Conn.Enumerated]).
func (c *gitlabClient) countEnvelope(resp *transport.Response, errs []gitlabwire.DocError) {
	counters := c.core.Counters()
	if counters.EnvelopeError == nil {
		return
	}
	for _, e := range errs {
		kind := transport.Own("no-extensions")
		if e.Extensions.Code != "" {
			kind = c.core.Enumerated(resp, e.Extensions.Code)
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
