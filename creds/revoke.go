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
	"github.com/cplieger/go/masked"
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

// RevokeRecord ends rec's credential at its forge where the credential can
// end itself: a GitLab device sign-in's grant at its issuer by client id
// (RFC 7009), a static GitLab token by DELETE /personal_access_tokens/self,
// and a static Gitea token by its id, which a token holding write:user may
// delete under Basic credentials. It refuses, sending nothing, any other
// record and a Forgejo token, which Forgejo deletes only under a password
// ([forgeapi.CodeGrantUnsupported]), a device record with no refresh token or
// client id ([ErrRecordInvalid]), and a record saved for another destination
// than conn's. A credential that no longer authenticates answers nil, a lost
// answer is retryable, and every failure of the exchange has Source true and
// the status the forge answered, zero where none was read. Removing the record
// is the caller's.
//
//nolint:gocritic // hugeParam: the connection and the record by value are the published signature's own parameters
func RevokeRecord(ctx context.Context, conn forgeapi.Connection, rec Record, opts ...forgeapi.Option) error {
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
	if _, err := DigestDestination(*conn, opts...); err != nil {
		return err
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

// revokeAnswer reads a revoke's answer: 200 ends the grant, as it ends an unknown
// token (RFC 7009 section 2.2).
func revokeAnswer(resp *transport.Response, err error) error {
	fe, _ := errors.AsType[*transport.Failure](err)
	if err != nil && fe == nil {
		return err
	}
	h, body := answerOf(limits.ProductGitLab, resp, fe)
	status := h.status
	switch {
	case err != nil && status == 0 && fe.Dispatch == transport.DispatchPossible:
		return grantFailure(revokeOp, forgeapi.FamilyGitLab, forgeapi.CodeUnreachable, codes.KindTransient, heard{}, textRevokeLost, 0, true)
	case err != nil && status == 0:
		return sourced(fe)
	case status == http.StatusOK:
		return nil
	}
	var a struct {
		Error *string `json:"error"`
	}
	_ = transport.Decode(&transport.Row{}, body, &a)
	return refusedAnswer(revokeOp, forgeapi.FamilyGitLab, h, a.Error, time.Now(), textRevokeRefused)
}
