package forgeapi_test

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// heldRefusal stands in for a consumer's own refusal type, which the call's error
// must reach through errors.As.
type heldRefusal struct{}

func (*heldRefusal) Error() string { return "the pool is held" }

// countingInstance answers every request with status and header, counting them.
func countingInstance(t *testing.T, status int, header http.Header) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		maps.Copy(w.Header(), header)
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &sent
}

// A proxy's refusal says nothing about any family, and no later family's read
// can pass that proxy: the walk stops there and answers the refusal, so a wrong
// proxy password is sent once, where reading it as one family's absence would
// send it to every family and answer family_undetected.
func TestOpenAnswersAProxysRefusalUnchanged(t *testing.T) {
	proxy := startRefusingProxy(t, "407 Proxy Authentication Required")
	opts := []forgeapi.Option{forgeapi.WithRetries(2), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	conn := withStatic(t, forgeapi.Connection{
		WebBaseURL: "https://93.184.216.34", Proxy: proxy.url,
		ProxyUsername: "owner", ProxyPassword: masked.NewSecret("wrong"),
	}, opts...)
	core, family, err := openFamily(t.Context(), conn, opts...)
	if core != nil || family != forgeapi.FamilyUnknown {
		t.Errorf("Open through a refusing proxy = (%v, %v), want no client and %v", core, family, forgeapi.FamilyUnknown)
	}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeProxyRefused || fe.Kind != forgeapi.KindUpstream || fe.Retryable {
		t.Fatalf("Open through a refusing proxy = %v, want code %q, %v, not retryable", err, forgeapi.CodeProxyRefused, forgeapi.KindUpstream)
	}
	if want := "the proxy asked for credentials or refused the ones sent"; fe.Message != want {
		t.Errorf("Open through a refusing proxy says %q, want %q", fe.Message, want)
	}
	if got := proxy.targets(); !slices.Equal(got, []string{"93.184.216.34:443"}) {
		t.Errorf("the proxy was asked for %v, want one tunnel: no later family's read", got)
	}
}

// GitHub's read ends the walk on a proxy's refusal as GitLab's does: a proxy that
// drops GitLab's tunnel while it restarts and refuses GitHub's answers the
// refusal after two tunnel requests, never asking for Gitea's.
func TestOpenAnswersAProxysRefusalToGitHubsReadUnchanged(t *testing.T) {
	proxy := startRestartingProxy(t, "407 Proxy Authentication Required")
	opts := []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	conn := withStatic(t, forgeapi.Connection{
		WebBaseURL: "https://93.184.216.34", Proxy: proxy.url,
		ProxyUsername: "owner", ProxyPassword: masked.NewSecret("wrong"),
	}, opts...)
	_, _, err := openFamily(t.Context(), conn, opts...)
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeProxyRefused || fe.Retryable {
		t.Fatalf("Open through a restarting proxy = %v, want code %q, not retryable", err, forgeapi.CodeProxyRefused)
	}
	if got := proxy.targets(); len(got) != 2 {
		t.Errorf("the proxy was asked for %v, want two tunnels: GitLab's and GitHub's", got)
	}
}

// An attempt the hook refused sent nothing, so it says nothing about any family: the
// walk stops there and answers the refusal unchanged, where reading it as one family's
// absence would tell the caller to correct the instance URL.
func TestOpenAnswersARefusedAttemptUnchanged(t *testing.T) {
	srv, sent := countingInstance(t, http.StatusInternalServerError, nil)
	var attempts atomic.Int32
	refusal := &heldRefusal{}
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error {
		attempts.Add(1)
		return refusal
	}})
	opts := append(openOptions(srv), hook)
	core, family, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL}, opts...), opts...)
	if core != nil || family != forgeapi.FamilyUnknown {
		t.Errorf("Open with every attempt refused = (%v, %v), want no client and %v", core, family, forgeapi.FamilyUnknown)
	}
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || fe.Code != forgeapi.CodeAttemptRefused {
		t.Fatalf("Open with every attempt refused = %v, want code %q", err, forgeapi.CodeAttemptRefused)
	}
	if !errors.Is(err, refusal) {
		t.Errorf("Open's error %v does not reach the hook's own refusal through errors.Is", err)
	}
	if _, ok := errors.AsType[*heldRefusal](err); ok {
		t.Errorf("Open's error %v reaches the hook's own refusal through errors.As, which renders its text", err)
	}
	if n := attempts.Load(); n != 1 {
		t.Errorf("the hook saw %d attempt(s), want 1: the walk stops at the first refusal", n)
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the instance saw %d request(s), want 0", n)
	}
}

// A throttled last read leaves Open's refusal carrying that answer's own figures, as
// the family's error did, so a consumer holds on what the instance stated.
func TestOpenCarriesTheLastReadsFigures(t *testing.T) {
	header := http.Header{"Ratelimit": {"r=0;t=60"}, "Retry-After": {"30"}}
	srv, _ := countingInstance(t, http.StatusTooManyRequests, header)
	before := time.Now()
	_, _, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL}, openOptions(srv)...), openOptions(srv)...)
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || fe.Code != forgeapi.CodeFamilyUndetected {
		t.Fatalf("Open against a throttle = %v, want code %q", err, forgeapi.CodeFamilyUndetected)
	}
	if fe.Kind != forgeapi.KindRateLimited || fe.Status != http.StatusTooManyRequests {
		t.Errorf("Open against a throttle = kind %v status %d, want %v and 429", fe.Kind, fe.Status, forgeapi.KindRateLimited)
	}
	if fe.Remaining != 0 || fe.Reset.Before(before.Add(time.Minute)) || fe.RetryAfter != 30*time.Second {
		t.Errorf("Open against a throttle = remaining %d reset %v retry-after %v, want 0, a minute after the answer and 30s",
			fe.Remaining, fe.Reset, fe.RetryAfter)
	}
}

// A read the governor deferred asked the instance nothing, so it says nothing about any
// family: the walk stops there and answers the deferral, where reading it as GitHub's
// absence would ask the Gitea family next and answer family_undetected with its 404.
func TestOpenAnswersADeferredReadUnchanged(t *testing.T) {
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	var mu sync.Mutex
	var sent []string
	srv, conns := trackedInstance(t, detectedProducts["GitHub"], func(h http.Header, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Method+" "+r.URL.EscapedPath())
		mu.Unlock()
		if r.URL.EscapedPath() == "/api/v3/meta" {
			h.Set("X-Ratelimit-Limit", "5000")
			h.Set("X-Ratelimit-Remaining", "200")
			h.Set("X-Ratelimit-Reset", strconv.FormatInt(reset.Unix(), 10))
			h.Set("X-Ratelimit-Resource", "core")
		}
	})
	opts := append(ownPoolOptions(), forgeapi.WithMutationReserve(250))
	core, family, err := openFamily(t.Context(), trackedConnection(t, srv, forgeapi.FamilyUnknown), opts...)
	if core != nil || family != forgeapi.FamilyUnknown {
		t.Errorf("Open with GitHub's versions read deferred = (%v, %v), want no client and %v", core, family, forgeapi.FamilyUnknown)
	}
	var fe *forgeapi.Error
	if !errors.As(err, &fe) {
		t.Fatalf("Open with GitHub's versions read deferred = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != forgeapi.CodeReserveHeld || fe.Kind != forgeapi.KindDeferred || fe.Status != 0 {
		t.Errorf("Open with GitHub's versions read deferred = code %q kind %v status %d, want %q, %v and no status",
			fe.Code, fe.Kind, fe.Status, forgeapi.CodeReserveHeld, forgeapi.KindDeferred)
	}
	if fe.Pool != "core" || fe.Remaining != 200 || !fe.Reset.Equal(reset) {
		t.Errorf("Open with GitHub's versions read deferred = pool %q remaining %d reset %v, want core, 200 and %v",
			fe.Pool, fe.Remaining, fe.Reset, reset)
	}
	mu.Lock()
	got := slices.Clone(sent)
	mu.Unlock()
	if want := []string{"GET /api/v4/metadata", "GET /api/v3/meta"}; !slices.Equal(got, want) {
		t.Errorf("Open with GitHub's versions read deferred sent %v, want %v: no Gitea route after the deferral", got, want)
	}
	if n := conns.settlesAt(0); n != 0 {
		t.Errorf("Open with GitHub's versions read deferred left %d connections open, want 0", n)
	}
}

// A capability read that failed after the instance NAMED its product is that
// product's failure, not a family's absence. The version body here names Forgejo,
// and the API document's two folded paths refuse the decode, so Open answers that
// refusal: rewriting it to family_undetected would send the caller to correct an
// instance URL that is right.
func TestOpenAnswersAnIdentifiedProductsCapabilityFailureUnchanged(t *testing.T) {
	const version = `{"version":"16.0.0-dev-753-6bcc6da0+gitea-1.22.0"}`
	const folded = `{"info":{"title":"Gitea API"},"paths":{"/Widget":{},"/widget":{}}}`
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		mu.Lock()
		sent = append(sent, r.Method+" "+path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		answer := `{"message":"Not found."}`
		switch path {
		case "/api/v1/version":
			answer = version
		case "/swagger.v1.json":
			answer = folded
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		if _, err := w.Write([]byte(answer)); err != nil {
			t.Errorf("Setup: writing %s %s: %v", r.Method, path, err)
		}
	}))
	t.Cleanup(srv.Close)
	core, family, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL}, openOptions(srv)...), openOptions(srv)...)
	if core != nil || family != forgeapi.FamilyUnknown {
		t.Errorf("Open against a refused API document = (%v, %v), want no client and %v", core, family, forgeapi.FamilyUnknown)
	}
	var fe *forgeapi.Error
	if !errors.As(err, &fe) {
		t.Fatalf("Open against a refused API document = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != forgeapi.CodeValidation || fe.Kind != forgeapi.KindUpstream || fe.Status != http.StatusOK {
		t.Errorf("Open against a refused API document = code %q kind %v status %d, want %q, %v and 200: the version body named the product",
			fe.Code, fe.Kind, fe.Status, forgeapi.CodeValidation, forgeapi.KindUpstream)
	}
	mu.Lock()
	got := slices.Clone(sent)
	mu.Unlock()
	if n := len(got); n < 2 || got[n-2] != "GET /api/v1/version" || got[n-1] != "GET /swagger.v1.json" {
		t.Errorf("Open sent %v, want the version read and the document read last: the refusal is the document's", got)
	}
}

// A budget option no resolved budget can carry refuses Open with
// CodeBudgetInvalid before any request: a zero concurrency admits nothing, and
// a negative interval or cache bound is no bound.
func TestOpenRefusesABudgetItCannotCarry(t *testing.T) {
	for name, opt := range map[string]forgeapi.Option{
		"zero_read_concurrency":      forgeapi.WithReadConcurrency(0),
		"zero_mutation_concurrency":  forgeapi.WithMutationConcurrency(0),
		"negative_mutation_interval": forgeapi.WithMutationInterval(-time.Second),
		"negative_read_cache":        forgeapi.WithReadCache(-1),
		"negative_status_reads":      forgeapi.WithStatusReadsPerInterval(-1),
		"negative_status_time":       forgeapi.WithStatusTimePerInterval(-time.Second),
	} {
		t.Run(name, func(t *testing.T) {
			srv, sent := countingInstance(t, http.StatusOK, nil)
			opts := append(openOptions(srv), opt)
			_, _, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL}, opts...), opts...)
			if problem := localRefusal(err, forgeapi.CodeBudgetInvalid); problem != nil {
				t.Errorf("Open with %s: %v", name, problem)
			}
			if n := sent.Load(); n != 0 {
				t.Errorf("Open with %s sent %d request(s), want 0", name, n)
			}
		})
	}
}

// A rotation cursor outside the continuation encoding refuses Open with
// CodeCursorInvalid before any request: something the consumer stored is
// corrupt.
func TestOpenRefusesAMalformedRotationCursor(t *testing.T) {
	srv, sent := countingInstance(t, http.StatusOK, nil)
	opts := append(openOptions(srv), forgeapi.WithRotationCursor("not a cursor"))
	_, _, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL}, opts...), opts...)
	if problem := localRefusal(err, forgeapi.CodeCursorInvalid); problem != nil {
		t.Errorf("Open with a malformed rotation cursor: %v", problem)
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("Open with a malformed rotation cursor sent %d request(s), want 0", n)
	}
}
