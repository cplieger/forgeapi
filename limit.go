package forgeapi

import (
	"net/http"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/limits"
)

// Limit is what one answer says about its rate limits, read from that answer
// alone: each figure is the answer's own, on any answer, a success's included.
type Limit struct {
	// Reset is when the pool's window renews, whatever Remaining reads; the
	// zero time where absent or unreadable.
	Reset time.Time
	// Pool is the pool the answer names, as [Error.Pool] reads it: one of the
	// product's own pool names, empty where the answer names none or a name
	// the library does not list.
	Pool string
	// RetryAfter is the wait Retry-After asks for, zero where absent.
	RetryAfter time.Duration
	// PollInterval is the wait X-Poll-Interval asks for before the next read
	// of the same operation on the same repository, zero where absent; the
	// client holds that read for the whole interval with
	// [CodePollIntervalHeld].
	PollInterval time.Duration
	// Remaining is the pool's remaining figure; [BudgetRemainingUnknown]
	// where absent or unreadable. GitLab counts it for the whole period that its
	// administrator set, and Limit for a minute of it, so it can be above Limit
	// there: hold a count of your own against Limit, and not this one.
	Remaining int
	// Limit is the pool's whole limit, zero where absent.
	Limit int
	// Per is how long Limit counts, as the product documents it: an hour for
	// GitHub's REST and GraphQL requests and its audit log, a minute for its
	// search, and a minute at GitLab, which answers its quota for each minute
	// whatever period its administrator set. It is zero where Limit is, where
	// the answer names no pool the library lists, and where the product
	// documents no time, so look at it before you divide by it. Reset says when
	// the limit renews, which can be another time than Per after the last.
	Per time.Duration
	// Limited reports a rate limit: a 429 on every product; on GitHub a 403
	// carrying Retry-After, a remaining figure of 0 or the secondary-limit
	// message, and a GraphQL document's limit, at 200 too ([ReadLimit]); on
	// the Gitea family a 403 at a remaining figure of 0.
	Limited bool
	// Secondary reports a GitHub secondary limit: Limited, and the body's JSON
	// message member, or a GraphQL document's error, names a secondary rate
	// limit or the answer carries Retry-After.
	Secondary bool
}

// perOf is [Limit.Per] of a limit that p answers for pool
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api,
// https://docs.github.com/en/rest/search/search#rate-limit,
// https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/#response-headers).
func perOf(p limits.Product, pool string, limit int) time.Duration {
	switch {
	case limit <= 0:
	case p == limits.ProductGitLab, p == limits.ProductGitHub && (pool == "search" || pool == "code_search"):
		return time.Minute
	case p == limits.ProductGitHub && (pool == "core" || pool == limits.PoolGraphQL || pool == "audit_log"):
		return time.Hour
	}
	return 0
}

// ReadLimit reads one answer of product p from its status, header and body,
// as the client's own figures are read: GitHub's X-RateLimit-*
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api),
// GitLab's RateLimit-*
// (https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/#response-headers),
// Forgejo's RateLimit. A GitHub secondary-limit message is only the JSON
// message member naming one. A GitHub answer naming the graphql pool whose
// body is an envelope of errors and no data is read as a GraphQL document's,
// which GitHub answers a limit with at 200 too
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#exceeding-the-rate-limit).
// [ProductUnknown] reads nothing.
func ReadLimit(p Product, status int, h http.Header, body []byte) Limit {
	lp := limitsProduct(p)
	r, pool := limits.Read(lp, status, h, body)
	if lp == limits.ProductGitHub && pool == limits.PoolGraphQL {
		limits.ReadDocument(&r, status, h, body)
	}
	return Limit{
		Reset: limits.ResetAt(r.Reset), Pool: pool, RetryAfter: r.RetryAfter, PollInterval: r.PollInterval, Remaining: r.Remaining,
		Limit: r.Limit, Per: perOf(lp, pool, r.Limit), Limited: r.Limited, Secondary: r.Secondary,
	}
}

func limitsProduct(p Product) limits.Product {
	switch p {
	case ProductGitHubCom, ProductGHES:
		return limits.ProductGitHub
	case ProductGitLab:
		return limits.ProductGitLab
	case ProductGitea, ProductForgejo:
		return limits.ProductGitea
	case ProductUnknown:
	}
	return limits.ProductUnknown
}
