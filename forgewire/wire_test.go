package forgewire_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/forgewire/internal/wirefixture"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// ssoWire adds GitHub's X-GitHub-SSO partial-results header to every
// answer of GET /user/orgs, as GitHub marks a page an SSO-unauthorised
// classic token read.
type ssoWire struct{ next http.RoundTripper }

func (w ssoWire) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := w.next.RoundTrip(r)
	if err == nil && strings.HasSuffix(r.URL.Path, "/user/orgs") {
		resp.Header.Set("X-GitHub-SSO", "partial-results; organizations=21955855")
	}
	return resp, err
}

// checkBody checks token as session s1 over rc and answers the HTTP body,
// failing t on any answer but 200.
func checkBody(t *testing.T, rc *rowsCase, token, probe string) []byte {
	t.Helper()
	body := `{"key":"forge","connection":` + rc.conn("") + `,"token":"` + token + `"` + probe + `}`
	a := rc.send(t, http.MethodPost, "/api/forges/check", body, "s1", "")
	if a.status != http.StatusOK {
		t.Fatalf("forge.check = %d %s", a.status, a.body)
	}
	return a.body
}

// strict decodes body into a CheckResult refusing any member the type does
// not declare, as a client generated from the row reads it.
func strict(t *testing.T, body []byte) forgewire.CheckResult {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var r forgewire.CheckResult
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("decoding %s as CheckResult = %v", body, err)
	}
	return r
}

// TestCheckAnswersTheGrantOnTheWire drives forge.check over a GHES fake with
// a fine-grained token whose probe reaches its organization and answers two
// different permission verdicts, and holds the HTTP JSON body to the
// verdicts the base answers through its accessors.
func TestCheckAnswersTheGrantOnTheWire(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{Login: "person", ID: 7})
	f.Owners.Add(forgeapi.Owner{Login: "example-org", ForgeID: 100, Kind: forgeapi.OwnerOrg})
	f.Answer("GET /orgs/example-org/repos", http.StatusOK, nil, `[{"id":5,"name":"app","full_name":"example-org/app","private":true,"owner":{"id":100,"login":"example-org","type":"Organization"}}]`)
	f.Answer("GET /repos/example-org/app/issues", http.StatusOK, nil, `[]`)
	f.Answer("GET /repos/example-org/app/pulls", http.StatusNotFound, nil, `{"message":"Not Found"}`)
	rc := newRowsCaseOn(t, f, forgeOptions, nil, nil)
	const token = "github_pat_placeholder"
	body := checkBody(t, rc, token, `,"probe":{"owner":"example-org","needs":["issues:read","pull_requests:read"]}`)

	want, err := f.Client(t, token, forgeOptions...).GrantCaps(t.Context(), forgeapi.WithProbe("example-org", "issues:read", "pull_requests:read"))
	if err != nil {
		t.Fatalf("Setup: GrantCaps = %v", err)
	}
	var wire struct {
		Reach struct {
			Evidence map[string]any `json:"evidence"`
			Key      string         `json:"key"`
			Support  string         `json:"support"`
		} `json:"reach"`
		Grant []struct {
			Key     string `json:"key"`
			Support string `json:"support"`
		} `json:"grant"`
		Permissions []struct {
			Evidence struct {
				Source string `json:"source"`
				Detail string `json:"detail"`
			} `json:"evidence"`
			Key     string `json:"key"`
			Support string `json:"support"`
		} `json:"permissions"`
		Credential    string `json:"credential"`
		OwnersPartial bool   `json:"owners_partial"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("forge.check body = %v", err)
	}
	t.Run("every_grant_key", func(t *testing.T) {
		keys := forgeapi.GrantCapabilities()
		if len(wire.Grant) != len(keys) {
			t.Fatalf("grant = %+v, want one entry per key %q", wire.Grant, keys)
		}
		for i, k := range keys {
			s, _ := want.Support(k)
			if wire.Grant[i].Key != string(k) || wire.Grant[i].Support != s.String() {
				t.Errorf("grant[%d] = %+v, want %s %s", i, wire.Grant[i], k, s)
			}
		}
	})
	t.Run("the_reach", func(t *testing.T) {
		s, e := want.Reaches()
		if s != forgeapi.SupportYes || wire.Reach.Key != "example-org" || wire.Reach.Support != "yes" ||
			wire.Reach.Evidence["source"] != "probe" || wire.Reach.Evidence["detail"] != e.Detail {
			t.Errorf("reach = %+v, want example-org yes from the probe (%q)", wire.Reach, e.Detail)
		}
	})
	t.Run("two_permission_verdicts_with_their_evidence", func(t *testing.T) {
		wantKeys := []string{"issues:read", "pull_requests:read"}
		wantSupport := []string{"yes", "unknown"}
		if len(wire.Permissions) != 2 {
			t.Fatalf("permissions = %+v, want two", wire.Permissions)
		}
		for i, p := range wire.Permissions {
			s, e := want.Holds(p.Key)
			if p.Key != wantKeys[i] || p.Support != wantSupport[i] || p.Support != s.String() ||
				p.Evidence.Source != string(e.Source) || p.Evidence.Detail != e.Detail {
				t.Errorf("permissions[%d] = %+v, want %s %s with the base's evidence %q", i, p, wantKeys[i], wantSupport[i], e.Detail)
			}
		}
	})
	t.Run("the_token_and_its_partial_owner_list", func(t *testing.T) {
		if wire.Credential != "fine_grained" || !wire.OwnersPartial {
			t.Errorf("credential %q, owners_partial %v, want fine_grained and true", wire.Credential, wire.OwnersPartial)
		}
	})
	t.Run("a_strict_decode_reads_the_same", func(t *testing.T) {
		r := strict(t, body)
		if r.Reach == nil || r.Reach.Support != "yes" || len(r.Permissions) != 2 || r.Permissions[1].Support != "unknown" || r.Ticket == "" {
			t.Errorf("decoded = %+v, want the same verdicts and a ticket", r)
		}
	})
}

// TestOwnersPartialOnTheWire holds owners_partial alone over forge.check:
// a fine-grained token's one page, a page GitHub marks SSO-withheld and a
// 101-owner account's first page answer true, a complete last page false.
func TestOwnersPartialOnTheWire(t *testing.T) {
	fake := func(t *testing.T, orgs int) *githubtest.Fake {
		f := githubtest.New(t, forgeapi.ProductGHES)
		f.SetUser(&githubtest.User{Login: "person", ID: 7, Scopes: []string{"repo", "read:org"}})
		for i := range orgs {
			f.Owners.Add(forgeapi.Owner{Login: fmt.Sprintf("org%03d", i), ForgeID: int64(100 + i), Kind: forgeapi.OwnerOrg})
		}
		return f
	}
	sso := append(slices.Clone(forgeOptions), forgeapi.WithWireTransport(ssoWire{next: &http.Transport{}}))
	for _, test := range []struct {
		name    string
		token   string
		opts    []forgeapi.Option
		orgs    int
		want    bool
		howMany int
	}{
		{name: "a_complete_last_page", token: "ghp_classic", opts: forgeOptions, orgs: 2, howMany: 3},
		{name: "a_fine_grained_tokens_page", token: "github_pat_placeholder", opts: forgeOptions, orgs: 2, want: true, howMany: 1},
		{name: "an_sso_withheld_last_page", token: "ghp_classic", opts: sso, orgs: 2, want: true, howMany: 3},
		{name: "a_first_page_of_101", token: "ghp_classic", opts: forgeOptions, orgs: 101, want: true, howMany: forgeapi.DefaultPageBound},
	} {
		t.Run(test.name, func(t *testing.T) {
			rc := newRowsCaseOn(t, fake(t, test.orgs), test.opts, nil, nil)
			r := strict(t, checkBody(t, rc, test.token, ""))
			if r.OwnersPartial != test.want || len(r.Owners) != test.howMany {
				t.Errorf("owners_partial %v with %d owner(s), want %v with %d", r.OwnersPartial, len(r.Owners), test.want, test.howMany)
			}
		})
	}
}

// TestTheRowsWriteNoSecretToTheirLog runs requests that answer, are
// refused and reach forgewire's and httpwire's logged paths, with forgeapi,
// forgewire and httpwire logging at Debug to one buffer, and holds its lines
// to no token the requests carried.
func TestTheRowsWriteNoSecretToTheirLog(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	opts := append(slices.Clone(forgeOptions), forgeapi.WithLogger(logger))
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{Login: "person", ID: 7, Scopes: []string{"repo"}})
	rc := newRowsCaseOn(t, f, opts, logger, func(r *forgewire.Rows[wirefixture.Conn]) {
		draft := r.Draft
		r.Draft = func(ctx context.Context, key string, c *wirefixture.Conn) (*forgewire.Draft, error) {
			if c.Note == "unreadable" {
				return nil, errors.New("the saved settings do not read")
			}
			return draft(ctx, key, c)
		}
	})
	var ck struct {
		Ticket string `json:"check_ticket"`
	}
	if err := json.Unmarshal(checkBody(t, rc, "ghp_secretone", ""), &ck); err != nil {
		t.Fatalf("forge.check body = %v", err)
	}
	rc.send(t, http.MethodPost, "/api/forges/connect", `{"key":"forge","connection":`+rc.conn("")+`,"token":"ghp_secrettwo","check_ticket":"x"}`, "s1", "")
	rc.locked.Store(true)
	sv := rc.send(t, http.MethodPost, "/api/forges/connect", `{"key":"forge","connection":`+rc.conn("")+`,"token":"ghp_secretone","check_ticket":"`+ck.Ticket+`"}`, "s1", "")
	rc.locked.Store(false)
	bad := rc.send(t, http.MethodPost, "/api/forges/check", `{"key":"forge","connection":`+rc.conn(`,"note":"unreadable"`)+`,"token":"ghp_secretthree"}`, "s1", "")
	if sv.env.Code != "store_unavailable" || bad.env.Code != "internal_error" {
		t.Fatalf("the logged paths answered %s and %s; want store_unavailable and internal_error", sv.env.Code, bad.env.Code)
	}
	if !strings.Contains(logs.String(), "forgewire credential store failed") || !strings.Contains(logs.String(), "level=ERROR") {
		t.Errorf("logs = %s; want forgewire's store line and httpwire's internal error", logs.String())
	}
	for _, s := range []string{"ghp_secretone", "ghp_secrettwo", "ghp_secretthree"} {
		if strings.Contains(logs.String(), s) {
			t.Errorf("logs carry %s", s)
		}
	}
}
