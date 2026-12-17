package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
)

// handlerWire answers each request from the handler in memory, so a test can run
// in a synctest bubble, which cannot hold a listener's socket. It reports the
// request written to the request's client trace before the handler runs, as
// net/http does before the instance sees it. If the request's context has ended
// when the handler returns, it returns that error instead of the recorder's
// response.
type handlerWire func(http.ResponseWriter, *http.Request)

func (h handlerWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if trace := httptrace.ContextClientTrace(r.Context()); trace != nil && trace.WroteHeaderField != nil {
		trace.WroteHeaderField("Host", []string{r.Host})
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}
