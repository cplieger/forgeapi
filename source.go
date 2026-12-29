package forgeapi

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// adapt wraps conn's source as the credential of a client of product p
// opened under opts, nil for none. The transport finds Discard by type
// assertion, so the wrapper has it exactly where the source does. An
// [Acquirer] is held to the digest of conn's destination under opts, taken
// here once for the client's life.
func adapt(conn *Connection, opts []Option, p transport.Product) (transport.Credential, error) {
	src := conn.Credential
	if src == nil {
		return nil, nil
	}
	a := &sourceAdapter{src: src, product: limits.Product(p), appJWT: src.Kind() == CredKindAppJWT}
	if acq, ok := src.(Acquirer); ok {
		d, err := DestinationOf(*conn, opts...)
		if err != nil {
			return nil, err
		}
		sum := d.Digest()
		a.acquire, a.destination = acq.Acquire, string(sum[:])
		a.account, a.accountID = namedAccount(src, acq)
	}
	if d, ok := src.(Discarder); ok {
		return discardingAdapter{sourceAdapter: a, discard: d.Discard}, nil
	}
	return a, nil
}

// admittedName names the one [Acquisition] type the adapter reads: package
// creds' unexported acquisition. Renaming either breaks every creds source.
const (
	admittedPath = "github.com/cplieger/forgeapi/v3/creds"
	admittedName = "acquisition"
)

// sourceAdapter masks each token src answers before the transport sees it,
// answers src's failures as a [transport.SourceRefusal], and holds its client
// to one credential: the first token src answers, or, where that came in an
// admitted acquisition vouching an identity, every token vouching the same.
// Any other ends the client's use of src.
type sourceAdapter struct {
	src CredentialSource
	// appJWT is whether src signs as a GitHub App itself, asked once: a stored
	// source reads its row to answer.
	appJWT  bool
	acquire func(context.Context) (Acquisition, error)
	// end is the refusal every attempt answers once the client's use of src
	// ended, nil before.
	end func() *transport.SourceRefusal
	// app and installation are the App JWT transport and the installation
	// of the last admitted acquisition, nil and 0 where it carried none.
	app          *transport.Conn
	first        masked.Secret
	identity     string
	destination  string
	installation int64
	// account and accountID are what src names before any token,
	// QuotaPending where it names none.
	account   transport.QuotaKind
	accountID int64
	mu        sync.Mutex
	product   limits.Product
}

var _ transport.Accounted = (*sourceAdapter)(nil)

// Account is the account src names before any token, so the client is
// admitted on it from its first attempt.
func (a *sourceAdapter) Account() (kind transport.QuotaKind, id int64) { return a.account, a.accountID }

func (a *sourceAdapter) Token(ctx context.Context) (transport.Acquired, error) {
	if end := a.ended(); end != nil {
		return transport.Acquired{}, end()
	}
	if a.acquire == nil {
		tok, err := a.src.Token(ctx)
		if err != nil {
			return transport.Acquired{}, a.refusal(ctx, err)
		}
		return a.keep(transport.Acquired{Token: masked.NewSecret(tok)}, "")
	}
	got, err := a.acquire(ctx)
	if err != nil {
		return transport.Acquired{}, a.refusal(ctx, err)
	}
	acq, facts, ok := admitted(got)
	if !ok || acq.Token.IsZero() {
		return transport.Acquired{}, nil
	}
	if facts.Destination != a.destination {
		a.mu.Lock()
		if a.end == nil {
			a.end = errOtherDestination
		}
		end := a.end
		a.mu.Unlock()
		return transport.Acquired{}, end()
	}
	kept, err := a.keep(acq, facts.Identity)
	if w, ok := got.(link.AppWired); ok && err == nil {
		a.mu.Lock()
		a.app, a.installation = w.AppWire(), facts.Installation
		a.mu.Unlock()
	}
	return kept, err
}

// peekedSources name the creds sources that answer [link.Peeking]: those
// whose account can be known before any token.
var peekedSources = []string{"AppSource", "AppJWTSource"}

// namedAccount is the account src, a creds App or App JWT source, names
// before any token, read through acq under [link.Peeking], and QuotaPending
// for any other source, which is never asked. [checkBound] has held src to
// the client's destination.
func namedAccount(src CredentialSource, acq Acquirer) (kind transport.QuotaKind, id int64) {
	t := reflect.TypeOf(src)
	if t.Kind() != reflect.Pointer || t.Elem().PkgPath() != admittedPath || !slices.Contains(peekedSources, t.Elem().Name()) {
		return transport.QuotaPending, 0
	}
	got, err := acq.Acquire(link.Peeking(context.Background()))
	_, facts, ok := admitted(got)
	switch {
	case err != nil || !ok:
	case facts.Installation > 0:
		return transport.QuotaInstallation, facts.Installation
	case facts.App > 0:
		return transport.QuotaApp, facts.App
	}
	return transport.QuotaPending, 0
}

// refusal is src's failure as the transport reads it: the operation's own
// context ending answers its sentinel.
func (a *sourceAdapter) refusal(ctx context.Context, err error) error {
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	return sourceRefusal(err, a.product)
}

// admitted is got's token and facts where got is a creds acquisition, the
// facts the transport reads beside the token, and false for any other value.
func admitted(got Acquisition) (transport.Acquired, SourceFacts, bool) {
	if got == nil {
		return transport.Acquired{}, SourceFacts{}, false
	}
	if t := reflect.TypeOf(got); t.PkgPath() != admittedPath || t.Name() != admittedName {
		return transport.Acquired{}, SourceFacts{}, false
	}
	f := got.Facts()
	return transport.Acquired{Token: got.Token(), Facts: transport.SourceFacts{
		Installation: f.Installation, App: f.App, WholeGrant: f.WholeGrant,
	}}, f, true
}

// keep answers acq where it holds to the client's first acquisition: under
// the identity the first vouched, else with the first token. A zero token
// passes, since the transport refuses it on its own.
func (a *sourceAdapter) keep(acq transport.Acquired, identity string) (transport.Acquired, error) {
	if acq.Token.IsZero() {
		return acq, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.end != nil:
		return transport.Acquired{}, a.end()
	case a.first.IsZero():
		a.first, a.identity = acq.Token, identity
		return acq, nil
	case a.identity != "" && identity == a.identity:
		return acq, nil
	case a.identity == "" && a.first.Equal(acq.Token):
		return acq, nil
	}
	a.end = errTokenChanged
	return transport.Acquired{}, a.end()
}

// tokenKindOf is classify applied to the first token cred answered: the only
// token the client sends. It is unknown before cred answered one and for a
// credential the root did not wrap.
func tokenKindOf(cred transport.Credential, classify func(token string) TokenKind) TokenKind {
	a := adapterOf(cred)
	if a == nil {
		return TokenUnknown
	}
	a.mu.Lock()
	first := a.first
	a.mu.Unlock()
	if first.IsZero() {
		return TokenUnknown
	}
	return classify(first.Reveal())
}

// isAppJWT reports whether cred signs as a GitHub App itself.
func isAppJWT(cred transport.Credential) bool {
	a := adapterOf(cred)
	return a != nil && a.appJWT
}

// appWireOf is the App JWT transport and the installation of the last
// acquisition cred admitted, nil and 0 where it holds none.
func appWireOf(cred transport.Credential) (app *transport.Conn, installation int64) {
	a := adapterOf(cred)
	if a == nil {
		return nil, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.app, a.installation
}

// adapterOf is the adapter cred is, nil for a credential the root did not
// wrap.
func adapterOf(cred transport.Credential) *sourceAdapter {
	switch c := cred.(type) {
	case *sourceAdapter:
		return c
	case discardingAdapter:
		return c.sourceAdapter
	}
	return nil
}

func (a *sourceAdapter) ended() func() *transport.SourceRefusal {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.end
}

// Ready is false only where the source says a token cannot be had now; every
// other state, CredUnknown included, is asked for a token. Once the client's
// use of src ended it is true, so a write answers that refusal from Token
// rather than a retryable deferral.
func (a *sourceAdapter) Ready() bool {
	if a.ended() != nil {
		return true
	}
	s := a.src.State()
	return s != CredRefreshing && s != CredReconnectRequired
}

type discardingAdapter struct {
	discard func(token string) bool
	*sourceAdapter
}

// Discard reveals the refused token only to the source that answered it.
func (a discardingAdapter) Discard(token masked.Secret) bool { return a.discard(token.Reveal()) }

// errTokenChanged is the first-token boundary's refusal: nothing is sent and no
// retry can succeed on this client.
func errTokenChanged() *transport.SourceRefusal {
	return &transport.SourceRefusal{Failure: transport.Failure{
		Code: CodeReconnectRequired, Kind: codes.Kind(KindUnauthorized),
		Message: transport.Own("the credential source changed its token; open a new client"),
	}}
}

// errOtherDestination refuses a creds acquisition fixed to another destination
// than the client's: nothing is sent and no retry can succeed on this client.
func errOtherDestination() *transport.SourceRefusal {
	return &transport.SourceRefusal{Failure: transport.Failure{
		Code: CodeConnectionInvalid, Kind: codes.KindUnknown,
		Message: transport.Own("the credential source's token is for another destination than this connection"),
	}}
}

const (
	textSourceRefused = "the credential source refused"
	textSourceFailed  = "the credential source failed"
)

// sourceRefusal is err as a client of product p answers it. An error the module
// built is answered from its private copy, whatever the source edited; a
// consumer's *Error keeps only the machine fields that validate, its Status
// only where it is an HTTP status, its Pool only where it names one of p's
// pools; anything else is CodeSourceFailed. The source's own error is kept
// only behind a [transport.Cause].
func sourceRefusal(err error, p limits.Product) *transport.SourceRefusal {
	fe, ok := errors.AsType[*Error](err)
	switch {
	case ok && fe.origin != nil:
		f := *fe.origin
		f.Needs = slices.Clone(f.Needs)
		var kept error
		if f.Refusal != nil {
			kept = transport.KeepCause(f.Refusal, f.Message.String())
		}
		f.Refusal = nil
		return &transport.SourceRefusal{Failure: f, Refusal: kept}
	case ok:
		f := transport.Failure{
			Retryable: fe.Retryable, RetryAfter: fe.RetryAfter, Remaining: fe.Remaining,
			Secondary: fe.Secondary, Message: transport.Own(textSourceRefused),
			Pool: transport.Own(limits.Constant(p, fe.Pool)),
		}
		if codes.Kind(fe.Kind).Known() {
			f.Kind = codes.Kind(fe.Kind)
		}
		if fe.Status >= 100 && fe.Status <= 599 {
			f.Status = fe.Status
		}
		switch {
		case fe.Code == "" || slices.Contains(Codes(), fe.Code):
			f.Code = fe.Code
		default:
			f.Code = CodeReconnectRequired
		}
		if !fe.Reset.IsZero() {
			f.Reset = limits.ResetAt(fe.Reset.Unix())
		}
		return &transport.SourceRefusal{Failure: f, Refusal: transport.KeepCause(err, textSourceRefused)}
	}
	return &transport.SourceRefusal{
		Failure: transport.Failure{
			Code: CodeSourceFailed, Kind: codes.Kind(KindTransient), Retryable: true,
			Message: transport.Own(textSourceFailed),
		},
		Refusal: transport.KeepCause(err, textSourceFailed),
	}
}
