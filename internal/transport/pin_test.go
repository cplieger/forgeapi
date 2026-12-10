package transport

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// The expected values in this file are GitHub's API versions page
// (https://docs.github.com/en/rest/about-the-rest-api/api-versions): an
// unserved version is refused 400 with no echo, a version past its window 410
// Gone, and an instance serving the pin echoes it in
// X-GitHub-Api-Version-Selected on every answer, refusals included.

var testPin = VersionPin{Header: "X-GitHub-Api-Version", Version: "2026-03-10", Echo: "X-GitHub-Api-Version-Selected"}

// rowGone is the row's own reading of a 410, which a retired pin must never
// reach.
const rowGone = "row_gone"

func pinMapper(_ string, status int, _ http.Header, _ Member) Verdict {
	if status == http.StatusGone {
		return Verdict{Kind: codes.KindNotFound, Code: rowGone}
	}
	return Verdict{Kind: codes.KindUpstream}
}

// pinOrigin answers every request status with echo as the selected version,
// recording each request's pin header.
type pinOrigin struct {
	echo   string
	pins   []string
	status int
	mu     sync.Mutex
}

func (o *pinOrigin) serve(t *testing.T) *Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.pins = append(o.pins, r.Header.Get(testPin.Header))
		status, echo := o.status, o.echo
		o.mu.Unlock()
		if echo != "" {
			w.Header().Set(testPin.Echo, echo)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"refused"}`))
	}))
	t.Cleanup(srv.Close)
	opts := &Options{
		Mapper:        pinMapper,
		DeriveAPIBase: func(web *url.URL) string { return web.String() + "/api/v3" },
		Family:        ProductGitHub,
	}
	return openConnWith(t, Config{WebBaseURL: srv.URL}, opts)
}

func (o *pinOrigin) sent() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.pins)
}

func pinRead(answers ...int) *Request {
	return &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Answers: answers}
}

func TestThePinRidesEveryRESTRequestAfterItIsSetAndNoDocument(t *testing.T) {
	o := &pinOrigin{status: http.StatusOK}
	c := o.serve(t)
	ctx := Call(t.Context(), "Whoami")
	document := &Request{Op: "Whoami", Method: http.MethodPost, Exchange: ExchangeRead, Replay: ReplayRead, AbsoluteURL: c.APIBase().String() + "/graphql", Document: true, Body: map[string]string{"query": "{viewer{login}}"}}
	for _, req := range []*Request{pinRead(), document} {
		if _, err := c.Do(ctx, req); err != nil {
			t.Fatalf("Setup: unpinned request = %v", err)
		}
	}
	c.Pin(testPin)
	for _, req := range []*Request{pinRead(), document, pinRead()} {
		if _, err := c.Do(ctx, req); err != nil {
			t.Fatalf("Setup: pinned request = %v", err)
		}
	}
	want := []string{"", "", "2026-03-10", "", "2026-03-10"}
	if got := o.sent(); !slices.Equal(got, want) {
		t.Errorf("the pins sent = %q, want %q: none before the pin is set, none on a document", got, want)
	}
}

func TestAPinnedRefusalWithoutTheEchoIsTheRetiredVersion(t *testing.T) {
	for _, test := range []struct {
		name     string
		echo     string
		wantCode string
		answers  []int
		status   int
		pinned   bool
		wantKind codes.Kind
		answered bool
	}{
		{name: "a_pinned_400_with_no_echo", status: 400, pinned: true, wantKind: codes.KindUpstream, wantCode: codes.APIVersionRetired},
		{name: "a_pinned_400_under_another_version", status: 400, echo: "2022-11-28", pinned: true, wantKind: codes.KindUpstream, wantCode: codes.APIVersionRetired},
		{name: "a_pinned_400_echoing_the_pin", status: 400, echo: "2026-03-10", pinned: true, wantKind: codes.KindUpstream},
		{name: "a_pinned_410_with_no_echo", status: 410, pinned: true, wantKind: codes.KindUpstream, wantCode: codes.APIVersionRetired},
		{name: "a_pinned_410_echoing_the_pin", status: 410, echo: "2026-03-10", pinned: true, wantKind: codes.KindNotFound, wantCode: rowGone},
		{name: "an_unpinned_400", status: 400, echo: "2022-11-28", wantKind: codes.KindUpstream},
		{name: "an_unpinned_410", status: 410, wantKind: codes.KindNotFound, wantCode: rowGone},
		{name: "a_row_answering_400_pinned_with_no_echo", status: 400, answers: []int{400}, pinned: true, wantKind: codes.KindUpstream, wantCode: codes.APIVersionRetired},
		{name: "a_row_answering_400_echoing_the_pin", status: 400, echo: "2026-03-10", answers: []int{400}, pinned: true, answered: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			o := &pinOrigin{status: test.status, echo: test.echo}
			c := o.serve(t)
			if test.pinned {
				c.Pin(testPin)
			}
			resp, err := c.Do(Call(t.Context(), "Whoami"), pinRead(test.answers...))
			if test.answered {
				if err != nil || resp == nil || resp.Status != test.status {
					t.Errorf("a %d the row answers = (%v, %v), want the answer handed to the row", test.status, resp, err)
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a %d = %v, want a failure", test.status, err)
			}
			if fe.Code != test.wantCode || fe.Kind != test.wantKind || fe.Status != test.status {
				t.Errorf("a %d with echo %q = code %q, kind %v, status %d; want code %q, kind %v", test.status, test.echo, fe.Code, fe.Kind, fe.Status, test.wantCode, test.wantKind)
			}
			if fe.Retryable {
				t.Errorf("a %d = retryable, want not: the same version is refused again", test.status)
			}
			if n := len(o.sent()); n != 1 {
				t.Errorf("the instance saw %d request(s), want 1", n)
			}
		})
	}
}
