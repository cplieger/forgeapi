package creds_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// all is every request that left, in order.
func (w *grantWire) all() []grantSent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.sent)
}

func gitlabConn() forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: gitlabWeb, Family: forgeapi.FamilyGitLab}
}

// deviceRecord is a GitLab device sign-in's rotating record for gitlabConn
// under w's options.
func deviceRecord(t *testing.T, w *grantWire) creds.Record {
	t.Helper()
	d, err := creds.DigestDestination(gitlabConn(), grantOpts(w)...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	issued := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return creds.Record{
		Family: forgeapi.FamilyGitLab, WebBaseURL: gitlabWeb, Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret("glpat-access"), RefreshToken: masked.NewSecret("refresh-1"), ClientID: "client-1",
		Issued: issued, Expiry: issued.Add(2 * time.Hour), Destination: d, Binding: 4, Revision: 2,
	}
}

func TestRevokeRecordRevokesWithTheClientIDAlone(t *testing.T) {
	{
		w := newGrantWire("", reply{status: http.StatusOK, body: `{}`})
		if err := creds.RevokeRecord(t.Context(), gitlabConn(), deviceRecord(t, w), grantOpts(w)...); err != nil {
			t.Fatalf("RevokeRecord answered 200 = %v, want nil", err)
		}
		sent := w.all()
		if len(sent) != 1 {
			t.Fatalf("%d request(s) left, want one", len(sent))
		}
		f := sent[0].form
		if sent[0].path != "/gitlab/oauth/revoke" || f.Get("client_id") != "client-1" || f.Get("token") != "refresh-1" ||
			f.Get("token_type_hint") != "refresh_token" || f.Has("client_secret") || sent[0].header.Get("Authorization") != "" {
			t.Errorf("the revoke sent %s %v with Authorization %q, want /gitlab/oauth/revoke with client_id, the refresh token, its hint, no secret and no Authorization",
				sent[0].path, f, sent[0].header.Get("Authorization"))
		}
	}
}

func TestRevokeRecordRefusals(t *testing.T) {
	t.Run("an_issuer_refusal", func(t *testing.T) {
		w := newGrantWire("", reply{status: http.StatusForbidden, body: `{"error":"unauthorized_client","error_description":"refresh-1"}`})
		err := creds.RevokeRecord(t.Context(), gitlabConn(), deviceRecord(t, w), grantOpts(w)...)
		if fe := grantErr(t, err, forgeapi.CodeValidation); fe.Message != "the issuer answered unauthorized_client" || fe.Retryable {
			t.Errorf("a 403 = %q, retryable %v, want the documented member, not retryable", fe.Message, fe.Retryable)
		}
	})
	t.Run("a_lost_answer", func(t *testing.T) {
		w := newGrantWire("", reset)
		err := creds.RevokeRecord(t.Context(), gitlabConn(), deviceRecord(t, w), grantOpts(w)...)
		if fe := grantErr(t, err, forgeapi.CodeUnreachable); !fe.Retryable || w.requests() != 1 {
			t.Errorf("a lost answer = retryable %v after %d request(s), want retryable after one", fe.Retryable, w.requests())
		}
	})
	t.Run("a_server_failure", func(t *testing.T) {
		w := newGrantWire("", reply{status: http.StatusBadGateway, body: `bad`})
		err := creds.RevokeRecord(t.Context(), gitlabConn(), deviceRecord(t, w), grantOpts(w)...)
		if fe := grantErr(t, err, ""); !fe.Retryable || fe.Kind != forgeapi.KindTransient {
			t.Errorf("a 502 = kind %v, retryable %v, want transient and retryable", fe.Kind, fe.Retryable)
		}
	})
	for _, test := range []struct {
		edit func(*creds.Record, *forgeapi.Connection)
		name string
		code string
	}{
		{name: "a_github_record", code: forgeapi.CodeGrantUnsupported, edit: func(r *creds.Record, _ *forgeapi.Connection) { r.Family = forgeapi.FamilyGitHub }},
		{name: "a_github_static_record", code: forgeapi.CodeGrantUnsupported, edit: func(r *creds.Record, _ *forgeapi.Connection) {
			r.Family, r.Kind = forgeapi.FamilyGitHub, forgeapi.CredKindStatic
		}},
		{name: "a_gitlab_app_record", code: forgeapi.CodeGrantUnsupported, edit: func(r *creds.Record, _ *forgeapi.Connection) { r.Kind = forgeapi.CredKindAppInstallation }},
		{name: "another_destination", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) {
			c.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("one")}}
		}},
		{name: "another_web_base", code: forgeapi.CodeConnectionInvalid, edit: func(r *creds.Record, _ *forgeapi.Connection) { r.WebBaseURL = grantWeb }},
		{name: "another_family", code: forgeapi.CodeConnectionInvalid, edit: func(_ *creds.Record, c *forgeapi.Connection) { c.Family = forgeapi.FamilyGitHub }},
		{name: "plain_http", code: forgeapi.CodePlaintextRefused, edit: func(_ *creds.Record, c *forgeapi.Connection) { c.WebBaseURL = "http://forge.example/gitlab" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newGrantWire("", reply{status: http.StatusOK, body: `{}`})
			rec, conn := deviceRecord(t, w), gitlabConn()
			test.edit(&rec, &conn)
			opts := grantOpts(w, forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true))
			if test.code != forgeapi.CodePlaintextRefused {
				opts = grantOpts(w)
			}
			err := creds.RevokeRecord(t.Context(), conn, rec, opts...)
			if codeOf(err) != test.code || w.requests() != 0 {
				t.Errorf("RevokeRecord = %v after %d request(s), want %q and none", err, w.requests(), test.code)
			}
		})
	}
	t.Run("no_refresh_token", func(t *testing.T) {
		w := newGrantWire("", reply{status: http.StatusOK, body: `{}`})
		rec := deviceRecord(t, w)
		rec.RefreshToken = masked.Secret{}
		if err := creds.RevokeRecord(t.Context(), gitlabConn(), rec, grantOpts(w)...); err != creds.ErrRecordInvalid || w.requests() != 0 {
			t.Errorf("RevokeRecord with no refresh token = %v after %d request(s), want ErrRecordInvalid and none", err, w.requests())
		}
	})
}
