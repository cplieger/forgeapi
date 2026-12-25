package apps_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/forgeapi/v3/internal/leaktest"
)

// The conversion's answer is GitHub's "Create a GitHub App from a
// manifest" (https://docs.github.com/en/rest/apps/apps#create-a-github-app-from-a-manifest):
// 201 with the App's record, client_id, client_secret, webhook_secret and
// pem; 404 for a spent or expired code.
const (
	plantedCode          = "planted-manifest-code"
	plantedClientSecret  = "planted-client-secret"
	plantedWebhookSecret = "planted-webhook-secret"
	conversionRoute      = "POST /app-manifests/" + plantedCode + "/conversions"
)

func keyPEM(t *testing.T, bits int) string {
	t.Helper()
	k := rsaKey
	if bits != 2048 {
		k = func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, bits) }
	}
	pk, err := k()
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey(%d): %v", bits, err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(pk)}))
}

// manifestFake is a TLS fake answering as p where plantedCode converts once
// to App 1 with the planted secrets and key.
func manifestFake(t *testing.T, p forgeapi.Product, key string) *githubtest.Fake {
	t.Helper()
	f := githubtest.NewTLS(t, p)
	owner := forgeapi.Owner{ForgeID: 7, Login: "octo-org", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(owner)
	f.Apps.AddManifest(plantedCode, &githubtest.Manifest{
		App: githubtest.App{ID: 1, Slug: "octoapp", Name: "Octocat App", ClientID: "Iv1.8a61f9b3a7aba766", Owner: owner, Events: []string{"push"}},
		PEM: key, ClientSecret: plantedClientSecret, WebhookSecret: plantedWebhookSecret,
	})
	return f
}

// outputs is every text a client hands its consumer: its log lines and
// every counter label.
type outputs struct {
	logs   bytes.Buffer
	labels []string
	mu     sync.Mutex
}

func (o *outputs) options() []forgeapi.Option {
	note := func(parts ...any) {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.labels = append(o.labels, fmt.Sprint(parts...))
	}
	return []forgeapi.Option{
		forgeapi.WithLogger(slog.New(slog.NewJSONHandler(&o.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		forgeapi.WithCounters(forgeapi.Counters{
			UnknownEnumValue: func(f forgeapi.Family, field string) { note(f, field) },
			Retried:          func(f forgeapi.Family, op string) { note(f, op) },
			EnvelopeError:    func(f forgeapi.Family, errType string) { note(f, errType) },
			Deferred:         func(f forgeapi.Family, op string) { note(f, op) },
		}),
	}
}

// counting is a source that counts the tokens it is asked for.
type counting struct{ asked atomic.Int32 }

func (s *counting) Token(context.Context) (string, error) { s.asked.Add(1); return "ghp_example", nil }
func (*counting) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStatic }
func (*counting) State() forgeapi.CredState               { return forgeapi.CredValid }

func open(t *testing.T, f *githubtest.Fake, cred forgeapi.CredentialSource, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	conn, reach := f.Connection()
	if cred == nil {
		conn.Anonymous = true
	} else {
		conn.Credential = cred
	}
	c, err := forgeapi.Open(t.Context(), conn, append(append(reach, forgeapi.WithRetries(0)), opts...)...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestConvertManifestAnswersTheAppAndItsKeyAlone(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			key := keyPEM(t, 2048)
			f := manifestFake(t, p, key)
			var out outputs
			c := open(t, f, nil, out.options()...)
			got, err := apps.ConvertManifest(t.Context(), c, masked.NewSecret(plantedCode))
			if err != nil || got.App.ID != 1 || got.App.Slug != "octoapp" || got.App.Owner.Login != "octo-org" || got.Key.Reveal() != key {
				t.Fatalf("ConvertManifest = (%+v, %v), want App 1 and its key", got, err)
			}
			_, spent := apps.ConvertManifest(t.Context(), c, masked.NewSecret(plantedCode))
			if e := asError(t, spent); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeGone {
				t.Errorf("ConvertManifest of a spent code = %v, want %s with %q", spent, forgeapi.KindNotFound, forgeapi.CodeGone)
			}
			value, _ := json.Marshal(got)
			out.mu.Lock()
			text := strings.Join([]string{fmt.Sprintf("%+v %v", got, spent), spent.Error(), string(value), out.logs.String(), strings.Join(out.labels, " ")}, "\n")
			out.mu.Unlock()
			for _, planted := range []string{plantedCode, plantedClientSecret, plantedWebhookSecret, key} {
				if leaktest.Leak(text, planted) {
					t.Errorf("an output carries %q:\n%s", planted[:20], text)
				}
			}
			for _, r := range f.Requests() {
				if r.Authorized {
					t.Errorf("%s carried an Authorization header, want none", r.Route)
				}
			}
			if f.Sent(conversionRoute) != 2 {
				t.Errorf("the conversion was sent %d times, want once per call", f.Sent(conversionRoute))
			}
		})
	}
}

func TestConvertManifestAsksAClientsSourceForNoToken(t *testing.T) {
	f := manifestFake(t, forgeapi.ProductGHES, keyPEM(t, 2048))
	var src counting
	c := open(t, f, &src)
	if _, err := apps.ConvertManifest(t.Context(), c, masked.NewSecret(plantedCode)); err != nil {
		t.Fatalf("ConvertManifest = %v", err)
	}
	if n := src.asked.Load(); n != 0 {
		t.Errorf("the source was asked for %d tokens, want none", n)
	}
	for _, r := range f.Requests() {
		if r.Authorized {
			t.Errorf("%s carried an Authorization header, want none", r.Route)
		}
	}
}

// The key floor is the creds App key's: an RSA modulus of at least 2048
// bits.
func TestConvertManifestHoldsTheKeyToTheAppKeyFloor(t *testing.T) {
	for _, test := range []struct {
		key  string
		name string
		ok   bool
	}{
		{name: "2048_bits", key: keyPEM(t, 2048), ok: true},
		{name: "2047_bits", key: keyPEM(t, 2047)},
		{name: "not_pem", key: "not a key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := manifestFake(t, forgeapi.ProductGitHubCom, test.key)
			got, err := apps.ConvertManifest(t.Context(), open(t, f, nil), masked.NewSecret(plantedCode))
			if test.ok {
				if err != nil || got.Key.Reveal() != test.key {
					t.Errorf("ConvertManifest = %v, want the key", err)
				}
				return
			}
			if e := asError(t, err); e.Code != forgeapi.CodeAppKeyInvalid || !got.Key.IsZero() {
				t.Errorf("ConvertManifest = (%+v, %v), want %q and no key", got, err, forgeapi.CodeAppKeyInvalid)
			}
		})
	}
}

func TestConvertManifestRefusesAnEmptyCode(t *testing.T) {
	f := manifestFake(t, forgeapi.ProductGitHubCom, keyPEM(t, 2048))
	c := open(t, f, nil)
	for _, code := range []masked.Secret{{}, masked.NewSecret("")} {
		if _, err := apps.ConvertManifest(t.Context(), c, code); asError(t, err).Code != forgeapi.CodeRequestInvalid {
			t.Errorf("ConvertManifest(%v) = %v, want %q", code, err, forgeapi.CodeRequestInvalid)
		}
	}
	if got := f.Requests(); len(got) != 0 {
		t.Errorf("the fake saw %v, want nothing sent", got)
	}
}

// childEnv runs [TestConversionChild] as the child of
// [TestConvertManifestKeepsItsCodeOutOfGosHTTP2Log].
const childEnv = "FORGEAPI_TEST_APPS_CHILD"

// TestConversionChild converts plantedCode on an anonymous client of a GHES
// fake offering HTTP/2, logging to standard error, when run as the child.
func TestConversionChild(t *testing.T) {
	if os.Getenv(childEnv) == "" {
		t.Skip("run as the child of TestConvertManifestKeepsItsCodeOutOfGosHTTP2Log")
	}
	f := manifestFake(t, forgeapi.ProductGHES, keyPEM(t, 2048))
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := open(t, f, nil, forgeapi.WithLogger(logger))
	if _, err := apps.ConvertManifest(t.Context(), c, masked.NewSecret(plantedCode)); err != nil {
		t.Fatalf("ConvertManifest = %v", err)
	}
	for _, r := range f.Requests() {
		if r.Route == conversionRoute && r.Proto != "HTTP/1.1" {
			t.Errorf("the conversion arrived over %s, want HTTP/1.1", r.Proto)
		}
	}
}

// Go's HTTP/2 debug log prints a request's :path
// (https://pkg.go.dev/net/http#hdr-HTTP_2), so a code in the path travels
// on the connection's protected wire, which speaks HTTP/1 while that log
// may be on.
func TestConvertManifestKeepsItsCodeOutOfGosHTTP2Log(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConversionChild$", "-test.count=1", "-test.v")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GODEBUG=") })
	cmd.Env = append(cmd.Env, childEnv+"=1", "GODEBUG=http2debug=2")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil || !strings.Contains(stdout.String(), "--- PASS: TestConversionChild") {
		t.Fatalf("the child = %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "HTTP/2 is off on this connection") {
		t.Errorf("the child's standard error names no protected wire:\n%s", stderr.String())
	}
	if leaktest.Leak(stdout.String()+stderr.String(), plantedCode) {
		t.Errorf("the child's output carries the code:\n%s\n%s", stdout.String(), stderr.String())
	}
}
