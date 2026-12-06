package transport

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/go/masked"
)

// option and listOption stand in for the root's options: each setter writes one
// field of Settings or ListSettings, as its root twin does.
type (
	option     func(*Settings)
	listOption func(*ListSettings)
)

// resolve is the root's Resolve: its defaults, then every option in order.
func resolve(opts ...option) Settings {
	s := Settings{
		Bounds: Bounds{
			ListPages: 3, StatusPages: 3, StatusReadsPerInterval: 20, Retries: 2,
			ReadConcurrency: 2, MutationConcurrency: 1, OperationTimeout: 20 * time.Second,
			StatusTimePerInterval: DefaultStatusTimePerInterval, MutationInterval: time.Second,
		},
		MutationReserve: 50,
		Mutations:       true,
		ReadCacheBytes:  32 << 20,
	}
	for _, o := range opts {
		o(&s)
	}
	return s
}

// resolveList is the root's ResolveList for the cases here, which name only
// well-formed settings: the default page bound, then every option in order.
func resolveList(opts ...listOption) (ListSettings, error) {
	s := ListSettings{PageBound: 100}
	for _, o := range opts {
		o(&s)
	}
	if s.PageBound <= 0 || !ValidCursor(s.After) {
		return ListSettings{}, local(codes.CursorInvalid, "list settings are not well formed")
	}
	return s, nil
}

func withMutations(allowed bool) option { return func(s *Settings) { s.Mutations = allowed } }

func withRetries(n int) option { return func(s *Settings) { s.Bounds.Retries = n } }

func withReadConcurrency(n int) option { return func(s *Settings) { s.Bounds.ReadConcurrency = n } }

func withMutationConcurrency(n int) option {
	return func(s *Settings) { s.Bounds.MutationConcurrency = n }
}

func withStatusReadsPerInterval(n int) option {
	return func(s *Settings) { s.Bounds.StatusReadsPerInterval = n }
}

func withOperationTimeout(d time.Duration) option {
	return func(s *Settings) { s.Bounds.OperationTimeout = d }
}

func withStatusTimePerInterval(d time.Duration) option {
	return func(s *Settings) { s.Bounds.StatusTimePerInterval = d }
}

func withMutationInterval(d time.Duration) option {
	return func(s *Settings) { s.Bounds.MutationInterval = d }
}

func withMutationReserve(n int) option { return func(s *Settings) { s.MutationReserve = n } }

func withReadCache(maxBytes int64) option { return func(s *Settings) { s.ReadCacheBytes = maxBytes } }

func withCredentialSource(src credentialSource) option {
	return func(s *Settings) { s.Credential = maskedSource(src) }
}

func withWireTransport(rt http.RoundTripper) option {
	return func(s *Settings) { s.WireTransport = rt }
}

func withRequestObserver(wrap func(http.RoundTripper) http.RoundTripper) option {
	return func(s *Settings) { s.RequestObserver = wrap }
}

func withAttemptObserver(wrap func(http.RoundTripper) http.RoundTripper) option {
	return func(s *Settings) { s.AttemptObserver = wrap }
}

func withLogger(l *slog.Logger) option { return func(s *Settings) { s.Logger = l } }

func withCounters(c Counters) option { return func(s *Settings) { s.Counters = c } }

func withPrivateAddresses(allowed bool) option {
	return func(s *Settings) { s.PrivateAddresses = allowed }
}

func withPlaintextHTTP(allowed bool) option { return func(s *Settings) { s.PlaintextHTTP = allowed } }

func withPageBound(n int) listOption { return func(s *ListSettings) { s.PageBound = n } }

func withOwner(owner string) listOption {
	return func(s *ListSettings) { s.Owner, s.OwnerSet = owner, true }
}

// credKind and credState twin the root's CredKind and CredState, which the
// transport never reads, so the test credentials keep the root's method set.
type (
	credKind  int
	credState int
)

const (
	credKindStatic credKind = iota + 1
	credKindAppInstallation
)

const credValid credState = 1

// credentialSource is the root's CredentialSource as these tests implement it.
type credentialSource interface {
	Token(ctx context.Context) (string, error)
	Kind() credKind
	State() credState
}

// maskedSource hands src to the transport as the root's sourceAdapter does:
// each token masked at once, Ready from State, and Discard, where src has it,
// revealing the refused token only to src.
func maskedSource(src credentialSource) Credential {
	if src == nil {
		return nil
	}
	m := maskingSource{src: src}
	if d, ok := src.(interface{ Discard(token string) bool }); ok {
		return discardingCredential{maskingSource: m, discard: d.Discard}
	}
	return m
}

type maskingSource struct{ src credentialSource }

func (m maskingSource) Token(ctx context.Context) (masked.Secret, error) {
	tok, err := m.src.Token(ctx)
	if err != nil {
		return masked.Secret{}, err
	}
	return masked.NewSecret(tok), nil
}

func (m maskingSource) Ready() bool { return m.src.State() == credValid }

type discardingCredential struct {
	discard func(token string) bool
	maskingSource
}

func (d discardingCredential) Discard(token masked.Secret) bool { return d.discard(token.Reveal()) }

// CapRerunChecks and EvidenceMetadata twin the root's constants of those names,
// a capability and an evidence source the transport's refusals carry as text.
const (
	CapRerunChecks   = "rerun_checks"
	EvidenceMetadata = "metadata"
)
