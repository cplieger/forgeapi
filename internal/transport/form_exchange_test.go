package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/masked"
)

// countedCredential counts the tokens it was asked for.
type countedCredential struct{ asked *atomic.Int32 }

func (c countedCredential) Token(context.Context) (string, error) {
	c.asked.Add(1)
	return "connection-token", nil
}
func (countedCredential) Kind() credKind   { return credKindStatic }
func (countedCredential) State() credState { return credValid }

// formRequest is a credential source's own form exchange: a mint, sent once,
// carrying no connection credential.
func formRequest(form url.Values) *Request {
	return &Request{
		Op: "Refresh", Method: http.MethodPost, Path: "/login/oauth/access_token",
		Exchange: ExchangeMint, Replay: ReplayNone, NoCredential: true, Form: form,
	}
}

// failureOfErr is err's *Failure, failing the test where it is none.
func failureOfErr(t *testing.T, err error) *Failure {
	t.Helper()
	fe, ok := errors.AsType[*Failure](err)
	if !ok {
		t.Fatalf("err = %v (%T), want a *Failure", err, err)
	}
	return fe
}

func TestAFormExchangeSendsAFormBodyAndNoAuthorization(t *testing.T) {
	type seen struct{ contentType, authorization, body string }
	got := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- seen{r.Header.Get("Content-Type"), r.Header.Get("Authorization"), string(body)}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"a"}`)
	}))
	t.Cleanup(srv.Close)
	var asked atomic.Int32
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withCredentialSource(countedCredential{asked: &asked}))
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"r&1 =x"}}
	resp, err := c.Do(Call(t.Context(), "Refresh"), formRequest(form))
	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("the form exchange = %v, %v, want a 200", resp, err)
	}
	s := <-got
	if s.contentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", s.contentType)
	}
	if s.authorization != "" || asked.Load() != 0 {
		t.Errorf("Authorization = %q after %d token asks, want none and none", s.authorization, asked.Load())
	}
	if parsed, perr := url.ParseQuery(s.body); perr != nil || parsed.Encode() != form.Encode() {
		t.Errorf("the body = %q (%v), want the form %q", s.body, perr, form.Encode())
	}
}

func TestAFormBodyBesideAJSONBodyIsRefused(t *testing.T) {
	form := url.Values{"grant_type": {"refresh_token"}}
	withBody := formRequest(form)
	withBody.Body = map[string]string{"a": "b"}
	withCredential := formRequest(form)
	withCredential.NoCredential = false
	for name, req := range map[string]*Request{"a_json_body_beside_it": withBody, "the_connections_credential": withCredential} {
		t.Run(name, func(t *testing.T) {
			srv, seen := scriptedServer(t, answerWith(http.StatusOK, nil, `{}`))
			c := openTestConn(t, Config{WebBaseURL: srv.URL})
			_, err := c.Do(Call(t.Context(), req.Op), req)
			fe := failureOfErr(t, err)
			if fe.Code != codes.RequestInvalid || fe.Dispatch != DispatchUnsent {
				t.Errorf("the request = %q, dispatch %v, want %q, unsent", fe.Code, fe.Dispatch, codes.RequestInvalid)
			}
			if seen.Load() != 0 {
				t.Errorf("the instance saw %d request(s), want none", seen.Load())
			}
		})
	}
}

// lastAnswered keeps the Answered of the last attempt After was told of.
type lastAnswered struct {
	ans   atomic.Pointer[Answered]
	count atomic.Int32
}

func (l *lastAnswered) hook(before func(context.Context, Attempt) error) option {
	return withAttemptHook(AttemptHook{Before: before, After: func(_ context.Context, _ Attempt, ans Answered) {
		l.count.Add(1)
		l.ans.Store(&ans)
	}})
}

// checkSameDispatch holds err's dispatch to want and to the one After was
// last told, where After ran.
func checkSameDispatch(t *testing.T, err error, l *lastAnswered, want Dispatch) {
	t.Helper()
	fe := failureOfErr(t, err)
	if fe.Dispatch != want {
		t.Errorf("the failure's dispatch = %v, want %v", fe.Dispatch, want)
	}
	if ans := l.ans.Load(); ans != nil && ans.Dispatch != fe.Dispatch {
		t.Errorf("the failure's dispatch = %v, After was told %v", fe.Dispatch, ans.Dispatch)
	}
}

func TestTheCallerReadsTheDispatchTheHookReads(t *testing.T) {
	mint := func() *Request { return formRequest(url.Values{"a": {"b"}}) }
	t.Run("answered", func(t *testing.T) {
		srv, _ := scriptedServer(t, answerWith(http.StatusBadRequest, nil, `{"error":"invalid_grant"}`))
		l := &lastAnswered{}
		c := openTestConn(t, Config{WebBaseURL: srv.URL}, l.hook(nil))
		resp, err := c.Do(Call(t.Context(), "Refresh"), mint())
		checkSameDispatch(t, err, l, DispatchAnswered)
		if resp == nil || resp.Status != http.StatusBadRequest || failureOfErr(t, err).Status != http.StatusBadRequest {
			t.Errorf("the answer = %+v, want the 400 beside its failure", resp)
		}
	})
	t.Run("reset_after_the_write", func(t *testing.T) {
		srv, seen := lostAnswerServer(t)
		l := &lastAnswered{}
		c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(2), l.hook(nil))
		_, err := c.Do(Call(t.Context(), "Refresh"), mint())
		checkSameDispatch(t, err, l, DispatchPossible)
		if seen.Load() != 1 {
			t.Errorf("the instance read %d mints, want 1", seen.Load())
		}
	})
	t.Run("dial_refused", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		addr := srv.URL
		srv.Close()
		l := &lastAnswered{}
		c := openTestConn(t, Config{WebBaseURL: addr}, withRetries(0), l.hook(nil))
		_, err := c.Do(Call(t.Context(), "Refresh"), mint())
		checkSameDispatch(t, err, l, DispatchUnsent)
		if l.count.Load() != 1 {
			t.Errorf("After ran %d time(s), want 1", l.count.Load())
		}
	})
	t.Run("before_refusal", func(t *testing.T) {
		srv, seen := scriptedServer(t, answerWith(http.StatusOK, nil, `{}`))
		refusal := errors.New("held by the consumer")
		l := &lastAnswered{}
		c := openTestConn(t, Config{WebBaseURL: srv.URL}, l.hook(func(context.Context, Attempt) error { return refusal }))
		_, err := c.Do(Call(t.Context(), "Refresh"), mint())
		checkSameDispatch(t, err, l, DispatchUnsent)
		if fe := failureOfErr(t, err); fe.Code != codes.AttemptRefused || !errors.Is(err, refusal) || seen.Load() != 0 || l.count.Load() != 0 {
			t.Errorf("the refused mint = %q (%v), %d sent, %d After, want %q, the hook's error, none, none", fe.Code, err, seen.Load(), l.count.Load(), codes.AttemptRefused)
		}
	})
	t.Run("governor_hold", func(t *testing.T) {
		srv, seen := scriptedServer(t, func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			setPool(w.Header(), "core", "10", "5000", time.Now().Add(time.Hour))
			_, _ = io.WriteString(w, `{}`)
		})
		l := &lastAnswered{}
		c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withMutationReserve(50), l.hook(nil))
		if err := readOp(t, c, "ListRepos", "/x"); err != nil {
			t.Fatalf("Setup: the first read = %v, want nil", err)
		}
		l.ans.Store(nil)
		err := readOp(t, c, "ListRepos", "/x")
		if !IsDeferred(err) {
			t.Fatalf("the read under the reserve = %v, want the deferral", err)
		}
		checkSameDispatch(t, err, l, DispatchUnsent)
		if seen.Load() != 1 || l.ans.Load() != nil {
			t.Errorf("the instance saw %d request(s), After ran for the held one: %v; want 1 and no After", seen.Load(), l.ans.Load() != nil)
		}
	})
	t.Run("refused_before_any_attempt", func(t *testing.T) {
		srv, _ := scriptedServer(t, answerWith(http.StatusOK, nil, `{}`))
		c := openTestConn(t, Config{WebBaseURL: srv.URL})
		req := mint()
		req.Replay = ReplayOnce
		_, err := c.Do(Call(t.Context(), "Refresh"), req)
		checkSameDispatch(t, err, &lastAnswered{}, DispatchUnsent)
	})
}

// stallingWire answers each request's status line with status, after reading
// its body, then the first bytes of a body of unstated length whose next read
// waits for the request's context to end; held closes on that read.
type stallingWire struct {
	held   chan struct{}
	status int
	once   sync.Once
}

func newStallingWire(status int) *stallingWire {
	return &stallingWire{held: make(chan struct{}), status: status}
}

func (w *stallingWire) RoundTrip(r *http.Request) (*http.Response, error) {
	wroteRequest(r)
	_, _ = io.Copy(io.Discard, r.Body)
	return &http.Response{
		StatusCode: w.status, Header: http.Header{"Content-Type": {"application/json"}}, ContentLength: -1,
		Body: io.NopCloser(&stalledBody{prefix: strings.NewReader(`{"tok`), w: w, req: r}), Request: r,
	}, nil
}

// stalledBody serves prefix, then holds each later read until its request's
// context ends, as a body the instance stopped sending mid-answer does.
type stalledBody struct {
	prefix io.Reader
	w      *stallingWire
	req    *http.Request
}

func (b *stalledBody) Read(p []byte) (int, error) {
	if n, err := b.prefix.Read(p); n > 0 || !errors.Is(err, io.EOF) {
		return n, err
	}
	b.w.once.Do(func() { close(b.w.held) })
	<-b.req.Context().Done()
	return 0, b.req.Context().Err()
}

// unansweredWire reads each request whole and answers nothing before the
// request's context ends.
var unansweredWire = handlerWire{http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	<-r.Context().Done()
})}

func TestACallEndingAfterAMintLeftCarriesItsDispatch(t *testing.T) {
	t.Run("before_its_answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(unansweredWire))
			ctx, cancel := context.WithTimeout(Call(t.Context(), "Refresh"), 200*time.Millisecond)
			defer cancel()
			_, err := c.Do(ctx, formRequest(url.Values{"a": {"b"}}))
			fe := failureOfErr(t, err)
			if fe.Code != codes.OutcomeUnknown || fe.Dispatch != DispatchPossible || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the mint = %q, dispatch %v (%v), want %q, possible, the context's error", fe.Code, fe.Dispatch, err, codes.OutcomeUnknown)
			}
		})
	})
	t.Run("before_it_left", func(t *testing.T) {
		srv, seen := scriptedServer(t, answerWith(http.StatusOK, nil, `{}`))
		ctx, cancel := context.WithCancel(Call(t.Context(), "Refresh"))
		defer cancel()
		c := openTestConn(t, Config{WebBaseURL: srv.URL}, withAttemptHook(AttemptHook{
			Before: func(context.Context, Attempt) error { cancel(); return nil },
		}))
		_, err := c.Do(ctx, formRequest(url.Values{"a": {"b"}}))
		if _, isFailure := errors.AsType[*Failure](err); isFailure || !errors.Is(err, context.Canceled) || seen.Load() != 0 {
			t.Errorf("the mint = %v after %d sent, want context.Canceled unchanged, none sent", err, seen.Load())
		}
	})
}

func TestACallEndingWhileAnAnswerIsReadKeepsWhatMayHaveActed(t *testing.T) {
	write := func() *Request {
		return &Request{Op: "Write", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/repos/a/b/comments", Body: map[string]string{"a": "b"}}
	}
	read := func() *Request {
		return &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"}
	}
	mint := func() *Request { return formRequest(url.Values{"a": {"b"}}) }
	for _, test := range []struct {
		req     func() *Request
		name    string
		unknown bool
	}{
		{name: "a_write", req: write, unknown: true},
		{name: "a_mint", req: mint, unknown: true},
		{name: "a_read", req: read},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				wire := newStallingWire(http.StatusCreated)
				c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(wire),
					withMutations(true), withRetries(0))
				req := test.req()
				ctx, cancel := context.WithTimeout(Call(t.Context(), req.Op), 300*time.Millisecond)
				defer cancel()
				_, err := c.Do(ctx, req)
				select {
				case <-wire.held:
				default:
					t.Errorf("the call = %v before it read past the answer's first bytes, want it ended inside the held read", err)
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("the call = %v, want the context's error under errors.Is", err)
				}
				fe, isFailure := errors.AsType[*Failure](err)
				if !test.unknown {
					if isFailure {
						t.Errorf("the read = %v, want context.DeadlineExceeded unchanged", err)
					}
					return
				}
				if !isFailure || fe.Code != codes.OutcomeUnknown || fe.Retryable || fe.Status != http.StatusCreated || fe.Dispatch != DispatchAnswered {
					t.Errorf("the call = %v, want %q, not retryable, status 201, answered", err, codes.OutcomeUnknown)
				}
			})
		})
	}
}

func TestADecodeRefusalKeepsItsStatusAndHeaders(t *testing.T) {
	type into struct {
		Token string `json:"token"`
	}
	over := `{"token":"` + strings.Repeat("a", 256) + `"}`
	limited := http.Header{"Retry-After": {"30"}}
	for _, test := range []struct {
		name      string
		code      string
		header    http.Header
		body      string
		status    int
		limited   bool
		bodyRefus bool
	}{
		{name: "a_2xx_repeating_a_member", status: http.StatusCreated, body: `{"token":"a","token":"b"}`, code: codes.Validation, bodyRefus: true},
		{name: "a_2xx_over_the_cap", status: http.StatusCreated, body: over, code: codes.ResponseTooLarge},
		{name: "a_429_over_the_cap", status: http.StatusTooManyRequests, header: limited, body: over, code: codes.ResponseTooLarge, limited: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen := scriptedServer(t, answerWith(test.status, test.header, test.body))
			c := openTestConn(t, Config{WebBaseURL: srv.URL})
			req := formRequest(url.Values{"a": {"b"}})
			req.Into, req.MaxBytes = new(into), 128
			_, err := c.Do(Call(t.Context(), req.Op), req)
			fe := failureOfErr(t, err)
			if fe.Code != test.code || fe.Retryable || fe.Status != test.status || fe.Dispatch != DispatchAnswered || fe.BodyRefused != test.bodyRefus {
				t.Errorf("the answer = %q retryable %t status %d dispatch %v body refused %t, want %q, false, %d, answered, %t",
					fe.Code, fe.Retryable, fe.Status, fe.Dispatch, fe.BodyRefused, test.code, test.status, test.bodyRefus)
			}
			if test.limited && (fe.RetryAfter != 30*time.Second || fe.Reading.RetryAfter != 30*time.Second) {
				t.Errorf("RetryAfter = %v, reading %v, want the stated 30s kept", fe.RetryAfter, fe.Reading.RetryAfter)
			}
			if seen.Load() != 1 {
				t.Errorf("the instance saw %d mint(s), want 1", seen.Load())
			}
		})
	}
}

func TestAFormsSecretsAreRedactedFromItsAnswersText(t *testing.T) {
	const secret = "r&1 =x"
	srv, _ := scriptedServer(t, answerWith(http.StatusBadRequest, nil,
		`{"error":"invalid_grant","error_description":"`+secret+` and `+url.QueryEscape(secret)+` are bad"}`))
	c := openTestConn(t, Config{WebBaseURL: srv.URL})
	req := formRequest(url.Values{"refresh_token": {secret}})
	req.Secrets = []masked.Secret{masked.NewSecret(secret)}
	resp, err := c.Do(Call(t.Context(), req.Op), req)
	if err == nil || resp == nil {
		t.Fatalf("the refused refresh = %v, %v, want the 400 beside its failure", resp, err)
	}
	quoted := resp.Quote(string(resp.Body)).String()
	if strings.Contains(quoted, secret) || strings.Contains(quoted, url.QueryEscape(secret)) {
		t.Errorf("the quoted answer = %q, want the form's secret redacted in both spellings", quoted)
	}
	if !strings.Contains(quoted, "invalid_grant") {
		t.Errorf("the quoted answer = %q, want the rest of the answer kept", quoted)
	}
}

func TestARawBodyIsSentAsItsBytesUnderItsContentType(t *testing.T) {
	type seen struct{ contentType, body string }
	got := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- seen{r.Header.Get("Content-Type"), string(body)}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	c := openTestConn(t, Config{WebBaseURL: srv.URL})
	req := &Request{
		Op: "AddReleaseAsset", Method: http.MethodPost, Path: "/assets", Exchange: ExchangeWrite, Replay: ReplayNone,
		Raw: []byte("\x00\x01{not json"), ContentType: "application/zip",
	}
	if _, err := c.Do(Call(t.Context(), req.Op), req); err != nil {
		t.Fatalf("the raw write = %v, want nil", err)
	}
	if s := <-got; s.contentType != "application/zip" || s.body != "\x00\x01{not json" {
		t.Errorf("the instance saw %q under %q, want the raw bytes under application/zip", s.body, s.contentType)
	}
}

func TestARawBodyBesideAnotherBodyOrWithNoContentTypeIsRefused(t *testing.T) {
	raw := func() *Request {
		return &Request{
			Op: "AddReleaseAsset", Method: http.MethodPost, Path: "/assets", Exchange: ExchangeWrite, Replay: ReplayNone,
			Raw: []byte("bytes"), ContentType: "application/octet-stream",
		}
	}
	withBody, withForm, untyped := raw(), raw(), raw()
	withBody.Body = map[string]string{"a": "b"}
	withForm.Form, withForm.NoCredential = url.Values{"a": {"b"}}, true
	untyped.ContentType = ""
	for name, req := range map[string]*Request{"a_json_body": withBody, "a_form_body": withForm, "no_content_type": untyped} {
		t.Run(name, func(t *testing.T) {
			srv, seen := scriptedServer(t, answerWith(http.StatusOK, nil, `{}`))
			c := openTestConn(t, Config{WebBaseURL: srv.URL})
			_, err := c.Do(Call(t.Context(), req.Op), req)
			fe := failureOfErr(t, err)
			if fe.Code != codes.RequestInvalid || fe.Dispatch != DispatchUnsent {
				t.Errorf("the request = %q, dispatch %v, want %q, unsent", fe.Code, fe.Dispatch, codes.RequestInvalid)
			}
			if seen.Load() != 0 {
				t.Errorf("the instance saw %d request(s), want none", seen.Load())
			}
		})
	}
}
