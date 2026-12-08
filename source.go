package forgeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/forgeapi/v4/internal/transport"
	"github.com/cplieger/go/masked"
)

// adapt wraps src as the credential of a client of product p, nil for nil. The
// transport finds Discard by type assertion, so the wrapper has it exactly where
// src does.
func adapt(src CredentialSource, p transport.Product) transport.Credential {
	if src == nil {
		return nil
	}
	a := &sourceAdapter{src: src, product: limits.Product(p)}
	if d, ok := src.(Discarder); ok {
		return discardingAdapter{sourceAdapter: a, discard: d.Discard}
	}
	return a
}

// sourceAdapter masks each token src answers before the transport sees it,
// answers src's failures as a [transport.SourceRefusal], and holds its client
// to the first token src answers: any other ends the client's use of src.
type sourceAdapter struct {
	src     CredentialSource
	first   masked.Secret
	mu      sync.Mutex
	product limits.Product
	changed bool
}

func (a *sourceAdapter) Token(ctx context.Context) (masked.Secret, error) {
	if a.swapped() {
		return masked.Secret{}, errTokenChanged()
	}
	tok, err := a.src.Token(ctx)
	if err != nil {
		if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return masked.Secret{}, err
		}
		return masked.Secret{}, sourceRefusal(err, a.product)
	}
	return a.keep(masked.NewSecret(tok))
}

// keep answers tok where it is the first token src answered on this client. A
// zero token passes, since the transport refuses it on its own.
func (a *sourceAdapter) keep(tok masked.Secret) (masked.Secret, error) {
	if tok.IsZero() {
		return tok, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.changed:
	case a.first.IsZero():
		a.first = tok
		return tok, nil
	case a.first.Equal(tok):
		return tok, nil
	}
	a.changed = true
	return masked.Secret{}, errTokenChanged()
}

// tokenKindOf is classify applied to the first token cred answered: the only
// token the client sends. It is unknown before cred answered one and for a
// credential the root did not wrap.
func tokenKindOf(cred transport.Credential, classify func(token string) TokenKind) TokenKind {
	var a *sourceAdapter
	switch c := cred.(type) {
	case *sourceAdapter:
		a = c
	case discardingAdapter:
		a = c.sourceAdapter
	default:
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

func (a *sourceAdapter) swapped() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.changed
}

// Ready is false only where the source says a token cannot be had now; every
// other state, CredUnknown included, is asked for a token. Once src changed its
// token it is true, so a write answers the boundary's refusal from Token rather
// than a retryable deferral.
func (a *sourceAdapter) Ready() bool {
	if a.swapped() {
		return true
	}
	s := a.src.State()
	return s != CredRefreshing && s != CredReconnectRequired
}

// Facts forwards src's facts, zero where src reports none.
func (a *sourceAdapter) Facts() transport.SourceFacts {
	if d, ok := a.src.(transport.Described); ok {
		return d.Facts()
	}
	return transport.SourceFacts{}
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

const (
	textSourceRefused = "the credential source refused"
	textSourceFailed  = "the credential source failed"
)

// sourceRefusal is err as a client of product p answers it. An error the module
// built is answered from its private copy, whatever the source edited; a
// consumer's *Error keeps only the machine fields that validate, its Pool only
// where it names one of p's pools; anything else is CodeSourceFailed. The
// source's own error is kept only behind sourceCause.
func sourceRefusal(err error, p limits.Product) *transport.SourceRefusal {
	fe, ok := errors.AsType[*Error](err)
	switch {
	case ok && fe.origin != nil:
		f := *fe.origin
		f.Needs = slices.Clone(f.Needs)
		var kept error
		if f.Refusal != nil {
			kept = sourceCause{kept: f.Refusal, text: f.Message.String()}
		}
		f.Refusal = nil
		return &transport.SourceRefusal{Failure: f, Refusal: kept}
	case ok:
		f := transport.Failure{
			Retryable: fe.Retryable, RetryAfter: fe.RetryAfter, Remaining: fe.Remaining,
			Secondary: fe.Secondary, Message: transport.Own(textSourceRefused),
			Pool: transport.Own(limits.Constant(p, fe.Pool)),
		}
		if fe.Kind >= KindUnknown && fe.Kind <= KindUpstream {
			f.Kind = codes.Kind(fe.Kind)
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
		return &transport.SourceRefusal{Failure: f, Refusal: sourceCause{kept: err, text: textSourceRefused}}
	}
	return &transport.SourceRefusal{
		Failure: transport.Failure{
			Code: CodeSourceFailed, Kind: codes.Kind(KindTransient), Retryable: true,
			Message: transport.Own(textSourceFailed),
		},
		Refusal: sourceCause{kept: err, text: textSourceFailed},
	}
}

// sourceCause keeps a source's error for errors.Is alone: every rendering
// answers the outer error's fixed text, and no Unwrap or As reaches the kept
// error, whose text may hold a secret no quoter saw.
type sourceCause struct { //nolint:errname // the wrapper is named for what it keeps, the cause, and is never matched by type
	kept error
	text string
}

func (c sourceCause) Error() string { return c.text }

// Format renders the fixed text for every verb, %#v included, which would
// otherwise print the kept error through reflection.
func (c sourceCause) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.text) }

func (c sourceCause) MarshalJSON() ([]byte, error) { return json.Marshal(c.text) }

func (c sourceCause) LogValue() slog.Value { return slog.StringValue(c.text) }

func (c sourceCause) Is(target error) bool { return errors.Is(c.kept, target) }
