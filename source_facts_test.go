package forgeapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// installationSource is a source of kind CredKindAppInstallation; facts, when
// set, are what a module source would report of its token.
type installationSource struct{ facts *transport.SourceFacts }

func (installationSource) Token(context.Context) (string, error) {
	return "installation-placeholder", nil
}
func (installationSource) Kind() CredKind   { return CredKindAppInstallation }
func (installationSource) State() CredState { return CredValid }

// describedSource is an installationSource that reports its facts.
type describedSource struct{ installationSource }

func (s describedSource) Facts() transport.SourceFacts { return *s.facts }

func TestTheClientReadsOnlyTheFactsItsSourceReports(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Github-Request-Id", "EXAMPLE:REQUEST:ID")
		if strings.HasSuffix(r.URL.Path, "/versions") {
			_, _ = io.WriteString(w, `["2026-03-10"]`)
			return
		}
		_, _ = io.WriteString(w, `[]`)
	}))
	t.Cleanup(srv.Close)
	instance := strings.ToLower(srv.URL)
	whole := transport.SourceFacts{Installation: 42, App: 7, WholeGrant: true}
	narrowed := transport.SourceFacts{Installation: 43, App: 7}
	for name, tc := range map[string]struct {
		src   CredentialSource
		want  transport.SourceFacts
		quota Quota
	}{
		"a_consumer_source_reporting_nothing": {src: installationSource{}, quota: Quota{Instance: instance, Kind: QuotaPending}},
		"a_whole_grant":                       {src: describedSource{installationSource{&whole}}, want: whole, quota: Quota{Instance: instance, Kind: QuotaInstallation, ID: 42}},
		"a_narrowed_grant":                    {src: describedSource{installationSource{&narrowed}}, want: narrowed, quota: Quota{Instance: instance, Kind: QuotaInstallation, ID: 43}},
	} {
		t.Run(name, func(t *testing.T) {
			var quotas []Quota
			var mu sync.Mutex
			hook := WithAttemptHook(AttemptHook{Before: func(_ context.Context, a Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				quotas = append(quotas, a.Quota)
				return nil
			}})
			client, err := Open(t.Context(), Connection{WebBaseURL: srv.URL, Family: FamilyGitHub, Credential: tc.src},
				WithWireTransport(srv.Client().Transport), WithPrivateAddresses(true), hook,
				WithLogger(slog.New(slog.DiscardHandler)))
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			defer client.Close()
			if got := client.d.wire().Facts(); got != tc.want {
				t.Errorf("the client reads facts %+v, want %+v", got, tc.want)
			}
			if _, err := client.ListRepos(t.Context(), WithPageBound(1)); err != nil {
				t.Fatalf("ListRepos = %v, want a page", err)
			}
			if len(quotas) == 0 {
				t.Fatal("ListRepos ran no attempt")
			}
			for _, q := range quotas {
				if tc.quota.Kind == QuotaPending {
					q.ID = 0
				}
				if q != tc.quota {
					t.Errorf("an attempt carried %+v, want %+v", q, tc.quota)
				}
			}
		})
	}
}
