package gitea

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// TestAnArchivedRepositoryIsNeverRetryable holds the one cell whose whole reason for
// existing is that it must not be retried: an archived repository is a permanent
// refusal, and reporting it as transient would have a caller retry a state no rebase
// and no re-read reaches.
func TestAnArchivedRepositoryIsNeverRetryable(t *testing.T) {
	h := newRefusingHarness(t, http.StatusLocked)
	_, err := h.client.Whoami(t.Context())
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Fatalf("Whoami against an archived repository = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != forgeapi.CodeRepoArchived {
		t.Errorf("Whoami = code %q, want %q", fe.Code, forgeapi.CodeRepoArchived)
	}
	if fe.Retryable {
		t.Error("Whoami = retryable true, want false: an archived repository is a permanent refusal whose remedy is an operator unarchiving it")
	}
	if fe.Status != http.StatusLocked {
		t.Errorf("Whoami = status %d, want %d: the real status is carried always", fe.Status, http.StatusLocked)
	}
}
