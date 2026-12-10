package forgeapi

import (
	"net/http"
	"testing"
)

// TestGiteaAnArchivedRepositoryIsNeverRetryable holds the one cell whose whole reason for
// existing is that it must not be retried: an archived repository is a permanent
// refusal, and reporting it as transient would have a caller retry a state no rebase
// and no re-read reaches.
func TestGiteaAnArchivedRepositoryIsNeverRetryable(t *testing.T) {
	h := giteaNewRefusingHarness(t, http.StatusLocked)
	_, err := h.client.Whoami(t.Context())
	var fe *Error
	if !giteaAsError(err, &fe) {
		t.Fatalf("Whoami against an archived repository = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != CodeRepoArchived {
		t.Errorf("Whoami = code %q, want %q", fe.Code, CodeRepoArchived)
	}
	if fe.Retryable {
		t.Error("Whoami = retryable true, want false: an archived repository is a permanent refusal whose remedy is an operator unarchiving it")
	}
	if fe.Status != http.StatusLocked {
		t.Errorf("Whoami = status %d, want %d: the real status is carried always", fe.Status, http.StatusLocked)
	}
}
