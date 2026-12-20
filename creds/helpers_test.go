package creds_test

import (
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// sourceErr is err's *forgeapi.Error, failing t where it is not code or not
// the source's own: Source true and status, the status of the forge's answer
// to the source's own request, zero where it read none, and Anonymous false:
// no client built it.
func sourceErr(t *testing.T, err error, code string, status int) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v, want a *forgeapi.Error with %q", err, code)
		return &forgeapi.Error{}
	}
	if fe.Code != code || !fe.Source || fe.Status != status || fe.Anonymous {
		t.Errorf("error %v with Source %v, Status %d and Anonymous %v, want %q from the source at Status %d, Anonymous false", err, fe.Source, fe.Status, fe.Anonymous, code, status)
	}
	return fe
}

func codeOf(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return fe.Code
	}
	return ""
}

func answer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}
