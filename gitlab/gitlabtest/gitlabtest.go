// Package gitlabtest is a fake self-managed GitLab instance, [Fake], and
// GitLab's rate-limit answers as cases: what [forgeapi.ReadLimit] reads from
// each and the kind a GitLab client's error answers it with
// (https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/).
// Every answer reproduces GitLab's own source at v19.6.3-ee, cited by file
// and line.
package gitlabtest

import (
	"net/http"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// LimitCase is one answer GitLab gives and what each reader makes of it.
type LimitCase struct {
	// Header is the answer's whole header set.
	Header http.Header
	// Body is the answer's body.
	Body []byte
	// Name names the case, fit for a subtest name.
	Name string
	// Read is what [forgeapi.ReadLimit] answers and the facts the client's
	// *forgeapi.Error carries.
	Read forgeapi.Limit
	// Status is the answer's HTTP status.
	Status int
	// Kind is what a GitLab client's *forgeapi.Error answers.
	Kind forgeapi.ErrorKind
}

// throttle is the throttle every case names, gitlab.com's authenticated API
// one, and its per-minute limit.
const (
	throttle      = "throttle_authenticated_api"
	throttleLimit = 2000
)

// LimitCases answers GitLab's rate-limit answers as of now, each reset whole
// epoch seconds after now: Rack::Attack's 429 with its RateLimit-* set and
// Retry-After, the API's own 429 from an application limit with Retry-After
// alone, and two answers that are no limit, a 401 and a 403, carrying the
// throttle's figures.
func LimitCases(now time.Time) []LimitCase {
	reset := time.Unix(now.Add(40*time.Second).Unix(), 0).UTC()
	figures := func(observed, remaining int) http.Header {
		// gitlab-src lib/gitlab/rack_attack/request_throttle_data.rb:143-151.
		h := http.Header{}
		h.Set("RateLimit-Name", throttle)
		h.Set("RateLimit-Limit", strconv.Itoa(throttleLimit))
		h.Set("RateLimit-Observed", strconv.Itoa(observed))
		h.Set("RateLimit-Remaining", strconv.Itoa(remaining))
		h.Set("RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		return h
	}
	throttled := figures(throttleLimit+1, 0)
	// gitlab-src lib/gitlab/rack_attack/request_throttle_data.rb:163-170 and
	// the responder's text/plain body, lib/gitlab/rack_attack.rb:15-19,
	// lib/gitlab/throttle.rb:5,158-159.
	throttled.Set("Retry-After", "40")
	throttled.Set("RateLimit-ResetTime", reset.Format(http.TimeFormat))
	throttled.Set("Content-Type", "text/plain")
	application := http.Header{}
	// gitlab-src lib/api/helpers.rb:712-716: a minute's Retry-After and the
	// API's error body.
	application.Set("Retry-After", "60")
	application.Set("Content-Type", "application/json")
	unlimited := figures(1, throttleLimit-1)
	unlimited.Set("Content-Type", "application/json")
	read := func(limited bool, remaining int, retryAfter time.Duration) forgeapi.Limit {
		return forgeapi.Limit{Limited: limited, Remaining: remaining, Limit: throttleLimit, Per: time.Minute, Reset: reset, Pool: throttle, RetryAfter: retryAfter}
	}
	return []LimitCase{
		{
			Name: "a_throttled_request", Status: http.StatusTooManyRequests, Header: throttled, Body: []byte("Retry later\n"),
			Read: read(true, 0, 40*time.Second), Kind: forgeapi.KindRateLimited,
		},
		{
			Name: "an_application_limit", Status: http.StatusTooManyRequests, Header: application,
			Body: []byte(`{"message":"429 Too Many Requests"}`), Kind: forgeapi.KindRateLimited,
			Read: forgeapi.Limit{Limited: true, Remaining: forgeapi.BudgetRemainingUnknown, RetryAfter: time.Minute},
		},
		{
			Name: "a_401", Status: http.StatusUnauthorized, Header: unlimited, Body: []byte(`{"message":"401 Unauthorized"}`),
			Read: read(false, throttleLimit-1, 0), Kind: forgeapi.KindUnauthorized,
		},
		{
			Name: "a_403_that_is_no_limit", Status: http.StatusForbidden, Header: unlimited, Body: []byte(`{"message":"403 Forbidden"}`),
			Read: read(false, throttleLimit-1, 0), Kind: forgeapi.KindForbidden,
		},
	}
}
