package creds

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

const (
	textForgejoRevoke = "Forgejo deletes a token only under the account's password"
	textGiteaRevoke   = "Gitea ends a token by its own credential from 1.27.0"

	// giteaSelfRevoke is the first Gitea release serving DELETE /token
	// (routers/api/v1/api.go at v1.27.0, absent at v1.26.1).
	giteaSelfRevoke = "1.27.0"
)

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

// tokenRouteAnswer reads the answer to a token arm's request: an answered 401
// is a token that no longer authenticates, which is the revoke's end.
func tokenRouteAnswer(resp *transport.Response, err error) error {
	if fe, ok := errors.AsType[*transport.Failure](err); ok {
		return link.ErrorOf(asSource(fe))
	}
	if err != nil || resp == nil || resp.Status == http.StatusUnauthorized {
		return err
	}
	return nil
}

// selfRevokeAnswer reads a token DELETE's answer as tokenRouteAnswer does, a
// lost one as [lostRevoke].
func selfRevokeAnswer(family forgeapi.Family, resp *transport.Response, err error) error {
	fe, _ := errors.AsType[*transport.Failure](err)
	if lost := lostRevoke(family, fe); lost != nil {
		return lost
	}
	return tokenRouteAnswer(resp, err)
}

// revokeGitLabToken ends a GitLab token by its self route, which every
// token may send ("Personal access tokens API", "Self-revoke").
func revokeGitLabToken(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) error {
	core, err := tokenCore(conn, rec, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	resp, err := core.Do(transport.Call(ctx, revokeOp), &transport.Request{
		Op: revokeOp, Method: http.MethodDelete, Path: "/personal_access_tokens/self", Answers: []int{http.StatusUnauthorized},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	})
	return selfRevokeAnswer(forgeapi.FamilyGitLab, resp, err)
}

// revokeGiteaToken ends a Gitea token by DELETE /token under its own bearer
// (routers/api/v1/token/token.go at v1.27.3). Forgejo serves no such route
// (v17.0.3), so the version read names it and an older Gitea before the token
// reaches the route, and refuses either unsent.
func revokeGiteaToken(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) error {
	core, err := tokenCore(conn, rec, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	ctx = transport.Call(ctx, revokeOp)
	var body giteawire.Version
	resp, err := core.Do(ctx, &transport.Request{
		Op: revokeOp, Method: http.MethodGet, Path: "/version", Into: &body, Answers: []int{http.StatusUnauthorized},
		Exchange: transport.ExchangeRead, Replay: transport.ReplayRead, NoRedirect: true, Unconditional: true,
	})
	if err != nil || resp == nil || resp.Status == http.StatusUnauthorized {
		return tokenRouteAnswer(resp, err)
	}
	switch {
	case strings.Contains(body.Version, giteawire.ForgejoMarker):
		return link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textForgejoRevoke))
	case !spec.VersionAtLeast(body.Version, giteaSelfRevoke):
		return link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textGiteaRevoke))
	}
	resp, err = core.Do(ctx, &transport.Request{
		Op: revokeOp, Method: http.MethodDelete, Path: "/token", Answers: []int{http.StatusUnauthorized},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	})
	return selfRevokeAnswer(forgeapi.FamilyGitea, resp, err)
}
