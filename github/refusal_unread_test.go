package github

import (
	"context"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// unreadRefusal is a refusal body the decode refuses, for two members that fold
// together, carrying the secondary limit's own message.
const unreadRefusal = `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",` +
	`"errors":[{"field":"a","FIELD":"b"}]}`

// A 403 whose body the decode refuses may carry the secondary limit's message as
// easily as a permission refusal, so with no status or header evidence to settle it
// the call is not told a permission is missing; a header naming the scope the token
// lacks still settles it, and where the operation's own mapping already read that
// 403 the header leaves that verdict standing.
func TestA403WhoseBodyTheDecodeRefusesIsNoMissingPermission(t *testing.T) {
	for _, test := range []struct {
		header   http.Header
		call     func(*testing.T, *harness) error
		name     string
		route    string
		wantCode string
		wantKind forgeapi.ErrorKind
	}{
		{
			name: "with_no_header_settling_it", route: labelsRoute, call: listLabels, header: http.Header{},
			wantKind: forgeapi.KindUpstream, wantCode: forgeapi.CodeValidation,
		},
		{
			name: "beside_the_scope_the_token_lacks", route: labelsRoute, call: listLabels,
			header:   headerPairs("X-OAuth-Scopes", "", "X-Accepted-OAuth-Scopes", "repo"),
			wantKind: forgeapi.KindForbidden, wantCode: forgeapi.CodeScopeInsufficient,
		},
		{
			name: "on_the_merge_beside_the_scope_the_token_lacks", route: mergeRoute, call: mergePR,
			header:   headerPairs("X-OAuth-Scopes", "gist", "X-Accepted-OAuth-Scopes", "repo"),
			wantKind: forgeapi.KindForbidden, wantCode: forgeapi.CodeNoMergePermission,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t, map[string]string{test.route: unreadRefusal})
			h.instance.status(test.route, http.StatusForbidden)
			h.instance.answerHeaders(test.route, test.header)
			err := test.call(t, h)
			var fe *forgeapi.Error
			if !asForgeError(err, &fe) {
				t.Fatalf("the call answered 403 = %v, want a *forgeapi.Error", err)
			}
			if fe.Kind != test.wantKind || fe.Code != test.wantCode {
				t.Errorf("the call answered 403 = kind %v, code %q, want %v, %q", fe.Kind, fe.Code, test.wantKind, test.wantCode)
			}
		})
	}
}

// A 403 is the credential's answer or a throttle's, never the document's own failure:
// one whose body the decode refuses carries no evidence of which it is, and one whose
// envelope reads as a permission refusal keeps that status's own verdict. Either way
// the connection keeps its documents and the next call sends one again rather than
// spending the rest of its life on REST for a throttle that has passed.
func TestA403KeepsTheConnectionOnDocuments(t *testing.T) {
	for _, test := range []struct {
		name     string
		body     string
		wantKind forgeapi.ErrorKind
	}{
		{"whose_body_the_decode_refuses", unreadRefusal, forgeapi.KindUpstream},
		{"whose_envelope_names_the_permission", forbiddenEnvelope, forgeapi.KindForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t, map[string]string{documentRoute: test.body})
			h.instance.status(documentRoute, http.StatusForbidden)
			_, err := h.client.ReadPR(t.Context(), testRef(), testPR())
			var fe *forgeapi.Error
			if !asForgeError(err, &fe) {
				t.Fatalf("ReadPR against the 403 = %v, want the refusal", err)
			}
			if fe.Kind != test.wantKind || fe.Status != http.StatusForbidden {
				t.Errorf("ReadPR against the 403 = kind %v, status %d, want %v, 403", fe.Kind, fe.Status, test.wantKind)
			}
			if h.client.isDegraded() {
				t.Error("the 403 degraded the connection, want its documents kept: whether it is a throttle or a permission is unknown, and a throttle clears")
			}
			h.instance.status(documentRoute, 0)
			h.instance.serve(documentRoute, prReadEnvelope(t))
			before := h.instance.count()
			if _, err := h.client.ReadPR(t.Context(), testRef(), testPR()); err != nil {
				t.Fatalf("ReadPR after the 403 = %v, want the document's answer", err)
			}
			if n := h.instance.count() - before; n != 1 {
				t.Errorf("the second call spent %d request(s), want 1: the document alone", n)
			}
			if arrived := h.instance.arrived(); arrived[len(arrived)-1] != documentRoute {
				t.Errorf("the second call reached %q, want %q: the connection kept its documents", arrived[len(arrived)-1], documentRoute)
			}
		})
	}
}

// forbiddenEnvelope is the permission refusal this product answers a document with
// when the credential may not see the resource: a readable envelope of errors and no
// data, on a 403.
const forbiddenEnvelope = `{"data":null,"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by integration"}]}`

// A credential no source could mint fails before any document is sent, so it says
// nothing about the document route: the connection keeps its documents, and once the
// next mint succeeds the first request to reach the wire is the document rather than
// the REST arm.
func TestACredentialThatCouldNotBeMintedKeepsTheConnectionOnDocuments(t *testing.T) {
	cred := &mintOnSecondCall{}
	h := newHarness(t, map[string]string{documentRoute: prReadEnvelope(t)}, forgeapi.WithCredentialSource(cred))
	_, err := h.client.ReadPR(t.Context(), testRef(), testPR())
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Fatalf("ReadPR on the failed mint = %v, want the credential's own failure", err)
	}
	if fe.Code != forgeapi.CodeValidation || fe.Status != http.StatusCreated {
		t.Errorf("ReadPR on the failed mint = code %q, status %d, want %q, 201", fe.Code, fe.Status, forgeapi.CodeValidation)
	}
	if n := h.instance.count(); n != 0 {
		t.Errorf("the failed mint spent %d request(s) on GitHub, want 0: the document was never sent", n)
	}
	if h.client.isDegraded() {
		t.Error("the failed mint degraded the connection, want its documents kept: no document was sent, so nothing was learned about the route")
	}
	if _, err := h.client.ReadPR(t.Context(), testRef(), testPR()); err != nil {
		t.Fatalf("ReadPR after the mint succeeded = %v, want the document's answer", err)
	}
	if arrived := h.instance.arrived(); len(arrived) == 0 || arrived[0] != documentRoute {
		t.Errorf("the first request to reach GitHub was %v, want %q: the connection kept its documents", arrived, documentRoute)
	}
}

// mintOnSecondCall is a source whose first answer is the failure an App mint reaches
// on a 201 whose body the decode refused, which the transport meets before it sends
// the document, and whose next answer is a token.
type mintOnSecondCall struct{ calls int }

func (m *mintOnSecondCall) Token(context.Context) (string, error) {
	m.calls++
	if m.calls > 1 {
		return testToken, nil
	}
	return "", &forgeapi.Error{
		Op: "Token", Family: forgeapi.FamilyGitHub, Code: forgeapi.CodeValidation,
		Kind: forgeapi.KindUpstream, Status: http.StatusCreated,
		Message: "GitHub answered the App's request with a body the decode refused",
	}
}

func (*mintOnSecondCall) Kind() forgeapi.CredKind   { return forgeapi.CredKindAppInstallation }
func (*mintOnSecondCall) State() forgeapi.CredState { return forgeapi.CredRefreshDue }

// listLabels and mergePR are the two calls the table drives, each a refusal the
// mapping reads differently: the merge's 403 is mapped from its status before any
// header is read, and every other operation's from the header.
func listLabels(t *testing.T, h *harness) error {
	t.Helper()
	_, err := h.client.ListLabels(t.Context(), testRef())
	return err
}

func mergePR(t *testing.T, h *harness) error {
	t.Helper()
	_, err := h.client.MergePR(t.Context(), testRef(), testPR(),
		forgeapi.MergeRequest{Intent: forgeapi.IntentNoSquash, HeadSHA: testHeadSHA})
	return err
}
