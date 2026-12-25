package forgeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (s seamConn) Document(ctx context.Context, variant, row string, req *transport.Request) (link.Envelope, error) {
	ctx = call(ctx, s.c.d.wire(), req.Op, variant)
	switch d := s.c.d.(type) {
	case *githubClient:
		return d.document(ctx, row, req)
	case *gitlabClient:
		return d.document(ctx, row, req)
	}
	return link.Envelope{}, localError(CodeRequestInvalid, "this family serves no GraphQL document")
}

func (s seamConn) DocumentFailure(ctx context.Context, req *transport.Request, env *link.Envelope) error {
	op := req.Op
	switch d := s.c.d.(type) {
	case *githubClient:
		errs := make([]githubwire.DocError, 0, len(env.Errors))
		for _, e := range env.Errors {
			errs = append(errs, githubwire.DocError{Message: e.Message, Type: e.Type})
		}
		doc := githubwire.Document{Name: op}
		if limited := d.documentLimit(ctx, op, doc, env.Resp, errs); limited != nil {
			return limited
		}
		if env.Errors[0].Type == githubwire.ForbiddenType {
			d.countEnvelope(env.Resp, errs)
			return d.core.Fail(ctx, op, transport.Document(http.MethodPost), env.Resp, "", codes.KindForbidden, "the "+op+" document was refused to the credential")
		}
		d.countEnvelope(env.Resp, errs)
		return d.core.Fail(ctx, op, transport.Document(http.MethodPost), env.Resp, "", codes.KindUpstream,
			"the "+op+" document was refused: "+env.Resp.Quote(env.Errors[0].Message).String())
	case *gitlabClient:
		return d.documentFailure(ctx, op, env)
	}
	return localError(CodeRequestInvalid, "this family serves no GraphQL document")
}

// documentFailure is the failure of a seam document's envelope that the
// envelope rule did not answer: the fine-grained denial first, then a
// schema refusal, else the document's own upstream failure.
func (c *gitlabClient) documentFailure(ctx context.Context, op string, env *link.Envelope) error {
	errs := make([]gitlabwire.DocError, 0, len(env.Errors))
	for _, e := range env.Errors {
		ge := gitlabwire.DocError{Message: e.Message}
		ge.Extensions.Code = e.Type
		errs = append(errs, ge)
	}
	if denied := c.deniedDocument(ctx, op, env.Resp, errs); denied != nil {
		return denied
	}
	c.countEnvelope(env.Resp, errs)
	if len(env.Data) == 0 || string(env.Data) == "null" {
		if fe := c.schemaRefused(ctx, op, op, env.Resp, errs); fe != nil {
			return fe
		}
	}
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), env.Resp, "", codes.KindUpstream,
		"the "+op+" document was refused: "+env.Resp.Quote(env.Errors[0].Message).String())
}

func (s seamConn) MovedRepo(name string, id int64) any {
	if _, ok := s.c.d.(*gitlabClient); ok {
		return &Repository{Ref: gitlabRepoRef(name), ForgeID: id}
	}
	return &Repository{Ref: githubRepoRef(name), ForgeID: id}
}

func (seamConn) MovedError(fe *transport.Failure, to any) error {
	home, _ := to.(*Repository)
	return errorOf(fe, home)
}

// docPath is an envelope error's path as names and indices joined by ".".
func docPath(raw json.RawMessage) string {
	var parts []any
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch v := p.(type) {
		case string:
			out = append(out, v)
		case float64:
			out = append(out, strconv.Itoa(int(v)))
		}
	}
	return strings.Join(out, ".")
}

// document sends one seam document and answers its envelope, the points
// its rate-limit block states charged.
func (c *githubClient) document(ctx context.Context, row string, req *transport.Request) (link.Envelope, error) {
	req.AbsoluteURL = c.documentURL
	req = declare(c.core, row, req)
	resp, err := c.core.Do(ctx, req)
	c.noteResponse(resp)
	var env githubwire.Envelope
	decodeErr := transport.Decode(&transport.Row{}, githubResponseBody(resp), &env)
	if err != nil && (decodeErr != nil || len(env.Errors) == 0 || transport.IsThrottled(err)) {
		githubMarkSecondary(err, decodeErr == nil, env.Errors)
		return link.Envelope{}, err
	}
	if decodeErr != nil {
		return link.Envelope{}, c.core.FailDecode(ctx, req.Op, transport.Document(http.MethodPost), resp, decodeErr)
	}
	if env.CarriesData() {
		var cost struct {
			RateLimit *githubwire.DocRateLimit `json:"rateLimit"`
		}
		if json.Unmarshal(env.Data, &cost) == nil && cost.RateLimit != nil && cost.RateLimit.Cost > 0 {
			c.core.Price(cost.RateLimit.Cost)
		}
	}
	var refused *transport.Failure
	if len(env.Errors) > 0 && len(env.Data) == 0 && githubAsForgeError(err, &refused) {
		return link.Envelope{}, c.refuseRequest(ctx, req.Op, githubwire.Document{Name: req.Op}, resp, env.Errors, refused)
	}
	errs := make([]link.DocError, 0, len(env.Errors))
	for _, e := range env.Errors {
		errs = append(errs, link.DocError{Message: e.Message, Type: e.Type, Path: docPath(e.Path)})
	}
	return link.Envelope{Resp: resp, Data: env.Data, Errors: errs}, nil
}

// document sends one seam document and answers its envelope.
func (c *gitlabClient) document(ctx context.Context, row string, req *transport.Request) (link.Envelope, error) {
	req.AbsoluteURL = c.documentURL
	req = declare(c.core, row, req)
	resp, err := c.do(ctx, req)
	// The envelope holds the data raw; the seam decodes it into the
	// extension's type under the row's drop list.
	var env gitlabwire.Envelope
	decodeErr := transport.Decode(&transport.Row{}, gitlabResponseBody(resp), &env)
	if err != nil && (decodeErr != nil || len(env.Errors) == 0 || transport.IsThrottled(err)) {
		return link.Envelope{}, err
	}
	if decodeErr != nil {
		return link.Envelope{}, c.core.FailDecode(ctx, req.Op, transport.Document(http.MethodPost), resp, decodeErr)
	}
	if denied := c.deniedDocument(ctx, req.Op, resp, env.Errors); denied != nil {
		// GitLab checks a fine-grained grant before a mutation's resolver
		// runs (app/graphql/mutations/base_mutation.rb:65-69 at v19.6.3-ee).
		denied.Unacted = true
		return link.Envelope{}, denied
	}
	var refused *transport.Failure
	if len(env.Errors) > 0 && len(env.Data) == 0 && gitlabAsForgeError(err, &refused) {
		return link.Envelope{}, c.refuseRequest(ctx, req.Op, gitlabwire.Document{Name: req.Op}, resp, env.Errors, refused)
	}
	errs := make([]link.DocError, 0, len(env.Errors))
	for _, e := range env.Errors {
		errs = append(errs, link.DocError{Message: e.Message, Type: e.Extensions.Code, Path: docPath(e.Path)})
	}
	return link.Envelope{Resp: resp, Data: env.Data, Errors: errs}, nil
}
