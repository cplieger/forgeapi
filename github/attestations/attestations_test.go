package attestations_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/attestations"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// Expected values: GitHub's "List attestations"
// (https://docs.github.com/en/rest/repos/attestations#list-attestations) and
// its answers for cli/cli's release files on 28 December 2026: bundle null,
// bundle_url a signed address on tmaproduction.blob.core.windows.net, an
// empty list for a file with none.

const token = "attestations-test-token"

var (
	tool   = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "acme/tool", DisplayPath: "acme/tool"}
	sum    = sha256.Sum256([]byte("the file"))
	digest = "sha256:" + hex.EncodeToString(sum[:])
	route  = "GET /repos/acme/tool/attestations/" + digest
)

// dotCom is a github.com fake holding acme/tool, and a client on it,
// anonymous where tok is empty.
func dotCom(t *testing.T, tok string, opts ...forgeapi.Option) (*forgeapi.Client, *githubtest.Fake) {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.AddRepo(&githubtest.Repo{ID: 7, Owner: forgeapi.Owner{ForgeID: 9, Login: "acme", Kind: forgeapi.OwnerOrg}, Name: "tool"})
	return f.Client(t, tok, opts...), f
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

func bundles(items []attestations.Attestation) []string {
	var out []string
	for i := range items {
		out = append(out, string(items[i].Bundle))
	}
	return out
}

func TestListAnswersEveryBundleAsGitHubKeepsIt(t *testing.T) {
	for name, tok := range map[string]string{"signed_in": token, "anonymously": ""} {
		t.Run(name, func(t *testing.T) {
			c, f := dotCom(t, tok)
			long := `{"b": "` + strings.Repeat("x", 1<<17) + `"}`
			f.Attestations.Add("acme/tool", digest, "provenance", []byte(`{ "a": 1 }`))
			f.Attestations.Add("acme/tool", digest, attestations.PredicateRelease, []byte(long))
			f.Attestations.Add("acme/tool", "sha256:"+strings.Repeat("0", 64), "provenance", []byte(`{"other":"file"}`))
			f.Attestations.Add("acme/other", digest, "provenance", []byte(`{"other":"repository"}`))

			got, err := attestations.List(t.Context(), c, tool, sum, "")
			if err != nil || got.Next != "" || !slices.Equal(bundles(got.Items), []string{long, `{ "a": 1 }`}) {
				t.Fatalf("List = (%d items, next %q, %v), want both bundles of the file byte for byte", len(got.Items), got.Next, err)
			}
			if got.Items[0].RepositoryID != 7 || got.Items[0].Initiator != "github" {
				t.Errorf("the first = (repository %d, initiator %q), want 7 and github", got.Items[0].RepositoryID, got.Items[0].Initiator)
			}
			for _, r := range f.Requests() {
				stored := strings.HasPrefix(r.Route, "GET /attestations/")
				if r.Authorized != (tok != "" && !stored) {
					t.Errorf("%s was sent with authorization %t: the file store takes none", r.Route, r.Authorized)
				}
			}
			if got, err := attestations.List(t.Context(), c, tool, sum, attestations.PredicateSBOM); err != nil || len(got.Items) != 0 {
				t.Errorf("List of SBOMs = (%v, %v), want none", bundles(got.Items), err)
			}
			one, err := attestations.List(t.Context(), c, tool, sum, attestations.PredicateProvenance)
			if err != nil || !slices.Equal(bundles(one.Items), []string{`{ "a": 1 }`}) {
				t.Errorf("List of provenance = (%v, %v), want the one of that type", bundles(one.Items), err)
			}
		})
	}
}

func TestListWalksItsPages(t *testing.T) {
	c, f := dotCom(t, token)
	var want []string
	for _, n := range []string{"5", "4", "3", "2", "1"} {
		want = append(want, `{"n":`+n+`}`)
	}
	for _, b := range slices.Backward(want) {
		f.Attestations.Add("acme/tool", digest, "provenance", []byte(b))
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[attestations.Attestation], error) {
		return attestations.List(ctx, c, tool, sum, "", opts...)
	}, func(a attestations.Attestation) string { return string(a.Bundle) }, forgeapi.WithPageBound(2))
	if err != nil {
		t.Fatal(err)
	}
	got := bundles(all)
	if !slices.Equal(got, want) || f.Sent(route) != 3 {
		t.Errorf("the walk = %v in %d pages, want %v in 3", got, f.Sent(route), want)
	}
}

// TestAFileWithNoStatementIsAnEmptyPage: GitHub answers an empty list where
// the repository holds attestations of other files, and 404, as for no
// repository, where it holds none.
func TestAFileWithNoStatementIsAnEmptyPage(t *testing.T) {
	const repository = "GET /repos/acme/tool"
	for name, others := range map[string]int{"beside_others": 1, "in_a_repository_without_any": 0} {
		t.Run(name, func(t *testing.T) {
			c, f := dotCom(t, "")
			for range others {
				f.Attestations.Add("acme/tool", "sha256:"+strings.Repeat("0", 64), "provenance", []byte(`{}`))
			}
			if got, err := attestations.List(t.Context(), c, tool, sum, ""); err != nil || len(got.Items) != 0 || got.Next != "" {
				t.Errorf("List = (%v, %v), want an empty page", got, err)
			}
			if f.Sent(repository) != 1-others {
				t.Errorf("read the repository %d times, want %d", f.Sent(repository), 1-others)
			}
		})
	}
	t.Run("no_such_repository", func(t *testing.T) {
		c, _ := dotCom(t, token)
		_, err := attestations.List(t.Context(), c, forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "acme/gone", DisplayPath: "acme/gone"}, sum, "")
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeRepoOrPRNotVisible {
			t.Errorf("List = %v, want the repository not visible", e)
		}
	})
	t.Run("the_repository_read_fails", func(t *testing.T) {
		c, f := dotCom(t, token)
		f.Answer(repository, http.StatusBadGateway, nil, "")
		if _, err := attestations.List(t.Context(), c, tool, sum, ""); asError(t, err).Status != http.StatusBadGateway {
			t.Errorf("List = %v, want the read's own failure", err)
		}
	})
	for name, body := range map[string]string{"private": `{"id":7,"private":true}`, "saying_nothing": `{"id":7}`} {
		t.Run(name, func(t *testing.T) {
			c, f := dotCom(t, token)
			f.Answer(repository, http.StatusOK, nil, body)
			if _, err := attestations.List(t.Context(), c, tool, sum, ""); asError(t, err).Code != forgeapi.CodeAnswerAmbiguous {
				t.Errorf("List = %v, want %s", err, forgeapi.CodeAnswerAmbiguous)
			}
		})
	}
}

// answered is GitHub's list of one bundle whose members are members.
func answered(members string) string {
	return `{"attestations":[{"repository_id":7,"initiator":"user",` + members + `}]}`
}

// TestAnAnswerThatEndsNoListIsAnError: neither an answer without its list nor
// a later page gone says that no statement is left.
func TestAnAnswerThatEndsNoListIsAnError(t *testing.T) {
	t.Run("no_list", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"attestations":null}`} {
			c, f := dotCom(t, token)
			f.Answer(route, http.StatusOK, nil, body)
			if got, err := attestations.List(t.Context(), c, tool, sum, ""); asError(t, err).Code != forgeapi.CodeValidation {
				t.Errorf("List of %s = (%v, %v), want %s", body, got, err, forgeapi.CodeValidation)
			}
		}
	})
	t.Run("a_later_page_gone", func(t *testing.T) {
		c, f := dotCom(t, token)
		for range 2 {
			f.Attestations.Add("acme/tool", digest, "provenance", []byte(`{}`))
		}
		first, err := attestations.List(t.Context(), c, tool, sum, "", forgeapi.WithPageBound(1))
		if err != nil || first.Next == "" {
			t.Fatalf("the first page = (%v, %v), want one that goes on", first, err)
		}
		f.Answer(route, http.StatusNotFound, nil, `{"message":"Not Found"}`)
		if _, err := attestations.List(t.Context(), c, tool, sum, "", forgeapi.WithPageBound(1), forgeapi.WithAfter(first.Next)); asError(t, err).Kind != forgeapi.KindNotFound {
			t.Errorf("the second page = %v, want KindNotFound", err)
		}
	})
}

// TestAPagesBundlesAreBoundedTogether: a publisher may file many statements of
// the largest size for one file, so the bound holds for all of a page.
func TestAPagesBundlesAreBoundedTogether(t *testing.T) {
	c, f := dotCom(t, token)
	big := append(append([]byte(`{"b":"`), bytes.Repeat([]byte("x"), 22<<20)...), `"}`...)
	for range 3 {
		f.Attestations.Add("acme/tool", digest, "provenance", big)
	}
	if got, err := attestations.List(t.Context(), c, tool, sum, ""); asError(t, err).Code != forgeapi.CodeResponseTooLarge {
		t.Errorf("List of three bundles of 22 MiB = (%d items, %v), want %s", len(got.Items), err, forgeapi.CodeResponseTooLarge)
	}
	f.Answer("GET /attestations/3.json.sn", http.StatusOK, nil, "\x80\x80\x80\x40")
	if _, err := attestations.List(t.Context(), c, tool, sum, ""); asError(t, err).Code != forgeapi.CodeResponseTooLarge {
		t.Errorf("List of a small file that unpacks to 128 MiB = %v, want %s", err, forgeapi.CodeResponseTooLarge)
	}
	f.Answer("GET /attestations/3.json.sn", http.StatusOK, nil, "\x02\x04{}")
	got, err := attestations.List(t.Context(), c, tool, sum, "", forgeapi.WithPageBound(2))
	if err != nil || len(got.Items) != 2 || got.Next == "" {
		t.Errorf("List of two of them = (%d items, next %q, %v), want both and a page after them", len(got.Items), got.Next, err)
	}
}

func TestABundleInTheAnswerIsTakenFromIt(t *testing.T) {
	c, f := dotCom(t, token)
	f.Answer(route, http.StatusOK, nil, answered(`"bundle":{"a": 1},"bundle_url":"https://elsewhere.example/x"`))
	got, err := attestations.List(t.Context(), c, tool, sum, "")
	if err != nil || !slices.Equal(bundles(got.Items), []string{`{"a": 1}`}) {
		t.Errorf("List = (%v, %v), want the answer's own bundle", bundles(got.Items), err)
	}
}

func TestABundleThatCannotBeReadIsNeverLeftOut(t *testing.T) {
	const (
		address = `"bundle":null,"bundle_url":"https://tmaproduction.blob.core.windows.net/attestations/1.json.sn?sig=secret-signature"`
		store   = "GET /attestations/1.json.sn"
	)
	for _, tc := range []struct {
		name, members, code, body string
		kind                      forgeapi.ErrorKind
		status, stored            int
		retryable                 bool
	}{
		{name: "another_host", members: `"bundle_url":"https://tmaproduction.blob.core.windows.net.evil.example/a"`, code: forgeapi.CodeAnswerMismatch, kind: forgeapi.KindUpstream},
		{name: "a_login_in_the_address", members: `"bundle_url":"https://a:b@tmaproduction.blob.core.windows.net/a"`, code: forgeapi.CodeAnswerMismatch, kind: forgeapi.KindUpstream},
		{name: "plain_http", members: `"bundle_url":"http://tmaproduction.blob.core.windows.net/a"`, code: forgeapi.CodeAnswerMismatch, kind: forgeapi.KindUpstream},
		{name: "no_address", members: `"bundle":null`, code: forgeapi.CodeAnswerMismatch, kind: forgeapi.KindUpstream},
		{name: "a_bundle_that_is_no_object", members: `"bundle":[1]`, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream},
		{name: "gone_from_the_store", members: address, status: http.StatusNotFound, body: `<Error/>`, kind: forgeapi.KindUpstream, stored: 1},
		{name: "refused_by_the_store", members: address, status: http.StatusForbidden, body: `{"message":"no read of 1.json.sn?sig=secret-signature"}`, kind: forgeapi.KindUpstream, stored: 1},
		{name: "a_busy_store", members: address, status: http.StatusServiceUnavailable, kind: forgeapi.KindUpstream, stored: 1, retryable: true},
		{name: "sent_elsewhere_by_the_store", members: address, status: http.StatusFound, code: forgeapi.CodeRedirectRefused, kind: forgeapi.KindUpstream, stored: 1},
		{name: "not_packed", members: address, status: http.StatusOK, body: `{"a":1}`, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, stored: 1},
		{name: "packed_and_no_json", members: address, status: http.StatusOK, body: "\x02\x04{x", code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, stored: 1},
		{name: "packed_and_no_object", members: address, status: http.StatusOK, body: "\x03\x08[1]", code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, stored: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := dotCom(t, token)
			f.Answer(route, http.StatusOK, nil, answered(tc.members))
			f.Answer(store, tc.status, http.Header{"Location": {"https://github.com/x"}}, tc.body)
			got, err := attestations.List(t.Context(), c, tool, sum, "")
			e := asError(t, err)
			if len(got.Items) != 0 || e.Code != tc.code || e.Kind != tc.kind || e.Retryable != tc.retryable {
				t.Errorf("List = (%d items; %v, code %q, retryable %t), want none and (%v, %q, %t)", len(got.Items), e.Kind, e.Code, e.Retryable, tc.kind, tc.code, tc.retryable)
			}
			if strings.Contains(err.Error(), "secret-signature") {
				t.Errorf("the error %q shows the signed address", err)
			}
			sent := 0
			for _, r := range f.Requests() {
				if r.Route != route && r.Route != "GET /versions" {
					sent++
				}
			}
			if sent != tc.stored {
				t.Errorf("sent %d requests for the bundle, want %d", sent, tc.stored)
			}
		})
	}
}

// TestAStoresAnswerHoldsNoCallToGitHub: a busy file store says nothing about
// the account's rate limit.
func TestAStoresAnswerHoldsNoCallToGitHub(t *testing.T) {
	c, f := dotCom(t, token)
	f.Attestations.Add("acme/tool", digest, "provenance", []byte(`{}`))
	f.Answer("GET /attestations/1.json.sn", http.StatusTooManyRequests, http.Header{"Retry-After": {"3600"}}, "")
	if _, err := attestations.List(t.Context(), c, tool, sum, ""); asError(t, err).Kind != forgeapi.KindUpstream {
		t.Fatalf("List = %v, want an upstream error", err)
	}
	if _, err := c.ReadRepo(t.Context(), forgeapi.ByRef(tool)); err != nil {
		t.Errorf("ReadRepo after it = %v, want an answer", err)
	}
}

func TestOnlyGitHubComServesAttestations(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	c := f.Client(t, token)
	_, err := attestations.List(t.Context(), c, tool, sum, "")
	if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || len(f.Requests()) != 0 {
		t.Errorf("List on GHES = (%v, %d requests), want unsupported with nothing sent", e, len(f.Requests()))
	}
	if s, _ := attestations.Offered(c); s != forgeapi.SupportNo {
		t.Errorf("Offered on GHES = %v, want no", s)
	}
	com, _ := dotCom(t, "")
	if s, ev := attestations.Offered(com); s != forgeapi.SupportYes {
		t.Errorf("Offered on github.com = (%v, %+v), want yes", s, ev)
	}
}
