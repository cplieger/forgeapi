package transport

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// rawServer answers every request with status, an ETag and body, and keeps
// the Accept and If-None-Match lines each request carried.
type rawServer struct {
	mu      sync.Mutex
	accepts []string
	matches []string
}

func (s *rawServer) serve(t *testing.T, status int, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.accepts = append(s.accepts, r.Header.Get("Accept"))
		s.matches = append(s.matches, r.Header.Get("If-None-Match"))
		s.mu.Unlock()
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// seen is the Accept and If-None-Match lines recorded so far.
func (s *rawServer) seen() (accepts, matches []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.accepts...), append([]string(nil), s.matches...)
}

func rawRead(maxBytes int64) *Request {
	return &Request{Op: "ReadFile", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b/git/blobs/1", Accept: "application/vnd.github.raw+json", RawAnswer: true, MaxBytes: maxBytes}
}

func TestARawAnswerIsTheBytesTheInstanceSentUpToItsCap(t *testing.T) {
	binary := []byte{0x00, 0xff, '{', 0x80, '\n', 0x00, 0x01, 0x02}
	for _, test := range []struct {
		name string
		body []byte
		max  int64
	}{
		{"empty", nil, 8},
		{"binary_at_the_cap", binary, int64(len(binary))},
		{"json_lines_with_a_repeated_key", []byte("{\"a\":1,\"a\":2}\n{\"b\":3}\n"), 64},
		{"a_32_MiB_file_under_a_32_MiB_cap", bytes.Repeat([]byte{0xab}, 32<<20), 32 << 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &rawServer{}
			c := openTestConn(t, Config{WebBaseURL: s.serve(t, http.StatusOK, test.body).URL})
			resp, err := c.Do(Call(t.Context(), "ReadFile"), rawRead(test.max))
			if err != nil {
				t.Fatalf("a raw 200 of %d bytes under a cap of %d = %v, want its bytes", len(test.body), test.max, err)
			}
			if !bytes.Equal(resp.Body, test.body) {
				t.Errorf("Body is %d bytes, want the %d bytes sent", len(resp.Body), len(test.body))
			}
			if accepts, _ := s.seen(); len(accepts) == 0 || accepts[0] != "application/vnd.github.raw+json" {
				t.Errorf("Accept = %q, want the media type the request names", accepts)
			}
		})
	}
}

func TestARawAnswerOneByteOverItsCapIsRefusedWithNoBytes(t *testing.T) {
	s := &rawServer{}
	c := openTestConn(t, Config{WebBaseURL: s.serve(t, http.StatusOK, bytes.Repeat([]byte{0xff}, 9)).URL})
	resp, err := c.Do(Call(t.Context(), "ReadFile"), rawRead(8))
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ResponseTooLarge {
		t.Errorf("a raw 200 of 9 bytes under a cap of 8 = %v, want %q", err, codes.ResponseTooLarge)
	}
	if resp != nil && resp.Body != nil {
		t.Errorf("Body = %q, want no bytes beside the refusal", resp.Body)
	}
}

func TestARawRequestsRefusalIsReadUnderTheClientsBound(t *testing.T) {
	// A refusal whose body is longer than the raw cap keeps the status and
	// the wait it was answered with, rather than reading as an answer too
	// large.
	long := `{"message":"refused","documentation_url":"` + strings.Repeat("a", 300) + `"}`
	for _, test := range []struct {
		name   string
		status int
		header http.Header
		wait   time.Duration
	}{
		{"not_found", http.StatusNotFound, nil, 0},
		{"a_throttle", http.StatusTooManyRequests, http.Header{"Retry-After": {"60"}}, time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, _ := scriptedServer(t, answerWith(test.status, test.header, long))
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(0))
			_, err := c.Do(Call(t.Context(), "ReadFile"), rawRead(128))
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a %d under a raw cap of 128 = %v, want the instance's refusal", test.status, err)
			}
			if fe.Code == codes.ResponseTooLarge || fe.Status != test.status || fe.RetryAfter != test.wait {
				t.Errorf("refusal %q at %d waiting %v, want the %d and its wait %v, mapped as on every request", fe.Code, fe.Status, fe.RetryAfter, test.status, test.wait)
			}
		})
	}
}

func TestARawRequestRefusesAPartialAnswer(t *testing.T) {
	// The bytes of a 206 are not the whole file, so the answer is refused
	// as the family maps a status it cannot read (testMapper: KindUpstream).
	s := &rawServer{}
	c := openTestConn(t, Config{WebBaseURL: s.serve(t, http.StatusPartialContent, []byte("part")).URL})
	_, err := c.Do(Call(t.Context(), "ReadFile"), rawRead(64))
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a raw read answered 206 = %v, want the instance's refusal", err)
	}
	if fe.Kind != codes.KindUpstream || fe.Status != http.StatusPartialContent || fe.Code == codes.ResponseTooLarge || fe.Retryable {
		t.Errorf("refusal %q kind %v at %d retryable %v, want the mapped KindUpstream at 206, not retryable", fe.Code, fe.Kind, fe.Status, fe.Retryable)
	}
}

func TestARawAnswerIsNeverHeldByTheReadCache(t *testing.T) {
	// The second read is conditional: a validator on it would mean the
	// first read's answer was held, whether or not that read was
	// Unconditional.
	for _, test := range []struct {
		name               string
		firstUnconditional bool
	}{
		{"after_a_conditional_read", false},
		{"after_an_unconditional_read", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &rawServer{}
			c := openTestConn(t, Config{WebBaseURL: s.serve(t, http.StatusOK, []byte("bytes")).URL})
			for i := range 2 {
				req := rawRead(64)
				req.Unconditional = i == 0 && test.firstUnconditional
				resp, err := c.Do(Call(t.Context(), "ReadFile"), req)
				if err != nil || string(resp.Body) != "bytes" || resp.Revalidated {
					t.Errorf("raw read %d = %v, %v, want its bytes as sent", i, resp, err)
				}
			}
			if _, matches := s.seen(); len(matches) != 2 || matches[1] != "" {
				t.Errorf("the instance saw If-None-Match %q, want two reads and none on the second: a raw answer is never held", matches)
			}
		})
	}
}

func TestARawRequestNamingADecodeTargetIsRefusedUnsent(t *testing.T) {
	s := &rawServer{}
	c := openTestConn(t, Config{WebBaseURL: s.serve(t, http.StatusOK, []byte("bytes")).URL})
	req := rawRead(64)
	req.Into = new(struct{})
	_, err := c.Do(Call(t.Context(), "ReadFile"), req)
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.RequestInvalid {
		t.Errorf("a raw request with Into = %v, want %q", err, codes.RequestInvalid)
	}
	if accepts, _ := s.seen(); len(accepts) != 0 {
		t.Errorf("the instance saw %d requests, want none", len(accepts))
	}
}

func TestARequestNamingNoMediaTypeAsksForJSON(t *testing.T) {
	s := &rawServer{}
	c := openTestConn(t, Config{WebBaseURL: s.serve(t, http.StatusOK, []byte(`{}`)).URL})
	if _, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b", Into: new(struct{})}); err != nil {
		t.Fatal(err)
	}
	if accepts, _ := s.seen(); len(accepts) == 0 || accepts[0] != "application/json" {
		t.Errorf("Accept = %q, want application/json", accepts)
	}
}
