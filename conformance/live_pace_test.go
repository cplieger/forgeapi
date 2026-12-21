package conformance

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// gitlabDotcomPace spaces every request the live lane and its clients send
// to gitlab.com, so a minute of them leaves the 100 authenticated API requests
// a minute its Free tier allows one user
// (https://docs.gitlab.com/user/gitlab_com/rate_limits/) ten above the reserve
// a client keeps by default, for what one read estimates: a read the reserve
// holds back is deferred, and its case fails.
var gitlabDotcomPace = &pacer{gap: time.Minute / (100 - forgeapi.DefaultMutationReserve - 10)}

// paced is the pacer a request to host waits on: gitlabDotcomPace for
// gitlab.com, nil for every other host.
func paced(host string) *pacer {
	if host == "gitlab.com" {
		return gitlabDotcomPace
	}
	return nil
}

// pacer gives each request its turn gap after the one before it.
type pacer struct {
	next time.Time
	gap  time.Duration
	mu   sync.Mutex
}

// wait returns at this request's turn, or with the context's error first.
func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	at := time.Now()
	if p.next.After(at) {
		at = p.next
	}
	p.next = at.Add(p.gap)
	p.mu.Unlock()
	return sleepCtx(ctx, time.Until(at))
}

// sleepCtx sleeps d, or answers the context's error first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryAfter is how long a 429 asks the lane to wait: its Retry-After in
// seconds, a minute where it names none, and never more than a minute, so a
// longer throttle fails the lane's request rather than stalling the job.
func retryAfter(h http.Header) time.Duration {
	seconds, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || seconds <= 0 {
		return time.Minute
	}
	return min(time.Duration(seconds)*time.Second, time.Minute)
}

// Requests sharing a pacer leave gap apart, the first at once.
func TestThePacerSpacesRequestsByItsGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &pacer{gap: time.Second}
		start := time.Now()
		for i := range 3 {
			if err := p.wait(t.Context()); err != nil {
				t.Fatalf("wait %d = %v, want nil", i, err)
			}
			if got, want := time.Since(start), time.Duration(i)*time.Second; got != want {
				t.Errorf("request %d left %s after the first, want %s", i, got, want)
			}
		}
	})
}

// A minute of gitlab.com's paced requests leaves its Free tier's 100 ten
// above the reserve a client keeps by default.
func TestGitLabDotcomsPaceLeavesTheDefaultReserveItsPool(t *testing.T) {
	if n := int(time.Minute / gitlabDotcomPace.gap); 100-n < forgeapi.DefaultMutationReserve+10 {
		t.Errorf("gitlab.com is paced at %d requests a minute, which leaves %d of 100, want at least %d", n, 100-n, forgeapi.DefaultMutationReserve+10)
	}
}

// Only gitlab.com's requests are paced.
func TestOnlyGitLabDotcomIsPaced(t *testing.T) {
	for host, want := range map[string]bool{"gitlab.com": true, "api.github.com": false, "127.0.0.1": false, "gitlab.example": false} {
		if got := paced(host) != nil; got != want {
			t.Errorf("paced(%q) = %t, want %t", host, got, want)
		}
	}
}

// A lane request answered 429 logs the throttle's headers and is sent once
// more after its Retry-After; a second 429 fails it.
func TestALaneRequestAnswered429RetriesOnceAfterItsRetryAfter(t *testing.T) {
	for _, test := range []struct {
		name     string
		throttle int
		wantErr  bool
	}{
		{name: "throttled_once", throttle: 1},
		{name: "throttled_twice", throttle: 2, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				b, _ := io.ReadAll(r.Body)
				bodies = append(bodies, string(b))
				if len(bodies) <= test.throttle {
					w.Header().Set("Retry-After", "1")
					w.Header().Set("RateLimit-Name", "throttle_authenticated_api")
					http.Error(w, "Rate limit exceeded", http.StatusTooManyRequests)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)
			l := newLane(spec.GitLab, srv.URL, "lane-placeholder", selector)
			var logged []string
			l.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }

			start := time.Now()
			_, err := l.call(t.Context(), http.MethodPut, l.repoPath(""), map[string]string{"description": "d"}, nil)
			if (err != nil) != test.wantErr {
				t.Errorf("call = %v, want an error %t", err, test.wantErr)
			}
			if want := []string{`{"description":"d"}`, `{"description":"d"}`}; !slices.Equal(bodies, want) {
				t.Errorf("the instance received %q, want the same body twice", bodies)
			}
			if waited := time.Since(start); waited < time.Second {
				t.Errorf("the retry left %s after the 429, want its Retry-After of 1s", waited)
			}
			if len(logged) != 1 || !strings.Contains(logged[0], "throttle_authenticated_api") {
				t.Errorf("logged %q, want the one 429 with its RateLimit-Name", logged)
			}
		})
	}
}
