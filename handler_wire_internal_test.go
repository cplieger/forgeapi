package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
)

// handlerWire answers each request from the handler in memory: in a synctest
// bubble a goroutine blocked on a socket is not durably blocked and keeps the
// bubble's clock from advancing. Before the handler runs it fires the client
// trace's WroteHeaderField, the event that marks an attempt as possibly
// dispatched, as net/http does once it starts writing a request. A context
// that has ended when the handler returns wins over the recorder's response.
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
