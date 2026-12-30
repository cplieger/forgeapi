package forge

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// own is a type of this module answering its own token beside a genuine
// acquisition's facts.
type own struct{ facts forgeapi.SourceFacts }

func (own) Token() masked.Secret          { return masked.NewSecret("consumer-token") }
func (o own) Facts() forgeapi.SourceFacts { return o.facts }

// dressed embeds a genuine acquisition and declares its own Token.
type dressed struct{ forgeapi.Acquisition }

func (dressed) Token() masked.Secret { return masked.NewSecret("consumer-token") }

// answering hands the client what reshape makes of each genuine acquisition.
type answering struct {
	src     *creds.AppJWTSource
	reshape func(forgeapi.Acquisition) forgeapi.Acquisition
}

func (a answering) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	got, err := a.src.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return a.reshape(got), nil
}

func (answering) Token(context.Context) (string, error) { return "consumer-token", nil }
func (answering) Kind() forgeapi.CredKind               { return forgeapi.CredKindAppJWT }
func (answering) State() forgeapi.CredState             { return forgeapi.CredValid }

func TestOnlyTheGenuineAcquisitionIsSent(t *testing.T) {
	pk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key, err := creds.NewAppKey("123456", pk)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		reshape func(forgeapi.Acquisition) forgeapi.Acquisition
		sent    bool
	}{
		"its own type beside genuine facts": {reshape: func(a forgeapi.Acquisition) forgeapi.Acquisition { return own{a.Facts()} }},
		"a dressed genuine acquisition":     {reshape: func(a forgeapi.Acquisition) forgeapi.Acquisition { return dressed{a} }},
		"the genuine acquisition":           {reshape: func(a forgeapi.Acquisition) forgeapi.Acquisition { return a }, sent: true},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var auths []string
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				auths = append(auths, r.Header.Get("Authorization"))
				mu.Unlock()
				w.Header().Set("X-GitHub-Request-Id", "1")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v3/versions":
					_, _ = io.WriteString(w, `["2026-03-10"]`)
				case "/api/v3/repos/example/a":
					_, _ = io.WriteString(w, `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization","html_url":"https://forge.example/example"}}`)
				default:
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, `{"message":"Not Found"}`)
				}
			}))
			defer srv.Close()
			conn := forgeapi.Connection{
				WebBaseURL: srv.URL, Family: forgeapi.FamilyGitHub,
				CABytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}),
			}
			opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
			src, err := creds.NewAppJWTSource(conn, key, opts...)
			if err != nil {
				t.Fatal(err)
			}
			conn.Credential = answering{src: src, reshape: tc.reshape}
			c, err := forgeapi.Open(t.Context(), conn, opts...)
			if err == nil {
				defer c.Close()
				ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/a", DisplayPath: "example/a"}
				ref.ID = ref.Encode()
				_, err = c.ReadRepo(t.Context(), forgeapi.ByRef(ref))
			}
			mu.Lock()
			defer mu.Unlock()
			if slices.Contains(auths, "Bearer consumer-token") {
				t.Errorf("consumer-token reached the wire")
			}
			fe, _ := errors.AsType[*forgeapi.Error](err)
			switch {
			case tc.sent && (err != nil || !slices.ContainsFunc(auths, func(a string) bool { return strings.HasPrefix(a, "Bearer ey") })):
				t.Errorf("the read = %v, the fake saw %q, want it sent with the App's JWT", err, auths)
			case !tc.sent && (fe == nil || fe.Code != forgeapi.CodeReconnectRequired || slices.ContainsFunc(auths, func(a string) bool { return a != "" })):
				t.Errorf("the read = %v, the fake saw %q, want CodeReconnectRequired with nothing authenticated sent", err, auths)
			}
		})
	}
}
