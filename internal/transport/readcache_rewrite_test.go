package transport

import (
	"net/http"
	"testing"
)

// rewritePosition is one place a test rewriter sits above the cache guard, which
// no option reaches; it is assembled from [Open]'s steps, so the retry layer, the
// hook and the guard under them are the real ones.
type rewritePosition struct {
	assemble func(t *testing.T, conn Config, rewrite func(http.RoundTripper) http.RoundTripper, extra ...option) *Conn
	name     string
}

var rewritePositions = []rewritePosition{
	{name: "above_the_retry_layer", assemble: func(t *testing.T, conn Config, rewrite func(http.RoundTripper) http.RoundTripper, extra ...option) *Conn {
		t.Helper()
		return openRewritten(t, conn, nil, rewrite, extra...)
	}},
	{name: "per_attempt", assemble: func(t *testing.T, conn Config, rewrite func(http.RoundTripper) http.RoundTripper, extra ...option) *Conn {
		t.Helper()
		return openRewritten(t, conn, rewrite, nil, extra...)
	}},
}

// openRewritten is [openTestConn] with perAttempt wrapping each attempt beneath
// the hook, between the read cache's keying and its guard, and aboveRetries
// wrapping each retry client, either nil for none.
func openRewritten(t *testing.T, conn Config, perAttempt, aboveRetries func(http.RoundTripper) http.RoundTripper, extra ...option) *Conn {
	t.Helper()
	set := settingsFor(loopbackOptions(extra...)...)
	c, chain, err := newConn(&conn, set, testOptions())
	if err != nil {
		t.Fatalf("Setup: newConn(%q): %v", conn.WebBaseURL, err)
	}
	if perAttempt != nil {
		h := chain.(hooked)
		h.next = perAttempt(h.next)
		chain = h
	}
	c.retryClients(chain, set)
	if aboveRetries != nil {
		c.read.Transport = aboveRetries(c.read.Transport)
		c.mutate.Transport = aboveRetries(c.mutate.Transport)
	}
	t.Cleanup(c.Close)
	return c
}
