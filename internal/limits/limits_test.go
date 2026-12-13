package limits

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestTheBudgetSignalIsReadFromTheResponseHeaders holds the GitHub and GitLab
// readings to the headers each product sends on every answer, a refusal
// included, and to answering no figure where the answer carried none, which
// keeps the neutral value honest on a connection that has sent nothing.
func TestTheBudgetSignalIsReadFromTheResponseHeaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		product Product
		prefix  string
	}{
		{name: "github", product: ProductGitHub, prefix: "X-RateLimit-"},
		{name: "gitlab", product: ProductGitLab, prefix: "RateLimit-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := http.Header{}
			header.Set(tc.prefix+"Remaining", "4990")
			header.Set(tc.prefix+"Reset", "1790000000")
			if r, _ := Read(tc.product, http.StatusOK, header, nil); !r.Known || r.Remaining != 4990 || r.Reset != 1790000000 {
				t.Errorf("Read(the recorded headers) = %+v, want 4990 remaining and reset 1790000000", r)
			}
			if r, pool := Read(tc.product, http.StatusOK, http.Header{}, nil); r.Known || r.Remaining != RemainingUnknown || r.Reset != 0 || pool != "" {
				t.Errorf("Read(no headers) = %+v, %q, want no figure, no reset and no pool", r, pool)
			}
			alone := http.Header{}
			alone.Set(tc.prefix+"Reset", "1790000000")
			if r, _ := Read(tc.product, http.StatusOK, alone, nil); r.Known || r.Reset != 1790000000 {
				t.Errorf("Read(a reset alone) = %+v, want the reset and no remaining figure", r)
			}
		})
	}
}

// TestThePoolIsTheOneTheAnswerNames holds each product's pool reading to the
// headers it sends: GitHub's resource, GitLab's throttle, and the whole limit.
func TestThePoolIsTheOneTheAnswerNames(t *testing.T) {
	if r, pool := Read(ProductGitHub, http.StatusOK, http.Header{"X-Ratelimit-Resource": {"graphql"}, "X-Ratelimit-Limit": {"5000"}}, nil); pool != "graphql" || r.Limit != 5000 {
		t.Errorf("Read(GitHub) = %q, %d, want graphql and 5000", pool, r.Limit)
	}
	if r, pool := Read(ProductGitLab, http.StatusOK, http.Header{"Ratelimit-Name": {"burst_traffic_per_user_free_plan"}, "Ratelimit-Limit": {"100"}}, nil); pool != "burst_traffic_per_user_free_plan" || r.Limit != 100 {
		t.Errorf("Read(GitLab) = %q, %d, want burst_traffic_per_user_free_plan and 100", pool, r.Limit)
	}
	if r, _ := Read(ProductGitHub, http.StatusOK, http.Header{"X-Ratelimit-Limit": {"-3"}}, nil); r.Limit != 0 {
		t.Errorf("Read(a negative limit) = %d, want 0", r.Limit)
	}
}

// TestForgejoStatesItsWindowFromNow holds the Gitea family's reading to
// Forgejo's one RateLimit header, its window t seconds from the answer, and to
// no figure where the instance sends none, as Gitea does.
func TestForgejoStatesItsWindowFromNow(t *testing.T) {
	before := time.Now().Unix()
	r, pool := Read(ProductGitea, http.StatusOK, http.Header{"Ratelimit": {"r=12; t=60"}}, nil)
	if !r.Known || r.Remaining != 12 || pool != PoolService {
		t.Errorf("Read(r=12; t=60) = %+v, %q, want 12 remaining under %q", r, pool, PoolService)
	}
	if r.Reset <= before+60 || r.Reset > time.Now().Unix()+61 {
		t.Errorf("Read(r=12; t=60) reset = %d, want 60 s from %d rounded up to the second", r.Reset, before)
	}
	if r, _ := Read(ProductGitea, http.StatusOK, http.Header{"Ratelimit": {"r=x;t=60;junk"}}, nil); r.Known || r.Reset == 0 {
		t.Errorf("Read(an unreadable r) = %+v, want the window and no remaining figure", r)
	}
	if r, pool := Read(ProductGitea, http.StatusOK, http.Header{}, nil); r.Known || r.Reset != 0 || pool != "" {
		t.Errorf("Read(no header) = %+v, %q, want no figure and no pool", r, pool)
	}
}

// TestOnlyAProductsOwnPoolConstantsAreRead holds Constant and Read to each
// product's constants: a GitHub category is no GitLab throttle, and a label an
// instance's operator chose is no constant at all, so Read answers no name
// for it and marks the answer Unlisted.
func TestOnlyAProductsOwnPoolConstantsAreRead(t *testing.T) {
	named := map[Product]string{ProductGitHub: "X-Ratelimit-Resource", ProductGitLab: "Ratelimit-Name"}
	for _, c := range []struct {
		name string
		p    Product
		pool string
		want bool
	}{
		{"github_core", ProductGitHub, "core", true},
		{"github_graphql", ProductGitHub, "graphql", true},
		{"gitlab_files", ProductGitLab, "throttle_authenticated_files_api", true},
		{"gitlab_burst", ProductGitLab, "burst_traffic_per_user_free_plan", true},
		{"gitea_service", ProductGitea, PoolService, true},
		{"core_on_gitlab", ProductGitLab, "core", false},
		{"operator_label", ProductGitLab, "my_throttle", false},
		{"a_path", ProductGitHub, "/repos/acme/private", false},
		{"empty", ProductGitHub, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			want := ""
			if c.want {
				want = c.pool
			}
			if got := Constant(c.p, c.pool); got != want {
				t.Errorf("Constant(%v, %q) = %q, want %q", c.p, c.pool, got, want)
			}
			header, ok := named[c.p]
			if !ok {
				return
			}
			r, pool := Read(c.p, http.StatusOK, http.Header{header: {c.pool}}, nil)
			if pool != want || r.Unlisted != (c.pool != "" && !c.want) {
				t.Errorf("Read(%s: %q) = %q, Unlisted %t, want %q, Unlisted %t", header, c.pool, pool, r.Unlisted, want, c.pool != "" && !c.want)
			}
		})
	}
}

// TestALimitIsClassifiedPerProduct holds Limited and Secondary to each
// product's throttle: GitHub's 429, its 403 at zero remaining, with
// Retry-After or with the secondary message in the JSON message member alone;
// GitLab's 429; the Gitea family's 429 and 403 at zero remaining.
func TestALimitIsClassifiedPerProduct(t *testing.T) {
	zero := http.Header{"X-Ratelimit-Remaining": {"0"}}
	retry := http.Header{"Retry-After": {"30"}}
	secondary := []byte(`{"message":"You have exceeded a Secondary Rate Limit."}`)
	for _, tc := range []struct {
		name          string
		product       Product
		status        int
		header        http.Header
		body          []byte
		limited, secd bool
	}{
		{name: "github_429", product: ProductGitHub, status: http.StatusTooManyRequests, header: http.Header{}, limited: true},
		{name: "github_403_at_zero", product: ProductGitHub, status: http.StatusForbidden, header: zero, limited: true},
		{name: "github_403_retry_after", product: ProductGitHub, status: http.StatusForbidden, header: retry, limited: true, secd: true},
		{name: "github_403_secondary_message", product: ProductGitHub, status: http.StatusForbidden, header: http.Header{}, body: secondary, limited: true, secd: true},
		{name: "github_403_phrase_outside_json", product: ProductGitHub, status: http.StatusForbidden, header: http.Header{}, body: []byte("secondary rate limit")},
		{name: "github_403_phrase_outside_ascii", product: ProductGitHub, status: http.StatusForbidden, header: http.Header{}, body: []byte(`{"message":"You have exceeded a secondary rate l\u0130mit."}`)},
		{name: "github_403_permission", product: ProductGitHub, status: http.StatusForbidden, header: http.Header{"X-Ratelimit-Remaining": {"10"}}},
		{name: "github_200_at_zero", product: ProductGitHub, status: http.StatusOK, header: zero},
		{name: "gitlab_429", product: ProductGitLab, status: http.StatusTooManyRequests, header: http.Header{}, limited: true},
		{name: "gitlab_403", product: ProductGitLab, status: http.StatusForbidden, header: http.Header{"Ratelimit-Remaining": {"0"}}},
		{name: "gitea_429", product: ProductGitea, status: http.StatusTooManyRequests, header: http.Header{}, limited: true},
		{name: "gitea_403_at_zero", product: ProductGitea, status: http.StatusForbidden, header: http.Header{"Ratelimit": {"r=0;t=10"}}, limited: true},
		{name: "gitea_403_no_figure", product: ProductGitea, status: http.StatusForbidden, header: http.Header{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := Read(tc.product, tc.status, tc.header, tc.body)
			if r.Limited != tc.limited || r.Secondary != tc.secd {
				t.Errorf("Read = limited %t, secondary %t, want %t, %t", r.Limited, r.Secondary, tc.limited, tc.secd)
			}
		})
	}
	if r, _ := Read(ProductGitHub, http.StatusForbidden, retry, nil); r.RetryAfter != 30*time.Second {
		t.Errorf("Read(Retry-After: 30) = %v, want 30s", r.RetryAfter)
	}
}

// TestARefusedBodyIsUnreadNotAbsent holds refusalMessage to telling a body the
// decode refused, whose message is unknown, from one carrying none.
func TestARefusedBodyIsUnreadNotAbsent(t *testing.T) {
	if m, unread := refusalMessage([]byte(`{"message":"a","message":"b"}`)); m != "" || !unread {
		t.Errorf("refusalMessage(a repeated member) = %q, %t, want unread", m, unread)
	}
	if m, unread := refusalMessage([]byte("[" + strings.Repeat("1,", 100_000) + "1]")); m != "" || !unread {
		t.Errorf("refusalMessage(over the element bound) = %q, %t, want unread", m, unread)
	}
	if m, unread := refusalMessage([]byte(`{"message":"\ud800"}`)); m != "" || !unread {
		t.Errorf("refusalMessage(a lone surrogate) = %q, %t, want unread", m, unread)
	}
	if m, unread := refusalMessage([]byte("not json")); m != "" || unread {
		t.Errorf("refusalMessage(not JSON) = %q, %t, want absent", m, unread)
	}
	if m, unread := refusalMessage([]byte("403 Forbidden\n")); m != "" || unread {
		t.Errorf("refusalMessage(a text page opening with a number) = %q, %t, want absent", m, unread)
	}
	if m, unread := refusalMessage(nil); m != "" || unread {
		t.Errorf("refusalMessage(nil) = %q, %t, want absent", m, unread)
	}
	if m, _ := refusalMessage([]byte(`{"message":"Bad credentials"}`)); m != "Bad credentials" {
		t.Errorf("refusalMessage = %q, want Bad credentials", m)
	}
}

// TestDocumentLimitedReadsAThrottleAt200 holds a GitHub document answer of
// errors and no data at 200 to a limit only with throttle evidence: the
// secondary message, an error typed RATE_LIMITED, or the remaining figure at
// zero with no error typed as another class.
func TestDocumentLimitedReadsAThrottleAt200(t *testing.T) {
	zero := http.Header{"X-Ratelimit-Remaining": {"0"}}
	seven := http.Header{"X-Ratelimit-Remaining": {"7"}}
	untyped := []EnvelopeError{{Message: "API rate limit exceeded"}}
	for _, test := range []struct {
		header             http.Header
		name               string
		errs               []EnvelopeError
		status             int
		limited, secondary bool
	}{
		{name: "remaining_0", status: http.StatusOK, header: zero, errs: untyped, limited: true},
		{name: "the_secondary_message", status: http.StatusOK, header: http.Header{}, errs: []EnvelopeError{{Message: "You have exceeded a secondary rate limit."}}, limited: true, secondary: true},
		{name: "typed_rate_limited", status: http.StatusOK, header: seven, errs: []EnvelopeError{{Type: "RATE_LIMITED", Message: "API rate limit exceeded"}}, limited: true},
		{name: "typed_forbidden_at_0", status: http.StatusOK, header: zero, errs: []EnvelopeError{{Type: "FORBIDDEN", Message: "Resource not accessible"}}},
		{name: "remaining_7", status: http.StatusOK, header: seven, errs: untyped},
		{name: "a_502", status: http.StatusBadGateway, header: zero, errs: untyped},
	} {
		limited, secondary := DocumentLimited(test.status, test.header, test.errs)
		if limited != test.limited || secondary != test.secondary {
			t.Errorf("%s: DocumentLimited = %t, %t, want %t, %t", test.name, limited, secondary, test.limited, test.secondary)
		}
	}
}

// TestReadDocumentReadsOnlyAnEnvelopeOfErrorsAndNoData holds ReadDocument to
// the envelope DocumentLimited reads: errors beside data, no errors and a body
// that is no envelope leave the reading as Read left it.
func TestReadDocumentReadsOnlyAnEnvelopeOfErrorsAndNoData(t *testing.T) {
	typed := `"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]`
	for _, test := range []struct {
		name, body string
		limited    bool
	}{
		{"no_data", `{` + typed + `}`, true},
		{"null_data", `{"data":null,` + typed + `}`, true},
		{"data", `{"data":{"viewer":null},` + typed + `}`, false},
		{"no_errors", `{"data":null}`, false},
		{"no_envelope", `[1,2]`, false},
		{"no_body", ``, false},
	} {
		r, _ := Read(ProductGitHub, http.StatusOK, http.Header{}, []byte(test.body))
		ReadDocument(&r, http.StatusOK, http.Header{}, []byte(test.body))
		if r.Limited != test.limited {
			t.Errorf("%s: ReadDocument's Limited = %t, want %t", test.name, r.Limited, test.limited)
		}
	}
}

// TestResetAtIsUTCAndZeroForNone holds ResetAt to the zero time for 0 and an
// instant in UTC otherwise, so a reset carries no zone name an answer chose.
func TestResetAtIsUTCAndZeroForNone(t *testing.T) {
	if got := ResetAt(0); !got.IsZero() {
		t.Errorf("ResetAt(0) = %v, want the zero time", got)
	}
	if got := ResetAt(1790000000); got.Unix() != 1790000000 || got.Location() != time.UTC {
		t.Errorf("ResetAt(1790000000) = %v in %v, want that second in UTC", got, got.Location())
	}
}

// TestThePollIntervalIsReadWholeOnEveryProduct holds X-Poll-Interval to its
// stated seconds, unclamped, on every product, and to zero where it is absent,
// unreadable or not positive.
func TestThePollIntervalIsReadWholeOnEveryProduct(t *testing.T) {
	for _, p := range []Product{ProductGitHub, ProductGitLab, ProductGitea} {
		for raw, want := range map[string]time.Duration{
			"60": time.Minute, " 7200 ": 2 * time.Hour, "": 0, "0": 0, "-5": 0, "soon": 0, "1.5": 0,
		} {
			r, _ := Read(p, http.StatusOK, http.Header{"X-Poll-Interval": {raw}}, nil)
			if r.PollInterval != want {
				t.Errorf("product %d, X-Poll-Interval %q = %v, want %v", p, raw, r.PollInterval, want)
			}
		}
	}
}
