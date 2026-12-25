// Package limits reads each product's rate-limit figures off one answer, for
// the transport, which reads every answer through it, and the root's
// published reading.
package limits

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/core/jsonx"
	"github.com/cplieger/go/core/link"
	"github.com/cplieger/go/outbound/httpclient"
)

// Product is the product an answer came from. Its members are in the
// transport's Product order, so a transport product converts to its twin.
type Product int

// The Product members.
const (
	ProductUnknown Product = iota
	ProductGitHub
	ProductGitLab
	ProductGitea
)

// RemainingUnknown is the remaining figure of an answer that states none.
const RemainingUnknown = -1

// PoolService is the Gitea family's one pool, the whole service: its figure,
// Forgejo's RateLimit or an instance proxy's, names none.
const PoolService = "service"

// PoolGraphQL is the pool every GitHub GraphQL answer names
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#checking-the-status-of-your-primary-rate-limit).
const PoolGraphQL = "graphql"

// knownPools is each product's pool constants, the only names a row's pool
// is refined to or an attempt is charged to. GitHub's are the categories of
// GET /rate_limit
// (https://docs.github.com/en/rest/rate-limit/rate-limit#get-rate-limit-status-for-the-authenticated-user);
// GitLab's the throttles its rate limiter names
// (https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/)
// and gitlab.com's measured project-listing burst limit.
var knownPools = map[Product][]string{
	ProductGitHub: {
		"core", "search", "code_search", PoolGraphQL, "integration_manifest", "source_import",
		"code_scanning_upload", "code_scanning_autofix", "actions_runner_registration", "scim",
		"dependency_snapshots", "dependency_sbom", "audit_log", "audit_log_streaming",
	},
	ProductGitLab: {
		"throttle_authenticated_api", "throttle_unauthenticated_api",
		"throttle_authenticated_web", "throttle_unauthenticated_web",
		"throttle_authenticated_protected_paths_api", "throttle_authenticated_protected_paths_web",
		"throttle_unauthenticated_protected_paths",
		"throttle_authenticated_packages_api", "throttle_unauthenticated_packages_api",
		"throttle_authenticated_files_api", "throttle_unauthenticated_files_api",
		"throttle_authenticated_deprecated_api", "throttle_unauthenticated_deprecated_api",
		"throttle_authenticated_git_lfs", "throttle_authenticated_git_http", "throttle_unauthenticated_git_http",
		"burst_traffic_per_user_free_plan",
	},
	ProductGitea: {PoolService},
}

// Constant is p's pool constant spelled name, empty where p has none. It
// answers the library's own string, never name.
func Constant(p Product, name string) string {
	if i := slices.Index(knownPools[p], name); i >= 0 {
		return knownPools[p][i]
	}
	return ""
}

// secondaryTerm is the phrase GitHub's secondary-limit message carries, whose
// wording past it varies
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit).
const secondaryTerm = "secondary rate limit"

// Reading is one answer's rate-limit figures. It holds numbers and booleans
// only, the reset as Unix seconds, so nothing in it carries the answer's text.
type Reading struct {
	// Remaining is the remaining figure of the pool the answer drew on,
	// [RemainingUnknown] where the answer states none.
	Remaining int
	// Limit is that pool's whole limit, zero where the answer states none.
	Limit int
	// Reset is the instant the pool's window renews, as Unix seconds, read
	// whatever Remaining reads, 0 where the answer states none.
	Reset int64
	// RetryAfter is the wait Retry-After asks for, zero where absent.
	RetryAfter time.Duration
	// PollInterval is the wait X-Poll-Interval asks for before the next read
	// of the same operation on the same repository, whole and unclamped, zero
	// where absent
	// (https://docs.github.com/en/rest/activity/events#about-github-events).
	PollInterval time.Duration
	// Known reports that the answer stated a remaining figure.
	Known bool
	// Limited reports a refusal that is the product's quota rather than a
	// permission.
	Limited bool
	// Secondary reports a GitHub secondary limit.
	Secondary bool
	// Unlisted reports an answer naming a pool that is none of the
	// product's constants, whose name [Read] never answers.
	Unlisted bool
}

// Read reads one answer's figures from its status, header and body, and the
// pool it drew on as the product's constant ([Constant]): empty where the
// answer names none or names another ([Reading.Unlisted]), and [PoolService]
// for a Gitea-family answer stating a figure. GitHub states X-RateLimit-*
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api),
// GitLab RateLimit-*
// (https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/#response-headers),
// and the Gitea family whatever the instance's proxy sets ([readForgejo]).
func Read(p Product, status int, header http.Header, body []byte) (r Reading, pool string) {
	r = Reading{Remaining: RemainingUnknown, RetryAfter: httpclient.ParseRetryAfterResponse(&http.Response{Header: header})}
	if seconds, err := strconv.ParseInt(strings.TrimSpace(header.Get("X-Poll-Interval")), 10, 64); err == nil && seconds > 0 {
		r.PollInterval = time.Duration(min(seconds, math.MaxInt64/int64(time.Second))) * time.Second
	}
	switch p {
	case ProductGitHub:
		readHeaders(&r, header, "X-RateLimit-")
		pool = strings.TrimSpace(header.Get("X-RateLimit-Resource"))
		said := false
		if status == http.StatusForbidden || status == http.StatusTooManyRequests {
			message, _ := refusalMessage(body)
			said = SecondaryMessage(message)
		}
		r.Limited, r.Secondary = isLimited(status, &r, header, said), isSecondary(status, header, said)
	case ProductGitLab:
		readHeaders(&r, header, "RateLimit-")
		pool = strings.TrimSpace(header.Get("RateLimit-Name"))
		r.Limited = status == http.StatusTooManyRequests
	case ProductGitea:
		readForgejo(&r, header.Get("RateLimit"))
		r.Limited = status == http.StatusTooManyRequests || (status == http.StatusForbidden && r.Known && r.Remaining <= 0)
		if r.Known || r.Limit > 0 {
			pool = PoolService
		}
	case ProductUnknown:
	}
	if named := pool; named != "" {
		pool = Constant(p, named)
		r.Unlisted = pool == ""
	}
	return r, pool
}

// readHeaders reads the Remaining, Reset and Limit figures named by prefix.
func readHeaders(r *Reading, header http.Header, prefix string) {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(header.Get(prefix+"Reset")), 10, 64); err == nil {
		r.Reset = seconds
	}
	if remaining, err := strconv.Atoi(strings.TrimSpace(header.Get(prefix + "Remaining"))); err == nil {
		r.Remaining, r.Known = remaining, true
	}
	if limit, err := strconv.Atoi(strings.TrimSpace(header.Get(prefix + "Limit"))); err == nil && limit >= 0 {
		r.Limit = limit
	}
}

// readForgejo reads Forgejo's RateLimit header, "r=<remaining>;t=<seconds>",
// as measured on Codeberg; Gitea sends none. The window is rounded up to the
// whole second, so a hold read from it never lifts before the forge's.
func readForgejo(r *Reading, raw string) {
	for part := range strings.SplitSeq(raw, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		switch key {
		case "r":
			r.Remaining, r.Known = n, true
		case "t":
			at := time.Now().Add(time.Duration(n) * time.Second)
			r.Reset = at.Unix()
			if at.Nanosecond() > 0 {
				r.Reset++
			}
		}
	}
}

// ResetAt is the instant sec Unix seconds names, in UTC, and the zero time for
// 0, so a reset carries no zone name an answer chose.
func ResetAt(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

// MaxValues is the most values and names one answer may hold. A page of 25
// GitHub releases with 68 files each has about 110,000.
const MaxValues = 300_000

// DecodeRefused reports whether err is this library refusing body, a whole
// JSON object or list, for a repeated member, too many values, data after it
// or text that is not Unicode: what a resend is answered with again. A body
// that is cut off or is not the destination's shape is never refused, nor is a
// text page, even one that begins as a number ("404 page not found"): its
// status says what it is.
func DecodeRefused(body []byte, err error) bool {
	if err == nil || !jsonForm(body) {
		return false
	}
	if _, shape := errors.AsType[*json.SemanticError](err); shape {
		return false
	}
	_, whole := jsontext.NewDecoder(bytes.NewReader(body), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)).ReadValue()
	return whole == nil
}

// jsonForm reports whether body's first byte past JSON's whitespace opens an
// object or a list.
func jsonForm(body []byte) bool {
	rest := bytes.TrimLeft(body, " \t\r\n")
	return len(rest) > 0 && (rest[0] == '{' || rest[0] == '[')
}

// refusalMessage is the message member of a GitHub refusal's JSON body, empty where
// the body carries none or is not JSON. It is GitHub's text, so a caller
// quotes it before showing it. unread reports a body [DecodeRefused] names,
// whose message is unknown rather than absent: a 403 its status and header do
// not settle may still be a secondary limit.
func refusalMessage(body []byte) (message string, unread bool) {
	if len(body) == 0 {
		return "", false
	}
	var refusal struct {
		Message string `json:"message"`
	}
	if err := jsonx.Unmarshal(body, &refusal, MaxValues); err != nil {
		return "", DecodeRefused(body, err)
	}
	return refusal.Message, false
}

// SecondaryMessage reports whether a message is the one GitHub answers a
// secondary limit with: it carries [secondaryTerm] in any ASCII case.
func SecondaryMessage(message string) bool {
	return strings.Contains(link.Lower(message), secondaryTerm)
}

// EnvelopeError is one error of a GitHub document's envelope, as a limit
// reads it: its type and message are GitHub's text.
type EnvelopeError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// rateLimitedType is the type GitHub's limit answers carry as clients read
// them; GitHub's page does not name it, so the remaining figure at zero is
// read too
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#exceeding-the-rate-limit).
const rateLimitedType = "RATE_LIMITED"

// DocumentLimited is [Read]'s Limited and Secondary for a GitHub document
// answer carrying errors errs and no data, which GitHub answers a limit with at
// 200 too: the secondary message, an error typed RATE_LIMITED, or the
// remaining figure at zero with no error typed as another class, so a query
// refused FORBIDDEN as it spent the last point keeps its own refusal
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#exceeding-the-rate-limit).
func DocumentLimited(status int, header http.Header, errs []EnvelopeError) (limited, secondaryLimit bool) {
	r, _ := Read(ProductGitHub, 0, header, nil)
	said, typed, other := false, false, false
	for _, e := range errs {
		said = said || SecondaryMessage(e.Message)
		typed = typed || e.Type == rateLimitedType
		other = other || (e.Type != "" && e.Type != rateLimitedType)
	}
	if status != http.StatusOK {
		return isLimited(status, &r, header, said), isSecondary(status, header, said)
	}
	return secondary(header, said) || typed || (r.Known && r.Remaining <= 0 && !other), secondary(header, said)
}

// ReadDocument adds to r, [Read]'s reading of a GitHub document answer, the
// throttle evidence its body carries: an envelope with errors and no data,
// read as [DocumentLimited] reads it. A body that is no such envelope leaves
// r as it is.
func ReadDocument(r *Reading, status int, header http.Header, body []byte) {
	var envelope struct {
		Data   jsontext.Value  `json:"data"`
		Errors []EnvelopeError `json:"errors"`
	}
	if len(body) == 0 || jsonx.Unmarshal(body, &envelope, MaxValues) != nil || len(envelope.Errors) == 0 {
		return
	}
	if data := bytes.TrimSpace(envelope.Data); len(data) > 0 && !bytes.Equal(data, []byte("null")) {
		return
	}
	limited, secondaryLimit := DocumentLimited(status, header, envelope.Errors)
	r.Limited, r.Secondary = r.Limited || limited, r.Secondary || secondaryLimit
}

// DocumentCost is the rateLimit.cost a GitHub query's answer reports in its
// data, and false where the body carries none: a mutation, which cannot
// select rateLimit, or an answer with no data.
func DocumentCost(body []byte) (int, bool) {
	var envelope struct {
		Data struct {
			RateLimit *struct {
				Cost *int `json:"cost"`
			} `json:"rateLimit"`
		} `json:"data"`
	}
	if len(body) == 0 || jsonx.Unmarshal(body, &envelope, MaxValues) != nil {
		return 0, false
	}
	if rl := envelope.Data.RateLimit; rl != nil && rl.Cost != nil && *rl.Cost >= 0 {
		return *rl.Cost, true
	}
	return 0, false
}

// isLimited reports whether a GitHub refusal is the quota rather than a
// permission: a 429, or a 403 that is secondary or at zero remaining.
func isLimited(status int, r *Reading, header http.Header, said bool) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return quota(r, header, said)
	}
	return false
}

// isSecondary reports whether a GitHub 403 or 429 is a secondary limit: it
// carries Retry-After, or its message is the secondary limit's, whatever its
// remaining figure reads.
func isSecondary(status int, header http.Header, said bool) bool {
	if status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return false
	}
	return secondary(header, said)
}

func quota(r *Reading, header http.Header, said bool) bool {
	return secondary(header, said) || (r.Known && r.Remaining <= 0)
}

func secondary(header http.Header, said bool) bool {
	return said || header.Get("Retry-After") != ""
}
