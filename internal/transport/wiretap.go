package transport

import "net/http"

// tapped tells its tap of every request its wire is handed and of the
// status it answered.
type tapped struct {
	next http.RoundTripper
	tap  func(WireRecord)
}

func (t tapped) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	rec := WireRecord{Method: r.Method, Path: r.URL.EscapedPath()}
	if err == nil {
		rec.Status = resp.StatusCode
	}
	t.tap(rec)
	return resp, err
}
