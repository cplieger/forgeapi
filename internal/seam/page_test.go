package seam

import (
	"bufio"
	"crypto/tls"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestASpanOrPageNeverOverflows(t *testing.T) {
	for name, c := range map[string]struct {
		rows interface{ In(n int) (int, int) }
		n    int
		want [2]int
	}{
		"the first page":               {Page{Number: 1, Size: 2}, 5, [2]int{0, 2}},
		"the last short page":          {Page{Number: 3, Size: 2}, 5, [2]int{4, 5}},
		"a page past the end":          {Page{Number: 4, Size: 2}, 5, [2]int{5, 5}},
		"a page far past the end":      {Page{Number: math.MaxInt, Size: 100}, 5, [2]int{5, 5}},
		"the second of two huge pages": {Page{Number: 2, Size: math.MaxInt - 1}, math.MaxInt, [2]int{math.MaxInt - 1, math.MaxInt}},
		"a page number most negative":  {Page{Number: math.MinInt, Size: 2}, 5, [2]int{0, 2}},
		"a page of size zero":          {Page{Number: 2, Size: 0}, 5, [2]int{1, 2}},
		"a span inside the rows":       {Span{Skip: 1, Take: 2}, 5, [2]int{1, 3}},
		"a take far past the end":      {Span{Skip: 1, Take: math.MaxInt}, 5, [2]int{1, 5}},
		"a skip far past the end":      {Span{Skip: math.MaxInt, Take: math.MaxInt}, 5, [2]int{5, 5}},
		"a negative skip and take":     {Span{Skip: -3, Take: -1}, 5, [2]int{0, 0}},
		"a skip most negative":         {Span{Skip: math.MinInt, Take: 2}, 5, [2]int{0, 2}},
		"a negative row count":         {Span{Skip: 1, Take: 1}, -1, [2]int{0, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			if start, end := c.rows.In(c.n); [2]int{start, end} != c.want {
				t.Errorf("= [%d %d], want %v", start, end, c.want)
			}
		})
	}
}

func routedAt(t *testing.T, target string, secure bool, header string) *http.Request {
	t.Helper()
	r, err := http.ReadRequest(bufio.NewReader(strings.NewReader("GET " + target + " HTTP/1.1\r\nHost: forge.test\r\n" + header + "\r\n")))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if secure {
		r.TLS = &tls.ConnectionState{}
	}
	in, ok := Routed(r, "/projects/a%2Fb/repository/tree")
	if !ok {
		t.Fatalf("Routed(%s) = false, want the routed request", target)
	}
	return in
}

// The scheme is the connection's or an absolute-form target's, never one a
// client names in a header the fake does not record.
func TestANextLinkNamesTheURLTheRequestArrivedAt(t *testing.T) {
	const origin, absolute = "/fake1/api/v4/projects/a%2Fb/repository/tree?page=1", "https://forge.test/fake1/api/v4/projects/a%2Fb/repository/tree?page=1"
	const want = `://forge.test/fake1/api/v4/projects/a%2Fb/repository/tree?page=2>; rel="next"`
	for name, c := range map[string]struct {
		r      *http.Request
		scheme string
	}{
		"origin-form over plaintext":                     {routedAt(t, origin, false, ""), "http"},
		"origin-form over TLS":                           {routedAt(t, origin, true, ""), "https"},
		"origin-form over plaintext naming https itself": {routedAt(t, origin, false, "X-Forwarded-Proto: https\r\n"), "http"},
		"absolute-form https over plaintext":             {routedAt(t, absolute, false, ""), "https"},
		"absolute-form http over TLS":                    {routedAt(t, strings.Replace(absolute, "https:", "http:", 1), true, ""), "http"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := NextLink(c.r, url.Values{"page": {"2"}}); got != "<"+c.scheme+want {
				t.Errorf("NextLink = %s, want <%s%s", got, c.scheme, want)
			}
		})
	}
}

// http.StripPrefix rewrites r.URL and leaves the request target, which the
// client asked and a next link names.
func TestANextLinkKeepsTheMountAnOuterHandlerStrips(t *testing.T) {
	r, err := http.ReadRequest(bufio.NewReader(strings.NewReader("GET /outer/api/v4/projects/a%2Fb/repository/tree?page=1 HTTP/1.1\r\nHost: forge.test\r\n\r\n")))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var got string
	http.StripPrefix("/outer", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if in, ok := Routed(r, "/projects/a%2Fb/repository/tree"); ok {
			got = NextLink(in, url.Values{"page": {"2"}})
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	if want := `<http://forge.test/outer/api/v4/projects/a%2Fb/repository/tree?page=2>; rel="next"`; got != want {
		t.Errorf("NextLink below an outer StripPrefix = %s, want %s, the target as sent", got, want)
	}
}

func TestANextLinkKeepsAnInProcessRequestsMount(t *testing.T) {
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://forge.test/fake1/api/v4/projects/a%2Fb/repository/tree?page=1", http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	in, ok := Routed(r, "/projects/a%2Fb/repository/tree")
	if !ok {
		t.Fatalf("Routed = false, want the routed request")
	}
	var got string
	http.HandlerFunc(func(_ http.ResponseWriter, in *http.Request) { got = NextLink(in, url.Values{"page": {"2"}}) }).ServeHTTP(httptest.NewRecorder(), in)
	if want := `<http://forge.test/fake1/api/v4/projects/a%2Fb/repository/tree?page=2>; rel="next"`; got != want {
		t.Errorf("NextLink of an in-process request routed below its mount = %s, want %s", got, want)
	}
	if _, ok := Routed(r, "/projects/a%zz"); ok {
		t.Errorf("Routed at a path that does not decode = true, want false")
	}
}
