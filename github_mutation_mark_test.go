package forgeapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
)

// attemptLog is each attempt's mark and how it ended, as the hook saw them.
type attemptLog struct {
	writes  []bool
	results []Result
	mu      sync.Mutex
}

func (l *attemptLog) option() Option {
	return WithAttemptHook(AttemptHook{After: func(_ context.Context, a Attempt, ans Answer) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.writes, l.results = append(l.writes, a.Write), append(l.results, ans.Result)
	}})
}

func (l *attemptLog) read() ([]bool, []Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]bool(nil), l.writes...), append([]Result(nil), l.results...)
}

// mutationServer answers the MergeTarget document with target, the pool at
// 4000, and every mutation with mutation, the pool at remaining, the
// graphql pool's figures in GitHub's headers
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api),
// recording each document's operation name.
func mutationServer(t *testing.T, target, mutation string, remaining int, reset time.Time) (*githubInstance, func() []string) {
	t.Helper()
	in := githubNewInstance()
	var mu sync.Mutex
	var names []string
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.EscapedPath() == "/api/v3/versions" {
			githubWrite(t, w, githubServedVersions)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var doc struct {
			Name string `json:"operationName"`
		}
		_ = json.Unmarshal(raw, &doc)
		mu.Lock()
		names = append(names, doc.Name)
		mu.Unlock()
		h := w.Header()
		h.Set(githubwire.HeaderVersionSelected, githubwire.APIVersion)
		h.Set("X-RateLimit-Resource", "graphql")
		h.Set("X-RateLimit-Limit", "5000")
		h.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		if doc.Name == "MergeTarget" {
			h.Set("X-RateLimit-Remaining", "4000")
			githubWrite(t, w, target)
			return
		}
		h.Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		githubWrite(t, w, mutation)
	}))
	t.Cleanup(in.server.Close)
	return in, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), names...)
	}
}

// The write mark's GraphQL half: the target query is a read and each base
// mutation a write, and the mutation's answer reads as GitHub's GraphQL contract
// gives it (https://spec.graphql.org/October2021/#sec-Response-Format): errors
// and no data entry mean it did not run, data beside an error, null included,
// that it may have, unless it is GitHub's rate limit, data null beside a
// RATE_LIMITED error at remaining 0 ("Exceeding the rate limit" at
// https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api);
// the pool the headers state spent is held to its reset.
func TestABaseMutationIsAWriteAndItsAnswerReadsAsGitHubSentIt(t *testing.T) {
	refused := `{"errors":[{"type":"UNPROCESSABLE","message":"Pull request is in clean status"}]}`
	limited := func(field string) string {
		return `{"data":{"` + field + `":{"pullRequest":{"autoMergeRequest":null}}},"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for user ID 1."}]}`
	}
	nullData := `{"data":null,"errors":[{"message":"Something went wrong while executing your query. This may be the result of a timeout."}]}`
	rateLimited := `{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for user ID 1."}]}`
	armedAt := `{"data":{"enablePullRequestAutoMerge":{"pullRequest":{"autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z"}}}}}`
	disarmed := `{"data":{"disablePullRequestAutoMerge":{"pullRequest":{"autoMergeRequest":null}}}}`
	arm := func(ctx context.Context, c *Client) (bool, string, error) {
		req := confirmed()
		req.Strategy, req.AutoMerge, req.ArmLatestHead = "merge", true, true
		out, err := c.MergePR(ctx, githubTestRef(), PRRef{Number: 9}, req)
		return out.State == MergeArmed, refusalCode(out), err
	}
	cancel := func(ctx context.Context, c *Client) (bool, string, error) {
		err := c.CancelAutoMerge(ctx, githubTestRef(), PRRef{Number: 9}, cancelRequest())
		return err == nil, "", err
	}
	blocked := canonicalTarget()
	blocked.Status = "BLOCKED"
	armedTarget := blocked
	armedTarget.Armed = true
	for _, test := range []struct {
		name, target, mutation string
		run                    func(context.Context, *Client) (bool, string, error)
		remaining              int
		result                 Result
		kind                   ErrorKind
		done                   bool
		held                   bool
	}{
		{name: "arm_refused", target: blocked.answer(), mutation: refused, run: arm, remaining: 4000, result: ResultError},
		{name: "arm_limited", target: blocked.answer(), mutation: limited("enablePullRequestAutoMerge"), run: arm, result: ResultUnknown, held: true},
		{name: "arm_null_data", target: blocked.answer(), mutation: nullData, run: arm, remaining: 4000, result: ResultUnknown},
		{name: "arm_rate_limited", target: blocked.answer(), mutation: rateLimited, run: arm, result: ResultLimited, kind: KindRateLimited, held: true},
		{name: "arm_succeeded", target: blocked.answer(), mutation: armedAt, run: arm, remaining: 4000, result: ResultOK, done: true},
		{name: "cancel_refused", target: armedTarget.answer(), mutation: refused, run: cancel, remaining: 4000, result: ResultError},
		{name: "cancel_limited", target: armedTarget.answer(), mutation: limited("disablePullRequestAutoMerge"), run: cancel, result: ResultUnknown, held: true},
		{name: "cancel_null_data", target: armedTarget.answer(), mutation: nullData, run: cancel, remaining: 4000, result: ResultUnknown},
		{name: "cancel_rate_limited", target: armedTarget.answer(), mutation: rateLimited, run: cancel, result: ResultLimited, kind: KindRateLimited, held: true},
		{name: "cancel_succeeded", target: armedTarget.answer(), mutation: disarmed, run: cancel, remaining: 4000, result: ResultOK, done: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reset := time.Now().Add(time.Hour)
			in, names := mutationServer(t, test.target, test.mutation, test.remaining, reset)
			log := &attemptLog{}
			h := githubNewHarnessOver(t, in, log.option())
			h.driver.dotcom = true
			done, code, err := test.run(t.Context(), h.client)
			if done != test.done {
				t.Errorf("the call = (done %v, %q, %v), want done %v", done, code, err, test.done)
			}
			switch fe, _ := errors.AsType[*Error](err); {
			case test.kind != 0:
				if fe == nil || fe.Kind != test.kind || !fe.Retryable || code != "" {
					t.Errorf("the call = (%q, %v), want a retryable %v failure", code, err, test.kind)
				}
			case test.result == ResultUnknown && code != CodeOutcomeUnknown && !isCode(err, CodeOutcomeUnknown):
				t.Errorf("the call = (%q, %v), want %s", code, err, CodeOutcomeUnknown)
			}
			writes, results := log.read()
			if len(writes) != 2 || writes[0] || !writes[1] || results[1] != test.result {
				t.Fatalf("attempts marked %v answering %v, want the read unmarked and the mutation marked, answering %v", writes, results, test.result)
			}
			if !test.held {
				return
			}
			before := len(names())
			_, _, err = test.run(t.Context(), h.client)
			if fe, ok := err.(*Error); !ok || fe.Kind != KindDeferred || len(names()) != before {
				t.Errorf("the next call = %v after %d more requests, want it held with none sent", err, len(names())-before)
			}
		})
	}
}
