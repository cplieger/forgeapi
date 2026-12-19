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

// First is rows up to a GraphQL selection's fixed first: n, which a forge
// answers whatever a seeded row holds past it.
func First[T any](rows []T, n int) []T {
	_, end := Span{Take: n}.In(len(rows))
	return rows[:end]
}

type arrivalKey struct{}

// Routed is r as a fake's mux routes it, at the escaped path decoded; false
// where escaped does not decode. It keeps the absolute URL r arrived at for
// [NextLink]: the request target as sent, which an outer handler's rewrite
// of r.URL leaves, else r.URL for a request handed over in process; an
// absolute-form target's own scheme and host, else r's connection's.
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
	target := r.URL
	if sent, err := url.ParseRequestURI(r.RequestURI); err == nil {
		target = sent
	}
	at := url.URL{Scheme: "http", Host: r.Host, Path: target.Path, RawPath: target.RawPath}
	switch {
	case target.IsAbs():
		at.Scheme, at.Host = target.Scheme, target.Host
	case r.TLS != nil:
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
