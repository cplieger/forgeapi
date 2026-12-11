package creds

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

const (
	textForgejoRevoke  = "Forgejo deletes a token only under the account's password"
	textTokenUnmatched = "no single token of the account ends in this token's last eight characters"
	textTokenList      = "the account's token list did not decode"

	// giteaTokenPage is Gitea's largest page by default (MAX_RESPONSE_ITEMS),
	// and giteaTokenPages bounds the walk at 1,000 tokens.
	giteaTokenPage  = 50
	giteaTokenPages = 20
	giteaLastEight  = 8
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

// selfRevokeAnswer reads a token revoke's answer: an answered 401 is a token
// that no longer authenticates, which is the revoke's end.
func selfRevokeAnswer(resp *transport.Response, err error) error {
	if fe, ok := errors.AsType[*transport.Failure](err); ok {
		return link.ErrorOf(asSource(fe))
	}
	if err != nil || resp == nil || resp.Status == http.StatusUnauthorized {
		return err
	}
	return nil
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
	return selfRevokeAnswer(resp, err)
}

// giteaToken is one row of Gitea's token list.
type giteaToken struct {
	LastEight string `json:"token_last_eight"`
	ID        int64  `json:"id"`
}

// revokeGiteaToken ends a Gitea token by its id, which the account's token
// list names beside each token's last eight characters. Gitea serves the
// list and the delete under Basic credentials alone, and reads a token sent
// as the password (routers/api/v1/api.go and services/auth/basic.go at
// v1.27.3); Forgejo takes a password there, so a Forgejo token is refused
// once the account read names the product.
func revokeGiteaToken(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) error {
	login, err := giteaLogin(ctx, conn, rec, opts)
	if err != nil || login == "" {
		return err
	}
	core, err := tokenCore(conn, rec, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	ctx = transport.Call(ctx, revokeOp)
	id, err := giteaTokenID(ctx, core, login, rec)
	if err != nil || id == 0 {
		return err
	}
	path, err := transport.BuildPath(transport.Literal("/users/"), transport.Segment(login), transport.Literal("/tokens/"), transport.Segment(strconv.FormatInt(id, 10)))
	if err != nil {
		return pathError(err)
	}
	resp, err := core.Do(ctx, &transport.Request{
		Op: revokeOp, Method: http.MethodDelete, Built: path, Basic: login, Answers: []int{http.StatusUnauthorized, http.StatusNotFound},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	})
	return selfRevokeAnswer(resp, err)
}

// giteaLogin reads the token's account and the instance's product, and
// answers an empty login where the token no longer authenticates.
func giteaLogin(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) (string, error) {
	src, err := forgeapi.NewStaticSource(*conn, rec.Token, opts...)
	if err != nil {
		return "", err
	}
	open := *conn
	open.Credential = src
	cl, err := forgeapi.Open(ctx, open, opts...)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	account, err := cl.Whoami(ctx)
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Status == http.StatusUnauthorized {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if cl.Caps().Product == forgeapi.ProductForgejo {
		return "", link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textForgejoRevoke))
	}
	return account.Login, nil
}

// giteaTokenID walks the account's token list for the one row ending in
// rec's last eight characters, answering zero where the token no longer
// authenticates.
func giteaTokenID(ctx context.Context, core *transport.Conn, login string, rec *Record) (int64, error) {
	path, err := transport.BuildPath(transport.Literal("/users/"), transport.Segment(login), transport.Literal("/tokens"))
	if err != nil {
		return 0, pathError(err)
	}
	token := rec.Token.Reveal()
	if len(token) < giteaLastEight {
		return 0, link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textTokenUnmatched))
	}
	last := token[len(token)-giteaLastEight:]
	var id int64
	matches := 0
	for page := 1; page <= giteaTokenPages; page++ {
		rows, ended, err := giteaTokenRows(ctx, core, path, login, page)
		if err != nil || ended {
			return 0, err
		}
		for _, r := range rows {
			if r.LastEight == last {
				id, matches = r.ID, matches+1
			}
		}
		if len(rows) < giteaTokenPage {
			break
		}
	}
	if matches != 1 || id <= 0 {
		return 0, link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textTokenUnmatched))
	}
	return id, nil
}

// giteaTokenRows reads one page of the account's token list; ended is true
// where the token no longer authenticates.
func giteaTokenRows(ctx context.Context, core *transport.Conn, path transport.Path, login string, page int) (rows []giteaToken, ended bool, err error) {
	resp, err := core.Do(ctx, &transport.Request{
		Op: revokeOp, Method: http.MethodGet, Built: path, Basic: login, Page: page,
		Query:   url.Values{"page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(giteaTokenPage)}},
		Answers: []int{http.StatusUnauthorized}, Exchange: transport.ExchangeRead, Replay: transport.ReplayRead,
		NoRedirect: true, Unconditional: true,
	})
	if err = selfRevokeAnswer(resp, err); err != nil || resp == nil || resp.Status == http.StatusUnauthorized {
		return nil, err == nil, err
	}
	if transport.Decode(&transport.Row{}, resp.Body, &rows) != nil {
		return nil, false, link.ErrorOf(transport.Local(forgeapi.CodeValidation, textTokenList))
	}
	return rows, false, nil
}

// pathError is a path refusal as the library answers it.
func pathError(err error) error {
	if fe, ok := errors.AsType[*transport.Failure](err); ok {
		return link.ErrorOf(fe)
	}
	return err
}
