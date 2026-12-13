package seam

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Async is what one GitHub merge-async request asks, which the answer is
// read against.
type Async struct {
	// Head is the request's sha.
	Head string
	// Method is its merge_method, empty where it sends none.
	Method string
	// Action is its merge_action.
	Action string
	// RepoForgeID and PR are what a ticket from its answer is bound to.
	RepoForgeID int64
	PR          int
}

// MergeAsync sends call's row of op, a GitHub merge-async write, as
// [Conn.Write] sends a write, and answers it as [forgeapi.Client.MergePR]
// answers its own: a 409 naming a pending request with sent's head,
// action and method adopted, one with others refused
// [forgeapi.CodeMergePending], and an answer that may follow an executed
// write the unknown outcome.
func (x *Conn) MergeAsync(ctx context.Context, op Op, call *Call, sent Async) (forgeapi.MergeOutcome, error) {
	ctx, variant, row, req, err := x.prepare(ctx, op, call, &githubwire.AsyncResult{}, writes)
	if err != nil {
		return forgeapi.MergeOutcome{}, err
	}
	out, err := x.base.MergeAsync(ctx, variant, row.Name, req, &link.AsyncSent{
		Head: sent.Head, Method: sent.Method, Action: sent.Action, ForgeID: sent.RepoForgeID, PR: sent.PR,
	})
	if err != nil {
		return forgeapi.MergeOutcome{}, errorOf(err)
	}
	o, _ := out.(forgeapi.MergeOutcome)
	return o, nil
}

// Ticket is merge ticket t's handle and the repository id it is bound to,
// where this connection minted it for pull request pr; any other ticket,
// and every ticket on a connection that runs no merge in the background,
// is refused [forgeapi.CodeCursorInvalid] with nothing sent.
func (x *Conn) Ticket(pr int, t forgeapi.MergeTicket) (handle string, repoForgeID int64, err error) {
	tk, err := x.base.Ticket(pr, string(t))
	if err != nil {
		return "", 0, errorOf(err)
	}
	return tk.UUID, tk.ForgeID, nil
}

// MergeResult sends call's row of op, GitHub's result read of ticket t
// for pull request pr, and answers it as [forgeapi.Client.MergeResult]
// answers its own, follow reading the pull request's state where the
// answer rests on it: an enqueued result, and a 404 with the ticket's age.
func (x *Conn) MergeResult(ctx context.Context, op Op, call *Call, pr int, t forgeapi.MergeTicket, follow func(context.Context) (forgeapi.PRState, error)) (forgeapi.MergeOutcome, error) {
	ctx, variant, row, req, err := x.prepare(ctx, op, call, &githubwire.AsyncResult{}, reads)
	if err != nil {
		return forgeapi.MergeOutcome{}, err
	}
	out, err := x.base.MergeResult(ctx, variant, row.Name, req, pr, string(t), func(ctx context.Context) (any, error) {
		return follow(ctx)
	})
	if err != nil {
		return forgeapi.MergeOutcome{}, errorOf(err)
	}
	o, _ := out.(forgeapi.MergeOutcome)
	return o, nil
}

// Decline is the local refusal of an input with code, a root Code*
// constant, before any request: words as its message and, as every local
// refusal, no operation.
func Decline(code string, words Words) error {
	fe := transport.Local(code, "")
	fe.Message = words.q
	return link.ErrorOf(fe)
}

// FreshAtLeast reports whether the instance's version, read now as op's
// own first request, is floor or later, for a write whose request the
// version chooses. gitlab.com, which runs GitLab's newest release, sends no
// read and is; a refused or failed read is answered, and held, with
// nothing else sent. Only a GitLab client serves it.
func (x *Conn) FreshAtLeast(ctx context.Context, op Op, floor string) (bool, error) {
	e, _, ok := x.served(op)
	if !ok {
		return false, x.Require(ctx, op)
	}
	version, err := x.base.FreshVersion(ctx, e.Variants[0].Name)
	if err != nil {
		return false, errorOf(err)
	}
	return version == "" || spec.VersionAtLeast(version, floor), nil
}

// Moved is the refusal of an answer that named the repository addressed by
// its forge id id under another path, or another id at the address:
// [forgeapi.KindMoved] with [forgeapi.CodeRepoRefStale], words as its
// message, and the repository at path, where path is not empty, as its new
// home.
func (x *Conn) Moved(a Answer, words Words, path string, id int64) error {
	fe := a.refuse(codes.RepoRefStale, words.q)
	fe.Kind, fe.Retryable, fe.Moved = codes.KindMoved, false, &transport.Move{ForgeID: id}
	var to any
	if path != "" {
		to = x.base.MovedRepo(path, id)
	}
	return x.base.MovedError(fe, to)
}

// Move is a list page's move: its answer named the repository of forge id
// id at path.
func (x *Conn) Move(path string, id int64) *forgeapi.Move {
	to, _ := x.base.MovedRepo(path, id).(*forgeapi.Repository)
	return &forgeapi.Move{ForgeID: id, To: to}
}

// Changed is the refusal of a walk that met a list changing under it:
// [forgeapi.CodeListChanged], [forgeapi.KindConflict] and Retryable, words as
// its message, with the answer's status and figures.
func (a Answer) Changed(words Words) *forgeapi.Error {
	fe := a.refuse(codes.ListChanged, words.q)
	fe.Kind, fe.Retryable = codes.KindConflict, true
	e, _ := link.ErrorOf(fe).(*forgeapi.Error)
	return e
}
