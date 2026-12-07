package forgeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"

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
	a := sourceAdapter{src: src, product: limits.Product(p)}
	if d, ok := src.(Discarder); ok {
		return discardingAdapter{sourceAdapter: a, discard: d.Discard}
	}
	return a
}

// sourceAdapter masks each token src answers before the transport sees it, and
// answers src's failures as a [transport.SourceRefusal].
type sourceAdapter struct {
	src     CredentialSource
	product limits.Product
}

func (a sourceAdapter) Token(ctx context.Context) (masked.Secret, error) {
	tok, err := a.src.Token(ctx)
	if err != nil {
		if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return masked.Secret{}, err
		}
		return masked.Secret{}, sourceRefusal(err, a.product)
	}
	return masked.NewSecret(tok), nil
}

// Ready is false only where the source says a token cannot be had now; every
// other state, CredUnknown included, is asked for a token.
func (a sourceAdapter) Ready() bool {
	s := a.src.State()
	return s != CredRefreshing && s != CredReconnectRequired
}

type discardingAdapter struct {
	discard func(token string) bool
	sourceAdapter
}

// Discard reveals the refused token only to the source that answered it.
func (a discardingAdapter) Discard(token masked.Secret) bool { return a.discard(token.Reveal()) }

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
