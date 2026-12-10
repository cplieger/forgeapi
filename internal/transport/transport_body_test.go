package transport

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// drainFailure is the Debug line httpclient.Drain logs through slog's default logger
// when the body it drains cannot be read, as a body already closed cannot.
const drainFailure = "failed to drain response body"

// processLog captures slog's default logger at Debug for the test. Serial: the
// default is process-wide.
func processLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestAnAnswerReadWholeIsClosedWithoutADrainFailure(t *testing.T) {
	logged := processLog(t)
	srv, _ := answering(t)
	c := openTestConn(t, Config{WebBaseURL: srv.URL})
	read := documentRead()
	read.AbsoluteURL = srv.URL + "/graphql"
	if _, err := c.Do(t.Context(), read); err != nil {
		t.Fatalf("Do(a document read) = %v, want nil", err)
	}
	if strings.Contains(logged.String(), drainFailure) {
		t.Errorf("Do(a document read) logged %q, want nothing drained from the body it read whole and closed:\n%s", drainFailure, logged)
	}
}
