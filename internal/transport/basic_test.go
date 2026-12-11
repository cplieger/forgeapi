package transport

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestBasicSendsTheTokenAsThePassword holds a request naming a Basic user-id
// to Basic credentials carrying the source's token, and redacts both spellings
// from the text quoted from its answer.
func TestBasicSendsTheTokenAsThePassword(t *testing.T) {
	basic := base64.StdEncoding.EncodeToString([]byte("example-user:discard-placeholder"))
	wire := newScriptedWire(http.StatusOK)
	wire.body = `{"echo":"` + basic + ` discard-placeholder"}`
	dc := openDiscardCase(t, &discardingSource{}, wire)
	req := whoami()
	req.Basic = "example-user"
	resp, err := dc.conn.Do(t.Context(), req)
	if err != nil {
		t.Fatalf("Do = %v", err)
	}
	if auth, _ := wire.sent(); len(auth) != 1 || auth[0] != "Basic "+basic {
		t.Errorf("Authorization = %q, want the Basic credentials of the user-id and the token", auth)
	}
	if q := resp.Quote(string(resp.Body)).String(); strings.Contains(q, basic) || strings.Contains(q, "discard-placeholder") {
		t.Errorf("quoted answer = %q, want both spellings redacted", q)
	}
	if _, err := dc.conn.Do(t.Context(), whoami()); err != nil {
		t.Fatalf("Do = %v", err)
	}
	if auth, _ := wire.sent(); len(auth) != 2 || auth[1] != bearer {
		t.Errorf("Authorization with no user-id = %q, want the bearer", auth)
	}
}

func TestBasicRefusals(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*Request)
	}{
		{"no_credential", func(r *Request) { r.Basic, r.NoCredential = "example-user", true }},
		{"a_colon", func(r *Request) { r.Basic = "example:user" }},
		{"a_control_character", func(r *Request) { r.Basic = "example\nuser" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := newScriptedWire(http.StatusOK)
			dc := openDiscardCase(t, &discardingSource{}, wire)
			req := whoami()
			test.edit(req)
			_, err := dc.conn.Do(t.Context(), req)
			if fe, ok := err.(*Failure); !ok || fe.Code != codes.RequestInvalid {
				t.Errorf("Do = %v, want RequestInvalid", err)
			}
			if auth, _ := wire.sent(); len(auth) != 0 {
				t.Errorf("%d request(s) left, want none", len(auth))
			}
		})
	}
}
