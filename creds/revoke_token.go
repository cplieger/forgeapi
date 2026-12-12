package creds

import (
	"context"
	"errors"
	"net/http"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// textGiteaRevoke answers a Gitea-family instance with no DELETE /token, which
// is Forgejo (v17.0.3) or Gitea before 1.27.0 (routers/api/v1/api.go there).
const textGiteaRevoke = "Forgejo and Gitea before 1.27.0 serve no route a token ends itself by"

// tokenCore opens a transport over conn carrying rec's token, after
// refusing a record saved for another destination.
func tokenCore(conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) (*transport.Conn, error) {
	if rec.Token.IsZero() {
		return nil, ErrRecordInvalid
	}
	d, err := forgeapi.DestinationOf(*conn, opts...)
	if err != nil {
		return nil, err
	}
	if err := savedFor(conn, rec, d, opts); err != nil {
		return nil, err
	}
	return link.Core(*conn, opts, revokeCredential{token: rec.Token}, link.CoreAPI)
}

// selfRevokeAnswer reads a token DELETE's failure, a lost answer as
// [lostRevoke]; every answer it reaches, a 401 included, ends the token.
func selfRevokeAnswer(family forgeapi.Family, err error) error {
	fe, ok := errors.AsType[*transport.Failure](err)
	if lost := lostRevoke(family, fe); lost != nil {
		return lost
	}
	if ok {
		return link.ErrorOf(asSource(fe))
	}
	return err
}

// revokeGitLabToken ends a GitLab token by its self route, which every
// token may send ("Personal access tokens API", "Self-revoke").
func revokeGitLabToken(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) error {
	core, err := tokenCore(conn, rec, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	_, err = core.Do(transport.Call(ctx, revokeOp), &transport.Request{
		Op: revokeOp, Method: http.MethodDelete, Path: "/personal_access_tokens/self", Answers: []int{http.StatusUnauthorized},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	})
	return selfRevokeAnswer(forgeapi.FamilyGitLab, err)
}

// revokeGiteaToken ends a Gitea token by DELETE /token under its own bearer
// (routers/api/v1/token/token.go at v1.27.3); an instance without the route
// answers 404 or 405, which is [textGiteaRevoke].
func revokeGiteaToken(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) error {
	core, err := tokenCore(conn, rec, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	resp, err := core.Do(transport.Call(ctx, revokeOp), &transport.Request{
		Op: revokeOp, Method: http.MethodDelete, Path: "/token",
		Answers:  []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusMethodNotAllowed},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	})
	if err == nil && resp != nil && (resp.Status == http.StatusNotFound || resp.Status == http.StatusMethodNotAllowed) {
		h, _ := answerOf(limits.ProductGitea, resp, nil)
		return grantFailure(revokeOp, forgeapi.FamilyGitea, forgeapi.CodeGrantUnsupported, codes.KindUnsupported, h, textGiteaRevoke, 0, false)
	}
	return selfRevokeAnswer(forgeapi.FamilyGitea, err)
}
