package gitcred_test

import (
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/gitcred"
)

// redactCases are the cases a consumer's own git output redactor held, so
// Redact covers each of them.
var redactCases = []struct {
	name string
	in   string
	want string
}{
	{name: "empty", in: "", want: ""},
	{name: "no_credentials", in: "https://github.com/foo/bar.git", want: "https://github.com/foo/bar.git"},

	{name: "https_userinfo", in: "https://user:secret@github.com/repo.git", want: "https://github.com/repo.git"},
	{name: "http_token_only", in: "http://ghp_abc123@github.com/repo.git", want: "http://github.com/repo.git"},
	{name: "ssh_scheme_userinfo", in: "ssh://deploy:key@gitlab.com/repo.git", want: "ssh://gitlab.com/repo.git"},
	{name: "git_scheme_userinfo", in: "git://token@example.com/repo.git", want: "git://example.com/repo.git"},
	{name: "chained_userinfo", in: "http://a@b@c@host.com/path", want: "http://host.com/path"},
	{name: "long_chained_userinfo", in: "http://a@b@c@d@e@f@g@h@i@j@k@l@m@n@o@p@host/path", want: "http://host/path"},
	{name: "userinfo_behind_ignorable", in: "https:/\u200b/user:C4N4RY@host/r", want: "https:/\u200b/host/r"},

	{name: "query_token", in: "https://gitea.io/repo?token=abc123", want: "https://gitea.io/repo?token=[REDACTED]"},
	{name: "query_access_token", in: "https://host.com/r?access_token=xyz", want: "https://host.com/r?access_token=[REDACTED]"},
	{name: "query_private_token", in: "https://gl.io/r?private_token=secret", want: "https://gl.io/r?private_token=[REDACTED]"},
	{name: "query_api_key", in: "https://h.io/r?api_key=k1&other=v", want: "https://h.io/r?api_key=[REDACTED]&other=v"},
	{name: "query_apikey", in: "https://h.io/r?apikey=k2", want: "https://h.io/r?apikey=[REDACTED]"},

	{name: "auth_bearer", in: "Authorization: Bearer ghp_secret123", want: "Authorization: Bearer [REDACTED]"},
	{name: "auth_token", in: "authorization: token abc", want: "authorization: token [REDACTED]"},
	{name: "auth_basic", in: "Authorization: Basic dXNlcjpwYXNz", want: "Authorization: Basic [REDACTED]"},
	{name: "auth_multi_token_scheme", in: "Authorization: Digest user=a, response=r", want: "Authorization: [REDACTED]"},
	{name: "auth_quoted_label", in: `Authorization: "label" C4N4RY`, want: "Authorization: [REDACTED]"},
	{name: "auth_scheme_then_two_tokens", in: "Authorization: Bearer a C4N4RY", want: "Authorization: [REDACTED]"},
	{name: "auth_folded_value", in: "Authorization: x\r\n\tC4N4RY\nnext", want: "Authorization: [REDACTED]\nnext"},
	{name: "curl_trace_header", in: "=> Send header: Authorization: Basic eDp0b2s=\r\n", want: "=> Send header: Authorization: Basic [REDACTED]\r\n"},
	{name: "proxy_auth", in: "Proxy-Authorization: Basic cHJveHk=", want: "Proxy-Authorization: Basic [REDACTED]"},
	{name: "cookie", in: "Cookie: session=abc; csrf=def", want: "Cookie: [REDACTED]"},
	{name: "set_cookie", in: "< Set-Cookie: sid=abc; Path=/", want: "< Set-Cookie: [REDACTED]"},
	{name: "api_key_header", in: "remote: x-api-key: k3y", want: "remote: x-api-key: [REDACTED]"},
	{name: "token_header", in: "X-Gitlab-Token: glt-1", want: "X-Gitlab-Token: [REDACTED]"},
	{name: "secret_field", in: "client_secret=s3", want: "client_secret=[REDACTED]"},
	{name: "env_assignment", in: "KIRO_API_KEY=abc def", want: "KIRO_API_KEY=[REDACTED]"},
	{name: "full_width_name", in: "ＴＯＫＥＮ=abc", want: "ＴＯＫＥＮ=[REDACTED]"},
	{name: "ignorable_in_name", in: "pass\u200bword: hunter2", want: "pass\u200bword: [REDACTED]"},
	{
		name: "json_fields",
		in:   `{"x-api-key":"k\"1","authorization":"Bearer b1","note":"keep"}`,
		want: `{"x-api-key":"[REDACTED]","authorization":"Bearer [REDACTED]","note":"keep"}`,
	},
	{name: "json_nested", in: `{"credentials":{"user":"a","pass":"b"},"n":1}`, want: `{"credentials":"[REDACTED]","n":1}`},
	{name: "readable_names", in: "sort_key=3 token_count=4", want: "sort_key=3 token_count=4"},
	{name: "empty_header_value", in: "Authorization:\nnext", want: "Authorization:\nnext"},
	{name: "progress_untouched", in: "Receiving objects: 42% (21/50)", want: "Receiving objects: 42% (21/50)"},

	{name: "userinfo_and_query", in: "https://user:pw@host.com/r?token=s", want: "https://host.com/r?token=[REDACTED]"},
	{name: "userinfo_inside_message", in: "failed: https://user:pass@host.com/repo.git", want: "failed: https://host.com/repo.git"},
	{name: "already_scrubbed", in: "https://github.com/repo.git", want: "https://github.com/repo.git"},
	{name: "multi_line", in: "fatal: https://u:p@h/r\nAuthorization: token t\nok", want: "fatal: https://h/r\nAuthorization: token [REDACTED]\nok"},
}

func TestRedactCoversEachCase(t *testing.T) {
	t.Parallel()
	for _, tc := range redactCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := gitcred.Redact(tc.in); got != tc.want {
				t.Errorf("Redact(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

// FuzzRedact holds Redact's two promises on any text: a second call changes
// nothing, and no userinfo is left between a "://" and the next "/".
func FuzzRedact(f *testing.F) {
	for _, tc := range redactCases {
		f.Add(tc.in)
	}
	f.Add(`{"x-api-key":"k","authorization":"Digest d"}`)
	f.Add("Cookie: a=b\nProxy-Authorization: Basic x")
	f.Add("?token=secret&other=ok")
	f.Add(`token: "a\" b" c`)
	f.Add("secret=[a]{b}: c")
	f.Fuzz(func(t *testing.T, s string) {
		once := gitcred.Redact(s)
		if twice := gitcred.Redact(once); twice != once {
			t.Errorf("Redact is not idempotent: f(%q) = %q, f(f(x)) = %q", s, once, twice)
		}
		if _, rest, ok := strings.Cut(once, "://"); ok {
			if host, _, slash := strings.Cut(rest, "/"); slash && strings.Contains(host, "@") {
				t.Errorf("Redact(%q) = %q: userinfo remains between :// and /", s, once)
			}
		}
	})
}
