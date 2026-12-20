package conformance

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// fineGrainedRefusal is gitlab.com's answer to a fine-grained token that lacks the
// permission an operation needs, as recorded on 2026-10-01 on the viewer's merge
// requests, with the permission it names left as a parameter.
func fineGrainedRefusal(permission string) string {
	return `{"error":"insufficient_granular_scope","error_description":"Access denied: This operation requires a fine-grained personal access token with the following user permissions: ` + permission + `."}`
}

// mergeRequestRead is the permission the captured refusal names, as its text
// brackets it, and mergeRequestNeed as Error.Needs carries it.
const (
	mergeRequestRead = "[Merge Request: Read]"
	mergeRequestNeed = "Merge Request: Read"
)

// gitlabRESTReads are GitLab operations whose one request is a REST route, so a
// refusal of that route is the answer the operation reads.
var gitlabRESTReads = []string{
	"Client.Whoami",
	"Client.ListRepos",
	"Client.RepoAffordances",
}

// refusedOn drives one operation against a server that answers every request with
// one status and body, and answers the operation's error.
func refusedOn(t *testing.T, p spec.Product, method string, status int, body string) error {
	t.Helper()
	return refusedOnWith(t, p, method, status, http.Header{}, body)
}

// refusedOnWith is refusedOn whose answer also carries header.
func refusedOnWith(t *testing.T, p spec.Product, method string, status int, header http.Header, body string) error {
	t.Helper()
	_, err := answeredOn(t, p, method, status, header, body)
	return err
}

// answeredOn drives method on p against a server answering every request with
// status, header and body, and answers the client it ran on and its error.
func answeredOn(t *testing.T, p spec.Product, method string, status int, header http.Header, body string, opts ...forgeapi.Option) (any, error) {
	t.Helper()
	op, ok := operationFor(method)
	if !ok {
		t.Fatalf("Setup: the contract declares no case for %s", method)
	}
	srv := newAnswerServerWith(t, requireEntry(t, p, method), status, header, body)
	conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(p)}
	client, err := guard(func() (*forgeapi.Client, error) { return newClient(p, conn, append(offlineOptions(srv), opts...)...) })
	if err != nil {
		t.Fatalf("Setup: %s client: %v", p, err)
	}
	_, err = guard(func() (any, error) { return op.call(t.Context(), client, canonicalSubject(p)) })
	return client, err
}

// forgeErrorOf is the *forgeapi.Error an operation answered. Any other answer
// is reported and answers a zero Error, so the case's later checks still run.
func forgeErrorOf(t *testing.T, method string, err error) *forgeapi.Error {
	t.Helper()
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Errorf("%s = error %v, want a *forgeapi.Error", method, err)
		return &forgeapi.Error{}
	}
	return fe
}

// checkScopeInsufficient holds a refusal to a permission refusal of the operation
// that met it, carrying the labels of what the credential lacks in Needs and at
// the end of its message.
func checkScopeInsufficient(t *testing.T, method string, fe *forgeapi.Error, needs ...string) {
	t.Helper()
	if fe.Kind != forgeapi.KindForbidden || fe.Code != "scope_insufficient" {
		t.Errorf("%s on GitLab refused for a missing permission = (%v, %q), want (%v, %q): the instance authenticated the credential and refused the operation",
			method, fe.Kind, fe.Code, forgeapi.KindForbidden, "scope_insufficient")
	}
	if fe.Retryable {
		t.Errorf("%s on GitLab refused for a missing permission is retryable, want not: the remedy is the credential's permission set", method)
	}
	if fe.Status != http.StatusForbidden || fe.Family != forgeapi.FamilyGitLab {
		t.Errorf("%s on GitLab refused for a missing permission = (status %d, family %v), want (%d, %v)", method, fe.Status, fe.Family, http.StatusForbidden, forgeapi.FamilyGitLab)
	}
	if _, name, _ := strings.Cut(method, "."); !strings.Contains(fe.Op, name) {
		t.Errorf("%s on GitLab refused for a missing permission = Op %q, want the Client method's own spelling", method, fe.Op)
	}
	if fe.DiagID == "" {
		t.Errorf("%s on GitLab refused for a missing permission = empty DiagID, want one: the operation failed", method)
	}
	if !slices.Equal(fe.Needs, needs) {
		t.Errorf("%s on GitLab refused for a missing permission = Needs %q, want %q", method, fe.Needs, needs)
	}
	if !strings.HasSuffix(fe.Message, strings.Join(needs, ", ")) {
		t.Errorf("%s on GitLab refused for a missing permission = message %q, want it to end in %q, the labels of what the credential lacks", method, fe.Message, strings.Join(needs, ", "))
	}
}

func TestAGitLabFineGrainedRefusalNamesThePermissionTheCredentialLacks(t *testing.T) {
	for _, method := range gitlabRESTReads {
		t.Run(method, func(t *testing.T) {
			err := refusedOn(t, spec.GitLab, method, http.StatusForbidden, fineGrainedRefusal(mergeRequestRead))
			fe := forgeErrorOf(t, method, err)
			checkScopeInsufficient(t, method, fe, mergeRequestNeed)
			if strings.Contains(fe.Message, "Access denied") {
				t.Errorf("%s on GitLab refused by the granular refusal = message %q, want none of the instance's text", method, fe.Message)
			}
		})
	}
}

// A legacy token missing a scope is answered with RFC 6750's own error and the
// scope it needs, and the remedy is the same: the credential's scope set.
func TestAGitLabLegacyScopeRefusalNamesTheScopeTheCredentialLacks(t *testing.T) {
	const body = `{"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"read_api api"}`
	err := refusedOn(t, spec.GitLab, "Client.Whoami", http.StatusForbidden, body)
	fe := forgeErrorOf(t, "Client.Whoami", err)
	checkScopeInsufficient(t, "Client.Whoami", fe, "read_api", "api")
	if strings.Contains(fe.Message, "higher privileges") {
		t.Errorf("Whoami on GitLab refused for a missing scope = message %q, want none of the instance's description", fe.Message)
	}
}

// The body's error member decides the code, so a refusal without either scope
// error stays the plain forbidden a role refusal answers, whatever its prose says.
func TestAGitLabForbiddenWithoutAScopeErrorCarriesNoCode(t *testing.T) {
	bodies := map[string]string{
		"message_only":      `{"message":"403 Forbidden"}`,
		"other_error":       `{"error":"forbidden","error_description":"This operation requires a fine-grained personal access token with the following user permissions: [Merge Request: Read]."}`,
		"description_alone": `{"error_description":"Access denied: insufficient_granular_scope"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			err := refusedOn(t, spec.GitLab, "Client.ListRepos", http.StatusForbidden, body)
			fe := forgeErrorOf(t, "Client.ListRepos", err)
			if fe.Kind != forgeapi.KindForbidden || fe.Code != "" || len(fe.Needs) != 0 {
				t.Errorf("ListRepos on GitLab answered 403 %s = (%v, %q, Needs %q), want (%v, no code, nothing needed)", body, fe.Kind, fe.Code, fe.Needs, forgeapi.KindForbidden)
			}
		})
	}
}

// The description is the instance's text, so none of it reaches the message: no
// terminal escape, no bidirectional override and none of its length.
func TestAGitLabScopeRefusalMessageCarriesNoneOfTheInstancesText(t *testing.T) {
	description := "Access denied: \x1b[31mthe following user permissions: [Project: Read]\u202e." + strings.Repeat(" padding", 1<<13)
	raw, err := json.Marshal(map[string]string{"error": "insufficient_granular_scope", "error_description": description})
	if err != nil {
		t.Fatalf("Setup: encoding the refusal: %v", err)
	}
	fe := forgeErrorOf(t, "Client.Whoami", refusedOn(t, spec.GitLab, "Client.Whoami", http.StatusForbidden, string(raw)))

	if strings.Contains(fe.Message, "padding") || strings.Contains(fe.Message, "Access denied") {
		t.Errorf("the refusal's message = %q, want none of the instance's description", fe.Message)
	}
	if strings.ContainsRune(fe.Message, '\x1b') || strings.ContainsRune(fe.Message, '\u202e') {
		t.Errorf("the refusal's message = %q, want no terminal escape and no bidirectional override from the instance's text", fe.Message)
	}
	if len(fe.Message) >= len(description) {
		t.Errorf("the refusal's message is %d byte(s) for a %d-byte description, want it bounded", len(fe.Message), len(description))
	}
}

// A scope refusal carries the labels of what the credential lacks, so a generic
// message member beside them, an object in its place, or a description long enough
// to reach the bound never costs the caller those labels or the code.
func TestAGitLabScopeRefusalKeepsWhatTheCredentialLacksWhateverElseTheBodySays(t *testing.T) {
	longDescription := "The request requires higher privileges than provided by the access token." + strings.Repeat(" padding", 1<<8)
	for _, test := range []struct {
		name  string
		body  string
		needs []string
	}{
		{
			name:  "beside_a_generic_message",
			body:  `{"message":"403 Forbidden","error":"insufficient_granular_scope","error_description":"Access denied: This operation requires a fine-grained personal access token with the following user permissions: [Merge Request: Read]."}`,
			needs: []string{mergeRequestNeed},
		},
		{
			name:  "beside_a_message_object",
			body:  `{"message":{"base":["Identity verification is required in order to run CI jobs"]},"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"api"}`,
			needs: []string{"api"},
		},
		{
			name:  "where_no_description_came",
			body:  `{"message":"Access denied: this operation requires the permissions [Merge Request: Read].","error":"insufficient_granular_scope"}`,
			needs: []string{mergeRequestNeed},
		},
		{
			name:  "behind_a_description_past_the_bound",
			body:  `{"error":"insufficient_scope","error_description":"` + longDescription + `","scope":"read_api"}`,
			needs: []string{"read_api"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fe := forgeErrorOf(t, "Client.Whoami", refusedOn(t, spec.GitLab, "Client.Whoami", http.StatusForbidden, test.body))
			checkScopeInsufficient(t, "Client.Whoami", fe, test.needs...)
		})
	}
}

// GitLab answers a refusal's message as a list of strings or an object of field
// errors on some routes, and none of that text reaches the caller, as none of the
// string form does.
func TestAGitLabRefusalWhoseMessageIsNotAStringCarriesNoneOfIt(t *testing.T) {
	for _, test := range []struct {
		name   string
		body   string
		status int
		names  string
	}{
		{name: "a_list", status: http.StatusConflict, body: `{"message":["Another open merge request already exists for this source branch: !1"]}`, names: "Another open merge request"},
		{name: "an_object", status: http.StatusBadRequest, body: `{"message":{"title":["can't be blank"]}}`, names: "can't be blank"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fe := forgeErrorOf(t, "Client.Whoami", refusedOn(t, spec.GitLab, "Client.Whoami", test.status, test.body))
			if fe.Message == "" || strings.Contains(fe.Message, test.names) {
				t.Errorf("Whoami on GitLab answered %d %s = message %q, want the library's words and none of %q", test.status, test.body, fe.Message, test.names)
			}
		})
	}
}

// githubResourceRefusal is GitHub's documented body for a token refused a resource
// (https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api).
const githubResourceRefusal = `{"message":"Resource not accessible by personal access token","documentation_url":"https://docs.github.com/rest","status":"403"}`

// GitHub names what a refused credential lacks in headers, the permissions a
// fine-grained token or an app needs beside the permission refusal's message, and the
// scopes a classic token's route accepts beside the ones it holds, so a 403 carrying
// either is the scope refusal with that value as sent, in Needs and at the end of
// the library's message.
func TestAGitHubRefusalNamingWhatTheCredentialLacksIsTheScopeRefusal(t *testing.T) {
	for _, test := range []struct {
		header http.Header
		name   string
		method string
		needs  []string
	}{
		{
			name: "a_fine_grained_permission_on_a_read", method: "Client.Whoami", needs: []string{"pull_requests=write"},
			header: http.Header{"X-Accepted-Github-Permissions": {"pull_requests=write"}},
		},
		{
			name: "a_classic_scope_the_token_lacks", method: "Client.ListRepos", needs: []string{"repo"},
			header: http.Header{"X-Oauth-Scopes": {"gist, read:org"}, "X-Accepted-Oauth-Scopes": {"repo"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fe := forgeErrorOf(t, test.method, refusedOnWith(t, spec.GitHub, test.method, http.StatusForbidden, test.header, githubResourceRefusal))
			if fe.Kind != forgeapi.KindForbidden || fe.Code != "scope_insufficient" || !slices.Equal(fe.Needs, test.needs) {
				t.Errorf("%s on GitHub refused with %v = (%v, %q, Needs %q), want (%v, %q, Needs %q)",
					test.method, test.header, fe.Kind, fe.Code, fe.Needs, forgeapi.KindForbidden, "scope_insufficient", test.needs)
			}
			if fe.Retryable || fe.Status != http.StatusForbidden || fe.Family != forgeapi.FamilyGitHub {
				t.Errorf("%s on GitHub refused for a missing permission = (retryable %v, status %d, family %v), want (false, %d, %v)",
					test.method, fe.Retryable, fe.Status, fe.Family, http.StatusForbidden, forgeapi.FamilyGitHub)
			}
			if strings.Contains(fe.Message, "Resource not accessible") || !strings.HasSuffix(fe.Message, strings.Join(test.needs, ", ")) {
				t.Errorf("%s on GitHub refused for a missing permission = message %q, want the library's words ending in %q", test.method, fe.Message, test.needs)
			}
		})
	}
}

// A GitHub 403 naming nothing the credential lacks stays the plain forbidden a role
// refusal answers. The permissions header rides every answer to a fine-grained actor,
// so beside any message but the permission refusal's it names nothing lacking.
func TestAGitHubRefusalNamingNothingLackingKeepsItsCell(t *testing.T) {
	for _, test := range []struct {
		header http.Header
		name   string
		method string
		body   string
		code   string
	}{
		{name: "no_header", method: "Client.Whoami", header: http.Header{}, body: githubResourceRefusal},
		{
			name: "a_classic_token_holding_an_accepted_scope", method: "Client.ListRepos", body: githubResourceRefusal,
			header: http.Header{"X-Oauth-Scopes": {"repo, workflow"}, "X-Accepted-Oauth-Scopes": {"public_repo, repo"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fe := forgeErrorOf(t, test.method, refusedOnWith(t, spec.GitHub, test.method, http.StatusForbidden, test.header, test.body))
			if fe.Kind != forgeapi.KindForbidden || fe.Code != test.code || len(fe.Needs) != 0 {
				t.Errorf("%s on GitHub answered 403 with %v = (%v, %q, Needs %q), want (%v, %q, nothing needed)",
					test.method, test.header, fe.Kind, fe.Code, fe.Needs, forgeapi.KindForbidden, test.code)
			}
		})
	}
}

// Gitea and Forgejo name a missing scope in message text only (neither swagger's
// APIError carries a machine-readable member), so their refusal names nothing needed,
// and the message carries none of that text.
// The message is Gitea's own (routers/api/v1/api.go, tokenRequiresScopes).
func TestAGiteaFamilyRefusalNamesNothingNeeded(t *testing.T) {
	const body = `{"message":"token does not have at least one of required scope(s), required=[write:repository], token scope=read:repository","url":"https://gitea.example/api/swagger"}`
	for _, p := range []spec.Product{spec.Gitea, spec.Forgejo} {
		t.Run(string(p), func(t *testing.T) {
			fe := forgeErrorOf(t, "Client.Whoami", refusedOn(t, p, "Client.Whoami", http.StatusForbidden, body))
			if fe.Kind != forgeapi.KindForbidden || fe.Code != "" || len(fe.Needs) != 0 {
				t.Errorf("Whoami on %s answered 403 = (%v, %q, Needs %q), want (%v, no code, nothing needed)", p, fe.Kind, fe.Code, fe.Needs, forgeapi.KindForbidden)
			}
			if fe.Message == "" || strings.Contains(fe.Message, "write:repository") {
				t.Errorf("Whoami on %s answered 403 = message %q, want the library's words and none of the instance's text", p, fe.Message)
			}
		})
	}
}

// grantServer refuses one REST route for a permission the credential lacks.
func grantServer(t *testing.T, refusedPath, permission string) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(sent{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query()})
		w.Header().Set("Content-Type", "application/json")
		witness(w.Header(), spec.GitLab)
		if r.Method != http.MethodGet || r.URL.Path != refusedPath {
			rec.miss(r.Method, r.URL.EscapedPath())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		if _, err := io.WriteString(w, fineGrainedRefusal(permission)); err != nil {
			t.Errorf("Setup: writing the refusal: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// grantOf reads the grant capabilities, failing the case where the accessor fails.
func grantOf(t *testing.T, client *forgeapi.Client) forgeapi.GrantCaps {
	t.Helper()
	caps := client
	got, err := guard(func() (any, error) { return caps.GrantCaps(t.Context()) })
	if err != nil {
		t.Fatalf("GrantCaps on GitLab = error %v, want the grant", err)
	}
	return got.(forgeapi.GrantCaps)
}

// Once a request on the connection is refused for a permission the credential
// lacks, the merge-state grant is unknown with that refusal as its evidence: GitLab
// checks the token's own permission before the owner's access.
func TestAGitLabScopeRefusalMakesTheMergeStateGrantUnknownWithItsEvidence(t *testing.T) {
	refusals := []struct {
		method     string
		path       string
		permission string
		need       string
	}{
		{method: "Client.Whoami", path: "/api/v4/user", permission: "[User: Read]", need: "User: Read"},
	}
	for _, refusal := range refusals {
		t.Run(refusal.method, func(t *testing.T) {
			requireEntry(t, spec.GitLab, "Client.GrantCaps")
			srv, rec := grantServer(t, refusal.path, refusal.permission)
			conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(spec.GitLab)}
			client, err := guard(func() (*forgeapi.Client, error) { return newClient(spec.GitLab, conn, offlineOptions(srv)...) })
			if err != nil {
				t.Fatalf("Setup: GitLab client: %v", err)
			}
			s := canonicalSubject(spec.GitLab)
			before := grantOf(t, client)
			if got := verdictOf(before.Support(forgeapi.CapReadMergeState)); got != forgeapi.SupportYes || evidenceOf(before.Support(forgeapi.CapReadMergeState)).Source != forgeapi.EvidenceDefault {
				t.Fatalf("Setup: GrantCaps before any refusal = (%v, evidence %+v), want %v by default",
					got, evidenceOf(before.Support(forgeapi.CapReadMergeState)), forgeapi.SupportYes)
			}

			refused, ok := operationFor(refusal.method)
			if !ok {
				t.Fatalf("Setup: the contract declares no case for %s", refusal.method)
			}
			_, refusedErr := guard(func() (any, error) { return refused.call(t.Context(), client, s) })
			if fe := forgeErrorOf(t, refusal.method, refusedErr); fe.Code != "scope_insufficient" {
				t.Errorf("%s on GitLab = code %q, want %q", refusal.method, fe.Code, "scope_insufficient")
			}
			sentBefore := rec.count()
			after := grantOf(t, client)

			if n := rec.count() - sentBefore; n != 0 {
				t.Errorf("GrantCaps after the refusal sent %d request(s), want 0: the accessor reads what the connection holds", n)
			}
			if got := verdictOf(after.Support(forgeapi.CapReadMergeState)); got != forgeapi.SupportUnknown {
				t.Errorf("GrantCaps after %s was refused for %s = %v, want %v", refusal.method, refusal.permission, got, forgeapi.SupportUnknown)
			}
			ev := evidenceOf(after.Support(forgeapi.CapReadMergeState))
			_, name, _ := strings.Cut(refusal.method, ".")
			if ev.Source != forgeapi.EvidenceResponseBody || !strings.Contains(ev.Detail, name) || !strings.Contains(ev.Detail, refusal.need) {
				t.Errorf("GrantCaps after the refusal = evidence {%q, %q}, want source %q with a detail naming %s and %s",
					ev.Source, ev.Detail, forgeapi.EvidenceResponseBody, name, refusal.need)
			}
			if misses := rec.misses(); len(misses) > 0 {
				t.Errorf("the connection sent request(s) this case's server does not answer: %v", misses)
			}
		})
	}
}

// An instance can echo the credential the request carried in any member of a
// refusal, so on every product the refusal the caller receives carries none of the
// instance's words and none of the token.
func TestARefusalEchoingTheCredentialCarriesNoneOfIt(t *testing.T) {
	const token = "conformance-placeholder"
	body := `{"message":"echoed credential: ` + token + `","error":"insufficient_scope","error_description":"` + token + ` lacks read_user"}`
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			fe := forgeErrorOf(t, "Client.Whoami", refusedOn(t, p, "Client.Whoami", http.StatusForbidden, body))
			for _, text := range []string{fe.Message, fe.Error()} {
				if strings.Contains(text, token) {
					t.Errorf("Whoami on %s refused with %q, want none of the token the request carried", p, text)
				}
			}
			if fe.Message == "" || strings.Contains(fe.Message, "echoed credential") || strings.Contains(fe.Message, "lacks read_user") {
				t.Errorf("Whoami on %s refused with message %q, want the library's words and none of the instance's", p, fe.Message)
			}
		})
	}
}
