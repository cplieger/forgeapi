package forgeapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tokenSequence answers its tokens in turn, the last one from then on.
type tokenSequence struct {
	tokens []string
	calls  atomic.Int32
}

func (s *tokenSequence) Token(context.Context) (string, error) {
	n := int(s.calls.Add(1)) - 1
	return s.tokens[min(n, len(s.tokens)-1)], nil
}
func (*tokenSequence) Kind() CredKind   { return CredKindStatic }
func (*tokenSequence) State() CredState { return CredValid }

func tokens(t ...string) *tokenSequence { return &tokenSequence{tokens: t} }

const (
	githubProbeUser      = `{"id":42,"login":"example-user"}`
	githubProbeOrg       = `{"id":7,"login":"example","type":"Organization"}`
	githubProbeRepos     = `[{"id":3,"full_name":"example/example","private":true}]`
	githubOwnerRoute     = "GET /api/v3/users/example"
	githubOrgReposRoute  = "GET /api/v3/orgs/example/repos"
	githubUserReposRoute = "GET /api/v3/user/repos"
	githubProbePulls     = "GET /api/v3/repos/example/example/pulls"
	githubProbeIssues    = "GET /api/v3/repos/example/example/issues"
)

// githubReopen replaces h's client with one over the same instance holding src.
func githubReopen(t *testing.T, h *githubHarness, src CredentialSource) {
	t.Helper()
	in := h.instance
	client, err := githubOpen(&Connection{WebBaseURL: in.server.URL, Credential: src}, time.Now, in.own,
		WithWireTransport(in.server.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true))
	if err != nil {
		t.Fatalf("Setup: open: %v", err)
	}
	h.client, h.driver = &Client{d: client}, client
}

// gitlabReopen is githubReopen for GitLab.
func gitlabReopen(t *testing.T, h *gitlabHarness, src CredentialSource) {
	t.Helper()
	in := h.instance
	client, err := gitlabOpen(&Connection{WebBaseURL: in.server.URL, Credential: src}, time.Now, in.own,
		WithWireTransport(in.server.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true))
	if err != nil {
		t.Fatalf("Setup: open: %v", err)
	}
	h.client, h.driver = &Client{d: client}, client
}

func (in *gitlabInstance) arrived() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return slices.Clone(in.requests)
}

func TestTokenKindSpellings(t *testing.T) {
	want := map[TokenKind]string{
		TokenUnknown: "unknown", TokenClassic: "classic", TokenFineGrained: "fine_grained",
		TokenOAuth: "oauth", TokenAppUser: "app_user", TokenAppInstallation: "app_installation", TokenKind(99): "unknown",
	}
	for k, s := range want {
		if got := k.String(); got != s {
			t.Errorf("TokenKind(%d).String() = %q, want %q", int(k), got, s)
		}
	}
}

// TestGitHubWhoamiNamesTheTokenKindFromItsPrefix holds Account.Credential to
// GitHub's documented token formats, read with no request beyond the
// identity read's.
func TestGitHubWhoamiNamesTheTokenKindFromItsPrefix(t *testing.T) {
	cases := []struct {
		name, token string
		want        TokenKind
	}{
		{name: "classic", token: "ghp_placeholder", want: TokenClassic},
		{name: "fine_grained", token: "github_pat_placeholder", want: TokenFineGrained},
		{name: "oauth", token: "gho_placeholder", want: TokenOAuth},
		{name: "app_user", token: "ghu_placeholder", want: TokenAppUser},
		{name: "app_installation", token: "ghs_placeholder", want: TokenAppInstallation},
		{name: "no_known_prefix", token: "placeholder", want: TokenUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubUserRoute: githubProbeUser})
			githubReopen(t, h, tokens(tc.token))
			account, err := h.client.Whoami(t.Context())
			if err != nil {
				t.Fatalf("Whoami = %v", err)
			}
			if account.Credential != tc.want {
				t.Errorf("Whoami with %q = Credential %v, want %v", tc.token, account.Credential, tc.want)
			}
			if got := h.instance.arrived(); !slices.Equal(got, []string{githubVersionsRoute, githubUserRoute}) {
				t.Errorf("Whoami reached %v, want the versions read and the identity read only", got)
			}
		})
	}
}

func TestGitHubAClassicTokenAnswersTheProbeFromItsScopes(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubUserRoute: githubProbeUser})
	h.instance.answerHeaders(githubUserRoute, http.Header{"X-Oauth-Scopes": []string{"repo, workflow"}})
	githubReopen(t, h, tokens("ghp_placeholder"))
	grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", "repo", "contents:read"))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	if s, ev := grant.Holds("repo"); s != SupportYes || ev.Source != EvidenceResponseHeader {
		t.Errorf("Holds(repo) = (%v, %q), want yes from the scope header", s, ev.Source)
	}
	if s, _ := grant.Holds("contents:read"); s != SupportUnknown {
		t.Errorf("Holds(contents:read) = %v, want unknown: a scope may imply it", s)
	}
	if s, _ := grant.Reaches(); s != SupportUnknown {
		t.Errorf("Reaches = %v, want unknown: the scopes name no owner", s)
	}
	if got := h.instance.arrived(); !slices.Equal(got, []string{githubVersionsRoute, githubUserRoute}) {
		t.Errorf("GrantCaps reached %v, want no probe request", got)
	}
}

func TestGitHubEditingWhoamisScopesLeavesTheHeldGrant(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubUserRoute: githubProbeUser})
	h.instance.answerHeaders(githubUserRoute, http.Header{"X-Oauth-Scopes": []string{"repo"}})
	githubReopen(t, h, tokens("ghp_placeholder"))
	account, err := h.client.Whoami(t.Context())
	if err != nil || len(account.Scopes) != 1 {
		t.Fatalf("Whoami = %+v, %v, want the one stated scope", account, err)
	}
	account.Scopes[0] = "workflow"
	grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", "repo"))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	if s, _ := grant.Holds("repo"); s != SupportYes {
		t.Errorf("Holds(repo) after editing Whoami's scopes = %v, want yes", s)
	}
	if got := h.instance.arrived(); !slices.Equal(got, []string{githubVersionsRoute, githubUserRoute}) {
		t.Errorf("Whoami and GrantCaps reached %v, want one identity read", got)
	}
}

// TestGitHubAFineGrainedProbeReadsTheOwnerARepositoryAndEachPermission holds
// the probe's reads and verdicts: 2xx yes, a refusal no, a write level or a
// permission outside the table unknown with nothing sent.
func TestGitHubAFineGrainedProbeReadsTheOwnerARepositoryAndEachPermission(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		githubUserRoute: githubProbeUser, githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: githubProbeRepos,
		githubProbePulls: `[]`, githubProbeIssues: `{"message":"Resource not accessible by personal access token"}`,
	})
	h.instance.status(githubProbeIssues, http.StatusForbidden)
	h.instance.answerHeaders(githubProbeIssues, http.Header{"X-Accepted-Github-Permissions": {"issues=read"}})
	githubReopen(t, h, tokens("github_pat_placeholder"))
	grant, err := h.client.GrantCaps(t.Context(),
		WithProbe("example", "pull_requests:read", "issues:read", "contents:write", "unlisted:read", "pull_requests:read"))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	if s, ev := grant.Reaches(); s != SupportYes || ev.Source != EvidenceProbe {
		t.Errorf("Reaches = (%v, %q), want yes from the probe", s, ev.Source)
	}
	want := map[string]Support{"pull_requests:read": SupportYes, "issues:read": SupportNo, "contents:write": SupportUnknown, "unlisted:read": SupportUnknown}
	for need, w := range want {
		if s, _ := grant.Holds(need); s != w {
			t.Errorf("Holds(%s) = %v, want %v", need, s, w)
		}
	}
	wantRoutes := []string{githubVersionsRoute, githubUserRoute, githubOwnerRoute, githubOrgReposRoute, githubProbePulls, githubProbeIssues}
	if got := h.instance.arrived(); !slices.Equal(got, wantRoutes) {
		t.Errorf("GrantCaps reached %v, want %v: each permission read once", got, wantRoutes)
	}
	if q := h.instance.queries[githubOrgReposRoute]; q.Get("type") != "private" || q.Get("per_page") != "1" {
		t.Errorf("the repository page asked %v, want type=private and per_page=1", q)
	}
}

func TestGitHubAFineGrainedProbeOfItsOwnAccountListsItsOwnPrivateRepositories(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		githubUserRoute: githubProbeUser, "GET /api/v3/users/example-user": `{"id":42,"login":"example-user","type":"User"}`,
		githubUserReposRoute: githubProbeRepos, githubProbePulls: `[]`,
	})
	githubReopen(t, h, tokens("github_pat_placeholder"))
	grant, err := h.client.GrantCaps(t.Context(), WithProbe("example-user", "pull_requests:read"))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	if s, _ := grant.Reaches(); s != SupportYes {
		t.Errorf("Reaches = %v, want yes", s)
	}
	q := h.instance.queries[githubUserReposRoute]
	if q.Get("visibility") != "private" || q.Get("affiliation") != "owner" {
		t.Errorf("the own repositories page asked %v, want visibility=private and affiliation=owner", q)
	}
}

// A token's account equal to the probed user only under Unicode folding is
// another user, whose private repositories the own-account listing never
// reaches.
func TestGitHubAFineGrainedProbeOfAnAccountEqualOnlyUnderUnicodeFoldingIsAnotherUser(t *testing.T) {
	for owner, account := range map[string]string{"sam": "\u017Fam", "kiro": "\u212Airo"} {
		t.Run(owner, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				githubUserRoute:              `{"id":42,"login":"` + account + `"}`,
				"GET /api/v3/users/" + owner: `{"id":43,"login":"` + owner + `","type":"User"}`,
				githubUserReposRoute:         githubProbeRepos, githubProbePulls: `[]`,
			})
			githubReopen(t, h, tokens("github_pat_placeholder"))
			grant, err := h.client.GrantCaps(t.Context(), WithProbe(owner, "pull_requests:read"))
			if err != nil {
				t.Fatalf("GrantCaps = %v", err)
			}
			if s, _ := grant.Reaches(); s != SupportUnknown {
				t.Errorf("Reaches = %v, want unknown: the account is not the probed user", s)
			}
			if slices.Contains(h.instance.arrived(), githubUserReposRoute) {
				t.Errorf("the probe reached %v, want no own-account listing", h.instance.arrived())
			}
		})
	}
}

func TestGitHubAFineGrainedProbeThatCannotNameARepositoryReadsNoPermission(t *testing.T) {
	cases := []struct {
		name   string
		routes map[string]string
		status int
		want   Support
		sent   []string
	}{
		{
			name: "owner_unresolved", routes: map[string]string{githubOwnerRoute: `{"message":"Not Found"}`}, status: http.StatusNotFound,
			want: SupportNo, sent: []string{githubOwnerRoute},
		},
		{
			name: "another_user", routes: map[string]string{githubOwnerRoute: `{"id":8,"login":"example","type":"User"}`},
			want: SupportUnknown, sent: []string{githubOwnerRoute},
		},
		{
			name: "no_private_repository", routes: map[string]string{githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: `[]`},
			want: SupportUnknown, sent: []string{githubOwnerRoute, githubOrgReposRoute},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			routes := map[string]string{githubUserRoute: githubProbeUser}
			maps.Copy(routes, tc.routes)
			h := githubNewHarness(t, routes)
			if tc.status != 0 {
				h.instance.status(githubOwnerRoute, tc.status)
			}
			githubReopen(t, h, tokens("github_pat_placeholder"))
			grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", "pull_requests:read"))
			if err != nil {
				t.Fatalf("GrantCaps = %v", err)
			}
			if s, _ := grant.Reaches(); s != tc.want {
				t.Errorf("Reaches = %v, want %v", s, tc.want)
			}
			if s, _ := grant.Holds("pull_requests:read"); s != SupportUnknown {
				t.Errorf("Holds = %v, want unknown with no repository to read against", s)
			}
			if got := h.instance.arrived()[2:]; !slices.Equal(got, tc.sent) {
				t.Errorf("the probe reached %v, want %v", got, tc.sent)
			}
		})
	}
}

func TestGitHubAPermissionRouteAnsweringNotFoundIsUnknown(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		githubUserRoute: githubProbeUser, githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: githubProbeRepos,
		githubProbeIssues: `{"message":"Not Found"}`,
	})
	h.instance.status(githubProbeIssues, http.StatusNotFound)
	githubReopen(t, h, tokens("github_pat_placeholder"))
	grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", "issues:read"))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	if s, _ := grant.Holds("issues:read"); s != SupportUnknown {
		t.Errorf("Holds(issues:read) after a 404 = %v, want unknown", s)
	}
}

// A 403 is "no" only where GitHub names the permission the token lacks: code
// scanning refuses a private repository without Advanced Security to a token
// holding security_events:read, and a token that cannot read a permission
// must never be told so from that refusal.
func TestGitHubAPermissionRouteRefusedWithoutNamingAPermissionIsUnknown(t *testing.T) {
	const scanning = "GET /api/v3/repos/example/example/code-scanning/alerts"
	cases := []struct {
		name   string
		body   string
		header http.Header
		want   Support
	}{
		{
			name: "a_feature_refusal", body: `{"message":"Advanced Security must be enabled for this repository to use code scanning."}`,
			header: http.Header{"X-Accepted-Github-Permissions": {"security_events=read"}}, want: SupportUnknown,
		},
		{name: "a_refusal_naming_no_permission", body: `{"message":"Resource not accessible by personal access token"}`, want: SupportUnknown},
		{
			name: "a_refusal_naming_the_permission", body: `{"message":"Resource not accessible by personal access token"}`,
			header: http.Header{"X-Accepted-Github-Permissions": {"security_events=read"}}, want: SupportNo,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				githubUserRoute: githubProbeUser, githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: githubProbeRepos, scanning: tc.body,
			})
			h.instance.status(scanning, http.StatusForbidden)
			if tc.header != nil {
				h.instance.answerHeaders(scanning, tc.header)
			}
			githubReopen(t, h, tokens("github_pat_placeholder"))
			grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", "security_events:read"))
			if err != nil {
				t.Fatalf("GrantCaps = %v", err)
			}
			if s, ev := grant.Holds("security_events:read"); s != tc.want || ev.Source != EvidenceProbe || ev.Detail == "" {
				t.Errorf("Holds(security_events:read) = (%v, %+v), want %v from the probe with its reason", s, ev, tc.want)
			}
		})
	}
}

// failingAfter answers its token for the first calls, then fails with err.
type failingAfter struct {
	err   error
	calls atomic.Int32
	after int32
}

func (s *failingAfter) Token(context.Context) (string, error) {
	if s.calls.Add(1) > s.after {
		return "", s.err
	}
	return "github_pat_placeholder", nil
}
func (*failingAfter) Kind() CredKind   { return CredKindStatic }
func (*failingAfter) State() CredState { return CredValid }

// A source's failure during the probe is the call's error, never the forge's
// answer about the owner or the permission, whatever code the source states.
func TestGitHubASourceFailureDuringTheProbeIsTheCallsError(t *testing.T) {
	cases := []struct {
		name  string
		code  string
		after int32
		sent  []string
	}{
		{name: "on_the_owner_read", code: CodeOwnerUnresolved, after: 2, sent: []string{githubVersionsRoute, githubUserRoute}},
		{name: "on_the_permission_read", code: CodeScopeInsufficient, after: 4, sent: []string{githubVersionsRoute, githubUserRoute, githubOwnerRoute, githubOrgReposRoute}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				githubUserRoute: githubProbeUser, githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: githubProbeRepos, githubProbeIssues: `[]`,
			})
			githubReopen(t, h, &failingAfter{err: &Error{Code: tc.code, Kind: KindForbidden}, after: tc.after})
			_, err := h.client.GrantCaps(t.Context(), WithProbe("example", "issues:read"))
			if fe, ok := errors.AsType[*Error](err); !ok || !fe.Source || fe.Code != tc.code || fe.Status != 0 {
				t.Fatalf("GrantCaps = %#v, want the source's %s failure", err, tc.code)
			}
			if got := h.instance.arrived(); !slices.Equal(got, tc.sent) {
				t.Errorf("the probe reached %v, want %v", got, tc.sent)
			}
		})
	}
}

// TestTheGrantIsHeldForTheClientsLife: after a GrantCaps on one token, the
// source answers another; the second GrantCaps answers the held grant with no
// request, and the next request-sending call answers CodeReconnectRequired.
func TestTheGrantIsHeldForTheClientsLife(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubUserRoute: githubProbeUser})
	// The versions read and the identity read each ask for the first token.
	githubReopen(t, h, tokens("ghp_first", "ghp_first", "ghp_second"))
	if _, err := h.client.GrantCaps(t.Context()); err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	before := h.instance.count()
	grant, err := h.client.GrantCaps(t.Context())
	if err != nil {
		t.Fatalf("the second GrantCaps = %v, want the held grant", err)
	}
	if s, _ := grant.Support(CapReadMergeState); s != SupportYes || h.instance.count() != before {
		t.Errorf("the second GrantCaps = %v after %d request(s), want the held yes and none", s, h.instance.count()-before)
	}
	_, err = h.client.Whoami(t.Context())
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != CodeReconnectRequired {
		t.Errorf("Whoami after the token changed = %v, want %q", err, CodeReconnectRequired)
	}
}

func TestWithProbeRefusesAnEmptyOwnerOrPermissionUnsent(t *testing.T) {
	cases := map[string]GrantOption{
		"empty_owner":      WithProbe("", "contents:read"),
		"empty_permission": WithProbe("example", "contents:read", ""),
	}
	for name, opt := range cases {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubUserRoute: githubProbeUser})
			_, err := h.client.GrantCaps(t.Context(), opt)
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != CodeRequestInvalid {
				t.Errorf("GrantCaps = %v, want %q", err, CodeRequestInvalid)
			}
			if n := h.instance.count(); n != 0 {
				t.Errorf("GrantCaps sent %d request(s), want 0", n)
			}
		})
	}
}

func TestGitHubAProbeOwnerOutsideTheLoginFormIsRefused(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubUserRoute: githubProbeUser})
	githubReopen(t, h, tokens("github_pat_placeholder"))
	_, err := h.client.GrantCaps(t.Context(), WithProbe("../example", "contents:read"))
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != CodeListOwnerInvalid {
		t.Errorf("GrantCaps = %v, want %q", err, CodeListOwnerInvalid)
	}
	if got := h.instance.arrived(); slices.Contains(got, "GET /api/v3/users/../example") {
		t.Errorf("GrantCaps reached %v, want no owner read", got)
	}
}

func TestGiteaWhoamiIsClassicAndTheProbeIsUnknownUnsent(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{"GET /api/v1/user": giteaUserBody})
	account, err := h.client.Whoami(t.Context())
	if err != nil {
		t.Fatalf("Whoami = %v", err)
	}
	if account.Credential != TokenClassic {
		t.Errorf("Whoami = Credential %v, want %v", account.Credential, TokenClassic)
	}
	before := len(h.instance.arrived())
	grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", "contents:read"))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	reach, _ := grant.Reaches()
	holds, _ := grant.Holds("contents:read")
	if reach != SupportUnknown || holds != SupportUnknown {
		t.Errorf("GrantCaps WithProbe = reach %v, holds %v, want both unknown", reach, holds)
	}
	if n := len(h.instance.arrived()) - before; n != 0 {
		t.Errorf("GrantCaps WithProbe sent %d request(s), want 0", n)
	}
}

const (
	gitlabTokenRoute = "GET /api/v4/personal_access_tokens/self"
	gitlabUserRoute  = "GET /api/v4/user"
)

// TestGitLabWhoamiReadsAPersonalTokensKindOnce holds Account.Credential on
// GitLab: the token route read once per client for a glpat- token, its
// granular flag and refusals mapped, and no read for any other token.
func TestGitLabWhoamiReadsAPersonalTokensKindOnce(t *testing.T) {
	cases := []struct {
		name, token, body string
		status            int
		want              TokenKind
		reads             int
	}{
		{name: "legacy", token: "glpat-placeholder", body: `{"scopes":["api"],"granular":false}`, want: TokenClassic, reads: 1},
		{name: "granular", token: "glpat-placeholder", body: `{"scopes":[],"granular":true}`, want: TokenFineGrained, reads: 1},
		{name: "granular_without_self_read", token: "glpat-placeholder", body: `{"message":"403 Forbidden"}`, status: http.StatusForbidden, want: TokenFineGrained, reads: 1},
		{name: "not_a_personal_token", token: "glpat-placeholder", body: `{"message":"400 Bad request"}`, status: http.StatusBadRequest, want: TokenUnknown, reads: 1},
		{name: "not_found", token: "glpat-placeholder", body: `{"message":"404 Not Found"}`, status: http.StatusNotFound, want: TokenUnknown, reads: 1},
		{name: "no_personal_prefix", token: "oauth-placeholder", body: `{}`, want: TokenUnknown, reads: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: `{"id":42,"username":"example-user"}`, gitlabTokenRoute: tc.body})
			if tc.status != 0 {
				h.instance.status(gitlabTokenRoute, tc.status)
			}
			gitlabReopen(t, h, tokens(tc.token))
			for range 2 {
				account, err := h.client.Whoami(t.Context())
				if err != nil {
					t.Fatalf("Whoami = %v", err)
				}
				if account.Credential != tc.want {
					t.Errorf("Whoami = Credential %v, want %v", account.Credential, tc.want)
				}
			}
			reads := 0
			for _, r := range h.instance.arrived() {
				if r == gitlabTokenRoute {
					reads++
				}
			}
			if reads != tc.reads {
				t.Errorf("two Whoami calls read the token route %d time(s), want %d", reads, tc.reads)
			}
		})
	}
}

func TestGitLabAnUnexpectedTokenRouteFailureFailsWhoami(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: `{"id":42,"username":"example-user"}`, gitlabTokenRoute: `{"message":"401 Unauthorized"}`})
	h.instance.status(gitlabTokenRoute, http.StatusUnauthorized)
	gitlabReopen(t, h, tokens("glpat-placeholder"))
	if _, err := h.client.Whoami(t.Context()); err == nil {
		t.Error("Whoami after the token route answered 401 = nil, want the 401's error")
	}
}

func TestGitLabTheProbeAnswersFromTheTokenRoute(t *testing.T) {
	cases := []struct {
		name, body string
		held       string
		unknown    string
	}{
		{name: "legacy_scopes", body: `{"scopes":["api","read_user"],"granular":false}`, held: "api", unknown: "read_api"},
		{name: "granular_permissions", body: `{"scopes":[],"granular":true,"granular_scopes":[{"access":"all_memberships","permissions":["read_job"],"project_id":null,"group_id":null}]}`, held: "read_job", unknown: "read_code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabUserRoute: `{"id":42,"username":"example-user"}`, gitlabTokenRoute: tc.body})
			gitlabReopen(t, h, tokens("glpat-placeholder"))
			grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", tc.held, tc.unknown))
			if err != nil {
				t.Fatalf("GrantCaps = %v", err)
			}
			if s, ev := grant.Holds(tc.held); s != SupportYes || ev.Source != EvidenceMetadata {
				t.Errorf("Holds(%s) = (%v, %q), want yes from the token route", tc.held, s, ev.Source)
			}
			if s, _ := grant.Holds(tc.unknown); s != SupportUnknown {
				t.Errorf("Holds(%s) = %v, want unknown", tc.unknown, s)
			}
			if s, _ := grant.Reaches(); s != SupportUnknown {
				t.Errorf("Reaches = %v, want unknown", s)
			}
			if _, err := h.client.GrantCaps(t.Context(), WithProbe("example", tc.held)); err != nil {
				t.Fatalf("the second GrantCaps = %v", err)
			}
			if _, err := h.client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v", err)
			}
			if got := h.instance.arrived(); !slices.Equal(got, []string{gitlabTokenRoute, gitlabUserRoute}) {
				t.Errorf("two GrantCaps then Whoami reached %v, want the token route once", got)
			}
		})
	}
}

// TestGitLabAGranularPermissionHoldsAtItsBoundary holds each granular entry's
// permissions to the boundary it names (GitLab v19.5.0-ee granular_scope.rb
// applicable_to_boundary?): an every-membership entry's are held, one at any
// other boundary is unknown, never no.
func TestGitLabAGranularPermissionHoldsAtItsBoundary(t *testing.T) {
	const need = "read_job"
	entry := func(access, ids string) string {
		return `{"access":"` + access + `","permissions":["` + need + `"],` + ids + `}`
	}
	const noIDs = `"project_id":null,"group_id":null`
	granular := func(entries ...string) string {
		return `{"scopes":[],"granular":true,"granular_scopes":[` + strings.Join(entries, ",") + `]}`
	}
	cases := []struct {
		name, body string
		want       Support
		boundary   string
	}{
		{name: "a_legacy_token", body: `{"scopes":["` + need + `"],"granular":false}`, want: SupportYes},
		{name: "every_membership", body: granular(entry("all_memberships", noIDs)), want: SupportYes},
		{name: "the_user", body: granular(entry("user", noIDs)), want: SupportUnknown, boundary: "the user's own account"},
		{name: "the_instance", body: granular(entry("instance", noIDs)), want: SupportUnknown, boundary: "the instance itself"},
		{name: "a_selected_project", body: granular(entry("selected_memberships", `"project_id":6,"group_id":null`)), want: SupportUnknown, boundary: "selected projects or groups"},
		{name: "a_selected_group", body: granular(entry("selected_memberships", `"project_id":null,"group_id":7`)), want: SupportUnknown, boundary: "selected projects or groups"},
		{name: "the_personal_projects", body: granular(entry("personal_projects", noIDs)), want: SupportUnknown, boundary: "the user's personal projects"},
		{name: "an_access_kind_not_documented", body: granular(entry("another", noIDs)), want: SupportUnknown},
		{name: "a_selected_project_then_every_membership", body: granular(entry("selected_memberships", `"project_id":6,"group_id":null`), entry("all_memberships", noIDs)), want: SupportYes},
		{name: "every_membership_then_a_selected_project", body: granular(entry("all_memberships", noIDs), entry("selected_memberships", `"project_id":6,"group_id":null`)), want: SupportYes},
		{name: "the_instance_then_every_membership", body: granular(entry("instance", noIDs), entry("all_memberships", noIDs)), want: SupportYes},
		{name: "a_19_4_answer_with_neither", body: `{"scopes":[],"granular":true}`, want: SupportUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabTokenRoute: tc.body})
			gitlabReopen(t, h, tokens("glpat-placeholder"))
			grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", need))
			if err != nil {
				t.Fatalf("GrantCaps = %v", err)
			}
			s, ev := grant.Holds(need)
			if s != tc.want || ev.Source != EvidenceMetadata {
				t.Errorf("Holds(%s) = (%v, %v), want (%v, metadata)", need, s, ev.Source, tc.want)
			}
			if tc.boundary != "" && !strings.Contains(ev.Detail, "granted only at "+tc.boundary+",") {
				t.Errorf("Holds(%s) evidence = %q, want it to name the boundary %q", need, ev.Detail, tc.boundary)
			}
			if tc.boundary == "" && strings.Contains(ev.Detail, "granted only at") {
				t.Errorf("Holds(%s) evidence = %q, want no boundary named", need, ev.Detail)
			}
		})
	}
}

// TestGitLabAGrantTheTokenRouteDoesNotStateIsNeverNo holds a GitLab token
// whose route states read_api alone: every write grant answers unknown with
// evidence saying it was not stated, never no, and the stated one yes.
func TestGitLabAGrantTheTokenRouteDoesNotStateIsNeverNo(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabTokenRoute: `{"scopes":["read_api"],"granular":false}`})
	gitlabReopen(t, h, tokens("glpat-placeholder"))
	writes := []string{"api", "write_repository", "write_registry"}
	grant, err := h.client.GrantCaps(t.Context(), WithProbe("example", append([]string{"read_api"}, writes...)...))
	if err != nil {
		t.Fatalf("GrantCaps = %v", err)
	}
	if s, _ := grant.Holds("read_api"); s != SupportYes {
		t.Errorf("Holds(read_api) = %v, want yes: the route states it", s)
	}
	for _, w := range writes {
		s, ev := grant.Holds(w)
		if s != SupportUnknown {
			t.Errorf("Holds(%s) = %v, want unknown: an unstated grant is never no", w, s)
		}
		if !strings.Contains(ev.Detail, "not stated") {
			t.Errorf("Holds(%s) evidence = %q, want it to say the grant was not stated", w, ev.Detail)
		}
	}
}
