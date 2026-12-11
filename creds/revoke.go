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

	textRevokeUnsupported = "only a GitLab device sign-in's rotating credential is revoked by its client id"
	textRevokePlaintext   = "a revoke is sent over https only"
	textOtherDestination  = "the record was saved for another destination"
	textRevokeLost        = "the revoke's answer was lost; revoking again is safe"
	textRevokeRefused     = "the issuer refused the revoke"
)

// RevokeRecord ends a GitLab device sign-in's grant at its issuer (RFC 7009)
// by client id, which GitLab accepts from a public application. It refuses,
// sending nothing, any other record ([forgeapi.CodeGrantUnsupported]), one
// with no refresh token or client id ([ErrRecordInvalid]), one saved for
// another destination than conn's and a connection StartDeviceGrant refuses.
// A 200 answers nil, a lost answer is retryable, and every failure of the
// exchange has Source true and the status the issuer answered, zero where none
// was read. Removing the record is the caller's.
//
//nolint:gocritic // hugeParam: the connection and the record by value are the published signature's own parameters
func RevokeRecord(ctx context.Context, conn forgeapi.Connection, rec Record, opts ...forgeapi.Option) error {
	if rec.Kind != forgeapi.CredKindRotatingOAuth || rec.Family != forgeapi.FamilyGitLab {
		return link.ErrorOf(transport.Local(forgeapi.CodeGrantUnsupported, textRevokeUnsupported))
	}
	switch conn.Family {
	case forgeapi.FamilyUnknown:
		conn.Family = forgeapi.FamilyGitLab
	case forgeapi.FamilyGitLab:
	default:
		return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, textOtherFamily))
	}
	if rec.RefreshToken.IsZero() || rec.ClientID == "" {
		return ErrRecordInvalid
	}
	atRest, err := DigestDestination(conn, opts...)
	if err != nil {
		return err
	}
	core, d, err := formCore(&conn, opts, textRevokePlaintext)
	if err != nil {
		return err
	}
	defer core.Close()
	if rec.WebBaseURL != d.Web() || rec.Destination != atRest {
		return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, textOtherDestination))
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
