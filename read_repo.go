package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// RepoSelector names the repository [Client.ReadRepo] reads: by its
// reference ([ByRef]) or by its forge id ([ByForgeID]). The zero selector is
// a reference naming nothing, refused before anything is sent.
type RepoSelector struct {
	ref     RepoRef
	forgeID int64
	byID    bool
}

// ByRef selects the repository repo addresses. A repository that moved is
// served from its new home under its new reference.
func ByRef(repo RepoRef) RepoSelector { return RepoSelector{ref: repo} }

// ByForgeID selects the repository whose [Repository.ForgeID] is id, which
// re-finds it after a rename or a transfer. An id below 1 is refused with
// [CodeRequestInvalid] before anything is sent.
func ByForgeID(id int64) RepoSelector { return RepoSelector{forgeID: id, byID: true} }

// variant is the ReadRepo variant s selects.
func (s RepoSelector) variant() string {
	if s.byID {
		return "ReadRepo:id"
	}
	return "ReadRepo:path"
}

// checkedRepo refuses an answer naming another repository than sel: a
// non-positive id, or by id another id. It runs on the final answer after any
// followed redirect and before anything more is read from the record, so a
// consumer re-finding A by its forge id never takes B's name or owner as A's.
func checkedRepo(ctx context.Context, conn *transport.Conn, op string, resp *transport.Response, sel RepoSelector, id int64) error {
	if id > 0 && (!sel.byID || id == sel.forgeID) {
		return nil
	}
	return conn.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
		"the repository record names another repository than the selector")
}
