package creds

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

const (
	revokeOp   = "RevokeRecord"
	revokePath = "/oauth/revoke"
	formToken  = "token"

	textRevokeUnsupported = "only a GitLab device sign-in's credential or a static GitLab or Gitea token can end itself"
	textRevokePlaintext   = "a revoke is sent over https only"
	textOtherDestination  = "the record was saved for another destination"
	textRevokeLost        = "the revoke's answer was lost; revoking again is safe"
	textRevokeRefused     = "the issuer refused the revoke"
)

// RevokeRecord ends rec's credential at its forge: a GitLab device sign-in's
// grant, or a static GitLab or Gitea (1.27.0 on) token. An incomplete record
// answers [ErrRecordInvalid], one saved for another destination than conn's
// [forgeapi.CodeConnectionInvalid], and any other record, such as GitHub's,
// [forgeapi.CodeGrantUnsupported], each sent nowhere; Forgejo and an older Gitea
// answer that code to the revoke. A credential that no longer authenticates
// answers nil, a lost answer is retryable, and a sent request's failure has
// Source true and the forge's status and figures. Removing rec is the caller's.
func RevokeRecord(ctx context.Context, conn forgeapi.Connection, rec Record, opts ...forgeapi.Option) error { //nolint:gocritic // hugeParam: the published signature takes both by value
	var revoke func(context.Context, *forgeapi.Connection, *Record, []forgeapi.Option) error
	switch {
	case rec.Family == forgeapi.FamilyGitLab && rec.Kind == forgeapi.CredKindRotatingOAuth:
		revoke = revokeGrant
	case rec.Family == forgeapi.FamilyGitLab && rec.Kind == forgeapi.CredKindStatic:
		revoke = revokeGitLabToken
	case rec.Family == forgeapi.FamilyGitea && rec.Kind == forgeapi.CredKindStatic:
		revoke = revokeGiteaToken
	default:
		return link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textRevokeUnsupported))
	}
	switch conn.Family {
	case forgeapi.FamilyUnknown:
		conn.Family = rec.Family
	case rec.Family:
	default:
		return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, textOtherFamily))
	}
	return revoke(ctx, &conn, &rec, opts)
}

// savedFor refuses rec where it was saved for another destination than conn
// under opts.
func savedFor(conn *forgeapi.Connection, rec *Record, d forgeapi.Destination, opts []forgeapi.Option) error {
	atRest, err := DigestDestination(*conn, opts...)
	if err != nil {
		return err
	}
	if rec.WebBaseURL != d.Web() || rec.Destination != atRest {
		return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, textOtherDestination))
	}
	return nil
}

// revokeGrant ends a GitLab device sign-in's grant at its issuer, over
// https alone, since the form carries the refresh token.
func revokeGrant(ctx context.Context, conn *forgeapi.Connection, rec *Record, opts []forgeapi.Option) error {
	if rec.RefreshToken.IsZero() || rec.ClientID == "" {
		return ErrRecordInvalid
	}
	core, d, err := formCore(conn, opts, textRevokePlaintext)
	if err != nil {
		return err
	}
	defer core.Close()
	if bad := savedFor(conn, rec, d, opts); bad != nil {
		return bad
	}
	resp, err := core.Do(transport.Call(ctx, revokeOp), &transport.Request{
		Op: revokeOp, Method: http.MethodPost, Path: revokePath,
		Form: url.Values{
			formClientID: {rec.ClientID},
			formToken:    {rec.RefreshToken.Reveal()},
			// Doorkeeper revokes an access token only while it is unexpired,
			// and a refresh token while its grant stands.
			"token_type_hint": {formRefreshToken},
		},
		Secrets:  []masked.Secret{rec.RefreshToken},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoCredential: true, NoRedirect: true,
	})
	return revokeAnswer(resp, err)
}

// lostRevoke answers fe, a revoke that left and read no status, as a retryable
// lost answer keeping fe's refusal, since revoking again is safe; for any
// other fe it is nil.
func lostRevoke(family forgeapi.Family, fe *transport.Failure) error {
	if fe == nil || fe.Status != 0 || fe.Dispatch != transport.DispatchPossible {
		return nil
	}
	lost := grantRefusal(revokeOp, family, forgeapi.CodeUnreachable, codes.KindTransient, heard{}, textRevokeLost, 0, true)
	lost.Refusal = fe.Refusal
	return link.ErrorOf(lost)
}

// revokeAnswer reads a revoke's answer: 200 ends the grant, as it ends an unknown
// token (RFC 7009 section 2.2).
func revokeAnswer(resp *transport.Response, err error) error {
	fe, _ := errors.AsType[*transport.Failure](err)
	if err != nil && fe == nil {
		return err
	}
	if lost := lostRevoke(forgeapi.FamilyGitLab, fe); lost != nil {
		return lost
	}
	h, body := answerOf(limits.ProductGitLab, resp, fe)
	switch {
	case err != nil && h.status == 0:
		return sourced(fe)
	case h.status == http.StatusOK:
		return nil
	}
	var a struct {
		Error *string `json:"error"`
	}
	_ = transport.Decode(&transport.Row{}, body, &a)
	return refusedAnswer(revokeOp, forgeapi.FamilyGitLab, h, a.Error, time.Now(), textRevokeRefused)
}
