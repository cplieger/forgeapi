// Package giteatest is a fake Gitea or Forgejo instance, [Fake], and the
// family's rate-limit answers as cases: what [forgeapi.ReadLimit] reads from
// each and the kind a Gitea-family client's error answers it with. Every
// answer reproduces the products' own source at Gitea v1.27.3 (v28.4.0
// where a route arrived in 28) and Forgejo v17.0.3, cited by file and line.
package giteatest

import (
	"net/http"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// LimitCase is one answer the family gives and what each reader makes of
// it.
type LimitCase struct {
	// Header is the answer's whole header set.
	Header http.Header
	// Body is the answer's body.
	Body []byte
	// Name names the case, fit for a subtest name.
	Name string
	// Read is what [forgeapi.ReadLimit] answers and the facts the client's
	// *forgeapi.Error carries, with a zero Reset where ResetIn is set.
	Read forgeapi.Limit
	// ResetIn is the window the RateLimit header's t counts from the
	// answer, which a reader turns into Read's Reset as it reads; zero
	// where the answer states no window.
	ResetIn time.Duration
	// Status is the answer's HTTP status.
	Status int
	// Kind is what a Gitea-family client's *forgeapi.Error answers.
	Kind forgeapi.ErrorKind
}

// policy is the RateLimit-Policy codeberg.org's Forgejo answered with, as
// recorded on 2026-09-18: 5000 requests per 600 seconds under "baseline".
const policy = `"baseline";q=5000;w=600`

// LimitCases answers the family's rate-limit answers: Forgejo's 403 at no
// budget left in its RateLimit header, as codeberg.org answers one, any
// 429 with Retry-After, and two answers that are no limit, a 403 with
// budget left and a 401. Neither product's own server sends a budget
// header; an instance's proxy does, as codeberg.org's does.
func LimitCases() []LimitCase {
	limited := http.Header{}
	limited.Set("RateLimit", `"baseline";r=0;t=600`)
	limited.Set("RateLimit-Policy", policy)
	limited.Set("Content-Type", "application/json;charset=utf-8")
	left := http.Header{}
	left.Set("RateLimit", `"baseline";r=4990;t=600`)
	left.Set("RateLimit-Policy", policy)
	left.Set("Content-Type", "application/json;charset=utf-8")
	tooMany := http.Header{}
	tooMany.Set("Retry-After", "60")
	tooMany.Set("Content-Type", "text/plain; charset=utf-8")
	// gitea-src services/context/api.go:69-74 is the error body's shape.
	forbidden := []byte(`{"message":"token does not have at least one of required scope(s): [read:repository]","url":"/api/swagger"}`)
	return []LimitCase{
		{
			Name: "a_403_at_no_budget_left", Status: http.StatusForbidden, Header: limited, Body: forbidden,
			Read: forgeapi.Limit{Limited: true, Remaining: 0, Pool: "service"}, ResetIn: 600 * time.Second, Kind: forgeapi.KindRateLimited,
		},
		{
			Name: "a_429", Status: http.StatusTooManyRequests, Header: tooMany, Body: []byte("Too Many Requests\n"),
			Read: forgeapi.Limit{Limited: true, Remaining: forgeapi.BudgetRemainingUnknown, RetryAfter: time.Minute}, Kind: forgeapi.KindRateLimited,
		},
		{
			Name: "a_403_with_budget_left", Status: http.StatusForbidden, Header: left, Body: forbidden,
			Read: forgeapi.Limit{Remaining: 4990, Pool: "service"}, ResetIn: 600 * time.Second, Kind: forgeapi.KindForbidden,
		},
		{
			Name: "a_401", Status: http.StatusUnauthorized, Header: http.Header{"Content-Type": {"application/json;charset=utf-8"}},
			Body: []byte(`{"message":"token is required","url":"/api/swagger"}`),
			Read: forgeapi.Limit{Remaining: forgeapi.BudgetRemainingUnknown}, Kind: forgeapi.KindUnauthorized,
		},
	}
}
