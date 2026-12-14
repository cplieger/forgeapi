package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (s seamConn) MergeAsync(ctx context.Context, variant, row string, req *transport.Request, sent *link.AsyncSent) (any, error) {
	gh := s.github()
	return gh.asyncExchange(call(ctx, gh.core, req.Op, variant), req.Op, row, req, &githubAsyncSent{
		head: sent.Head, method: sent.Method, action: sent.Action,
		bound: githubBinding{forgeID: sent.ForgeID, pr: PRRef{Number: sent.PR}},
	})
}

func (s seamConn) Ticket(pr int, t string) (link.Ticket, error) {
	gh := s.github()
	if !gh.dotcom {
		return link.Ticket{}, localError(CodeCursorInvalid, "only github.com runs a merge in the background, so this connection mints no ticket")
	}
	tk, err := gh.readTicket(PRRef{Number: pr}, MergeTicket(t))
	if err != nil {
		return link.Ticket{}, err
	}
	return link.Ticket{UUID: tk.uuid, ForgeID: tk.bound.forgeID}, nil
}

func (s seamConn) MergeResult(ctx context.Context, variant, row string, req *transport.Request, pr int, t string, follow func(context.Context) (any, error)) (any, error) {
	gh := s.github()
	tk, err := gh.readTicket(PRRef{Number: pr}, MergeTicket(t))
	if err != nil {
		return MergeOutcome{}, err
	}
	return gh.resultExchange(call(ctx, gh.core, req.Op, variant), req.Op, row, req, &tk, MergeTicket(t), func(ctx context.Context) (PRState, error) {
		state, err := follow(ctx)
		st, _ := state.(PRState)
		return st, err
	})
}
