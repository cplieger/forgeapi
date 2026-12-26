package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func recordingLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func records(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	dec := json.NewDecoder(buf)
	for {
		var line map[string]any
		if err := dec.Decode(&line); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("Setup: decoding a recorded line: %v", err)
		}
		lines = append(lines, line)
	}
	return lines
}

func onlyRecord(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := records(t, buf)
	if len(lines) != 1 {
		t.Fatalf("the injected logger holds %d line(s), want the one per-request record: %v", len(lines), lines)
	}
	return lines[0]
}

func TestTheRecordNamesTheAttemptARequestReached(t *testing.T) {
	for _, test := range []struct {
		name     string
		refusals int64
		want     float64
	}{
		{name: "answered_at_the_first_attempt", want: 1},
		{name: "answered_after_one_retry", refusals: 1, want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			seen := &atomic.Int64{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if seen.Add(1) <= test.refusals {
					w.WriteHeader(http.StatusBadGateway)
				}
				if _, err := io.WriteString(w, `{}`); err != nil {
					t.Errorf("Setup: writing the answer: %v", err)
				}
			}))
			defer srv.Close()
			var buf bytes.Buffer
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(2), withLogger(recordingLogger(&buf)))
			if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
				t.Fatalf("a read answered after %d refusal(s) = %v, want nil", test.refusals, err)
			}
			if got := onlyRecord(t, &buf)["attempt"]; got != test.want {
				t.Errorf("the record of a read answered after %d refusal(s) = attempt %v, want %v", test.refusals, got, test.want)
			}
		})
	}
}

func TestTheRecordDescribesTheStatusTheInstanceAnswered(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		level  string
		cache  string
		listed []int
	}{
		{name: "an_answer", status: http.StatusOK, level: "DEBUG", cache: "miss"},
		{name: "a_refusal_the_request_reads_as_an_answer", status: http.StatusNotFound, level: "DEBUG", cache: "miss", listed: []int{http.StatusNotFound}},
		{name: "a_not_modified_answer_nothing_asked_for", status: http.StatusNotModified, level: "DEBUG", cache: "miss"},
		{name: "the_first_client_error", status: http.StatusBadRequest, level: "WARN", cache: "miss"},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				if test.status == http.StatusOK || test.listed != nil {
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			defer srv.Close()
			var buf bytes.Buffer
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withLogger(recordingLogger(&buf)))
			var into map[string]any
			_, _ = c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Into: &into, Answers: test.listed})
			line := onlyRecord(t, &buf)
			if got := line["level"]; got != test.level {
				t.Errorf("the record of a %d = level %v, want %s", test.status, got, test.level)
			}
			if got := line["cache"]; got != test.cache {
				t.Errorf("the record of a %d = cache %v, want %s", test.status, got, test.cache)
			}
		})
	}
}

// A status the request reads as an answer is no warning until the caller
// refuses it.
func TestAListedAnswerWarnsOnceItIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	var buf bytes.Buffer
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withLogger(recordingLogger(&buf)))
	req := &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Answers: []int{http.StatusForbidden}}
	resp, err := c.Do(t.Context(), req)
	if err != nil {
		t.Fatalf("a listed 403 = %v, want it as an answer", err)
	}
	if err := c.Refused(t.Context(), req, resp); err == nil {
		t.Error("Refused = nil, want the refusal")
	}
	lines := records(t, &buf)
	if len(lines) != 2 || lines[0]["level"] != "DEBUG" || lines[1]["level"] != "WARN" {
		t.Errorf("the records of a listed 403 and of its refusal = %v, want one at DEBUG, then one at WARN", lines)
	}
}

func TestTheRecordCarriesTheRequestIDTheInstanceNamed(t *testing.T) {
	const id = "C0DE:1:2:3"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-GitHub-Request-Id", id)
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	var buf bytes.Buffer
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withLogger(recordingLogger(&buf)))
	if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
		t.Fatalf("a read = %v, want nil", err)
	}
	if got := onlyRecord(t, &buf)["upstream_request_id"]; got != id {
		t.Errorf("the record of an answer naming request id %q = upstream_request_id %v, want it carried", id, got)
	}
}
