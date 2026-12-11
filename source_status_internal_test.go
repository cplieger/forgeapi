package forgeapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// refusingAfter answers token once, then refused to every later call.
type refusingAfter struct {
	refused error
	token   string
	calls   atomic.Int32
}

func (s *refusingAfter) Token(context.Context) (string, error) {
	if s.calls.Add(1) == 1 {
		return s.token, nil
	}
	return "", s.refused
}
func (*refusingAfter) Kind() CredKind   { return CredKindStatic }
func (*refusingAfter) State() CredState { return CredValid }

var quietly = WithLogger(slog.New(slog.DiscardHandler))

// sourceRefused is a refusal this module built for a source whose own
// request the forge answered status.
func sourceRefused(status int, kind codes.Kind) *transport.Failure {
	return &transport.Failure{
		Op: "Token", Code: CodeReconnectRequired, Status: status, Source: true, Kind: kind,
		Message: transport.Own("the forge refused the source's request"), Dispatch: transport.DispatchUnsent,
	}
}

// fromTheSource fails t unless err is the source's refusal at status.
func fromTheSource(t *testing.T, err error, status int) {
	t.Helper()
	if fe, ok := errors.AsType[*Error](err); !ok || !fe.Source || fe.Status != status {
		t.Errorf("the call = %v, want the source's refusal at Status %d", err, status)
	}
}

// A source's status answers the source's own request, so no operation reads
// it as the answer to a request of its own.
func TestASourcesStatusIsNotTheOperationsAnswer(t *testing.T) {
	t.Run("a_gitea_owner_read", func(t *testing.T) {
		f := newRepoListForge(map[string]repoListAnswer{
			"GET /api/v1/repos/example/a": {body: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`},
		})
		src := &refusingAfter{token: "unit-placeholder", refused: errorOf(sourceRefused(http.StatusForbidden, codes.KindForbidden), nil)}
		c := ownerClientOn(t, "gitea", f.serve(t), src, quietly)
		c.d.(*giteaClient).version = "1.22.0"
		_, err := c.ReadRepo(t.Context(), ByRef(ref(FamilyGitea, "example/a")))
		fromTheSource(t, err, http.StatusForbidden)
		if got, want := f.keys(), []string{"GET /api/v1/repos/example/a"}; !slices.Equal(got, want) {
			t.Errorf("ReadRepo sent %v, want %v", got, want)
		}
	})
	t.Run("a_gitea_owner_read_the_source_throttled", func(t *testing.T) {
		f := newRepoListForge(map[string]repoListAnswer{
			repoListGitea: {body: repoRows(`{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`)},
		})
		src := &refusingAfter{token: "unit-placeholder", refused: errorOf(sourceRefused(http.StatusTooManyRequests, codes.KindRateLimited), nil)}
		c := ownerClientOn(t, "gitea", f.serve(t), src, quietly, WithRetries(0))
		c.d.(*giteaClient).version = "1.22.0"
		page, err := c.ListRepos(t.Context(), WithPageBound(1))
		fromTheSource(t, err, http.StatusTooManyRequests)
		if page.Partial != nil {
			t.Errorf("ListRepos marked its rows %+v, want the source's refusal and no partial page", page.Partial)
		}
	})
	t.Run("a_gitlab_token_kind_read", func(t *testing.T) {
		f := newRepoListForge(map[string]repoListAnswer{gitlabUserRoute: {body: `{"id":7,"username":"someone"}`}})
		src := &refusingAfter{token: "glpat-unit-placeholder", refused: errorOf(sourceRefused(http.StatusForbidden, codes.KindForbidden), nil)}
		_, err := ownerClientOn(t, "gitlab", f.serve(t), src, quietly).Whoami(t.Context())
		fromTheSource(t, err, http.StatusForbidden)
	})
	t.Run("a_version_read", func(t *testing.T) {
		refused := sourceRefused(http.StatusForbidden, codes.KindForbidden)
		h := ownerClientOn(t, "gitlab", newRepoListForge(nil).serve(t), tokens("unit-placeholder"), quietly).d.(*gitlabClient).versions
		state, held, err := h.outcome(t.Context(), "ReadVersion", versionAnswer{}, refused)
		if state != VersionUnread || held != nil || !errors.Is(err, refused) {
			t.Errorf("the version read = %v, %v, %v, want it unread with the source's refusal answered", state, held, err)
		}
	})
}
