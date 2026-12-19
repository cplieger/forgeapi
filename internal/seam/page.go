package seam

import (
	"context"
	"math"
	"net/http"
	"net/url"
)

// Span is the rows of a list a request selects: past Skip rows, at most Take
// of them.
type Span struct{ Skip, Take int }

// In is s's rows of n as offsets, each bound clamped first, so no Skip or
// Take a request names overflows.
func (s Span) In(n int) (start, end int) {
	n = max(n, 0)
	start = min(max(s.Skip, 0), n)
	return start, start + min(max(s.Take, 0), n-start)
}

// Page is page Number, from 1, of a list at Size rows a page, each read as 1
// where lower.
type Page struct{ Number, Size int }

// In is p's rows of n as offsets, the rows past the end where p lies there,
// with no overflow whatever Number and Size a request names.
func (p Page) In(n int) (start, end int) {
	number, size := max(p.Number, 1), max(p.Size, 1)
	skip := math.MaxInt
	if number-1 <= math.MaxInt/size {
		skip = (number - 1) * size
	}
	return Span{Skip: skip, Take: size}.In(n)
}

type arrivalKey struct{}

// Routed is r as a fake's mux routes it, at the escaped path decoded; false
// where escaped does not decode. It keeps the absolute URL r arrived at for
// [NextLink]: an absolute-form target's own scheme, else https where
// X-Forwarded-Proto names it (as a fake's plaintext reroute of an HTTPS
// request does), else that of r's connection.
func Routed(r *http.Request, escaped string) (*http.Request, bool) {
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		return nil, false
	}
	in := r.Clone(context.WithValue(r.Context(), arrivalKey{}, arrival(r)))
	in.URL.Path, in.URL.RawPath = decoded, escaped
	return in, true
}

func arrival(r *http.Request) url.URL {
	if at, ok := r.Context().Value(arrivalKey{}).(url.URL); ok {
		return at
	}
	at := url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path, RawPath: r.URL.RawPath}
	switch {
	case r.URL.IsAbs():
		at.Scheme, at.Host = r.URL.Scheme, r.URL.Host
	case r.TLS != nil, r.Header.Get("X-Forwarded-Proto") == "https":
		at.Scheme = "https"
	}
	return at
}

// NextLink is the Link field naming the page of r that query q asks for,
// at the absolute URL r arrived at, as the forges write one.
func NextLink(r *http.Request, q url.Values) string {
	at := arrival(r)
	at.RawQuery = q.Encode()
	return "<" + at.String() + `>; rel="next"`
}
