package forgeapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// TestEveryProductAnswersItsPublishedPacing holds CapPacing and the figures
// beside it per product: github.com's published secondary limits answered
// yes, an Enterprise Server unknown because its administrator sets them, and
// GitLab, Gitea and Forgejo no with zero figures.
func TestEveryProductAnswersItsPublishedPacing(t *testing.T) {
	routes := map[string]string{githubMetaRoute: `{}`, githubVersionsRoute: githubServedVersions}
	t.Run("github_com", func(t *testing.T) {
		in := githubNewHarness(t, routes).instance
		githubWithWitness(in)
		driver, err := githubOpen(&Connection{WebBaseURL: "https://github.com", APIBaseURL: in.server.URL + "/api/v3"}, time.Now,
			WithWireTransport(in.server.Client().Transport), WithCredentialSource(githubTestCredential{}),
			WithPlaintextHTTP(true), WithPrivateAddresses(true), WithLogger(slog.New(slog.DiscardHandler)))
		if err != nil {
			t.Fatalf("Setup: githubOpen(github.com) = %v", err)
		}
		caps, err := (&Client{d: driver}).ConnectionCaps(t.Context())
		if err != nil {
			t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
		}
		want := Pacing{
			Writes: []Window{{Limit: 80, Per: time.Minute}, {Limit: 500, Per: time.Hour}},
			CPU:    90 * time.Second, CPUGraphQL: 60 * time.Second, CPUWindow: time.Minute,
			PointsREST: 900, PointsGraph: 2000, Concurrent: 100,
		}
		got := caps.Pacing
		if !slices.Equal(got.Writes, want.Writes) || got.CPU != want.CPU || got.CPUGraphQL != want.CPUGraphQL || got.CPUWindow != want.CPUWindow ||
			got.PointsREST != want.PointsREST || got.PointsGraph != want.PointsGraph || got.Concurrent != want.Concurrent {
			t.Errorf("Pacing = %+v, want GitHub's published figures %+v", got, want)
		}
		if s, ev := caps.Caps[CapPacing], caps.Ev[CapPacing]; s != SupportYes || ev.Source != EvidenceDefault || ev.Detail == "" {
			t.Errorf("CapPacing = %v, %+v, want yes with its evidence", s, ev)
		}
	})
	t.Run("an_enterprise_server", func(t *testing.T) {
		h := githubNewHarness(t, routes)
		githubWithWitness(h.instance)
		caps, err := h.client.ConnectionCaps(t.Context())
		if err != nil {
			t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
		}
		checkUnpaced(t, caps, SupportUnknown, "set by the instance's administrator")
	})
	t.Run("gitlab", func(t *testing.T) {
		h := gitlabNewHarness(t, map[string]string{gitlabMetadataRoute: `{"version":"18.4.0"}`})
		h.instance.answerHeader(gitlabHeaderMeta, `{"correlation_id":"example","version":"1"}`)
		caps, err := h.client.ConnectionCaps(t.Context())
		if err != nil {
			t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
		}
		checkUnpaced(t, caps, SupportNo, "the product publishes no secondary limits of this kind")
	})
	for name, answers := range map[string][2]string{
		"gitea":   {`{"version":"1.24.0"}`, `{"info":{"title":"Gitea API"},"paths":{}}`},
		"forgejo": {`{"version":"16.0.0-dev-753-6bcc6da0+gitea-1.22.0"}`, `{"info":{"title":"Forgejo API"},"paths":{}}`},
	} {
		t.Run(name, func(t *testing.T) {
			in := giteaNewInstance()
			in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body := `{"message":"not found"}`
				switch r.URL.EscapedPath() {
				case "/api/v1/version":
					body = answers[0]
				case "/swagger.v1.json":
					body = answers[1]
				default:
					w.WriteHeader(http.StatusNotFound)
				}
				if _, err := w.Write([]byte(body)); err != nil {
					t.Errorf("Setup: writing the answer for %s: %v", r.URL.Path, err)
				}
			}))
			t.Cleanup(in.server.Close)
			caps, err := giteaNewHarnessOver(t, in, time.Now).client.ConnectionCaps(t.Context())
			if err != nil {
				t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
			}
			if (caps.Product == ProductForgejo) != (name == "forgejo") {
				t.Fatalf("Setup: ConnectionCaps = product %v, want %s", caps.Product, name)
			}
			checkUnpaced(t, caps, SupportNo, "the product publishes no secondary limits of this kind")
		})
	}
}

// checkUnpaced holds caps to zero pacing figures and CapPacing answered want
// with the evidence detail.
func checkUnpaced(t *testing.T, caps ConnectionCaps, want Support, detail string) {
	t.Helper()
	if p := caps.Pacing; p.Writes != nil || p.CPU != 0 || p.CPUGraphQL != 0 || p.CPUWindow != 0 || p.PointsREST != 0 || p.PointsGraph != 0 || p.Concurrent != 0 {
		t.Errorf("Pacing = %+v, want zero: the product publishes no figures for this instance", p)
	}
	if s, ev := caps.Caps[CapPacing], caps.Ev[CapPacing]; s != want || ev.Detail != detail {
		t.Errorf("CapPacing = %v, %+v, want %v with %q", s, ev, want, detail)
	}
}
