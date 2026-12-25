package forgeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"

	"github.com/cplieger/go/core/masked"
)

// StaticSource is a [CredentialSource] holding one token that never changes:
// a personal access token, a group or project token, or an OAuth token whose
// owner builds a new source to rotate it. It is a [BoundSource], is told of no
// 401, which answers after one send, and prints and encodes as its kind and web
// base, never its token.
type StaticSource struct {
	token masked.Secret
	dest  Destination
}

var _ BoundSource = StaticSource{}

// NewStaticSource builds the source of token for conn under opts. It refuses
// [CodeConnectionInvalid], with nothing sent, a zero token and a conn setting
// Credential or Anonymous, and refuses what [DestinationOf] refuses. A client
// opened on it sends the token as Authorization: Bearer, on a connection whose
// destination is conn's.
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter
func NewStaticSource(conn Connection, token masked.Secret, opts ...Option) (*StaticSource, error) {
	switch {
	case token.IsZero():
		return nil, localError(CodeConnectionInvalid, "a static source needs a token")
	case conn.Credential != nil:
		return nil, localError(CodeConnectionInvalid, "a static source's connection sets no Credential: the token is the credential")
	case conn.Anonymous:
		return nil, localError(CodeConnectionInvalid, "a static source's connection is not Anonymous: the token is the credential")
	}
	dest, err := DestinationOf(conn, opts...)
	if err != nil {
		return nil, err
	}
	return &StaticSource{token: token, dest: dest}, nil
}

// Token answers the source's token on every call.
func (s StaticSource) Token(context.Context) (string, error) { return s.token.Reveal(), nil }

// Kind answers [CredKindStatic].
func (StaticSource) Kind() CredKind { return CredKindStatic }

// State answers [CredValid].
func (StaticSource) State() CredState { return CredValid }

// Destination is the destination the source was built for.
func (s StaticSource) Destination() Destination { return s.dest }

// Format renders the source as a [Connection] prints it, for every verb.
func (s StaticSource) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, kindOf(s)) }

// MarshalJSON encodes the source as a [Connection] prints it.
func (s StaticSource) MarshalJSON() ([]byte, error) { return json.Marshal(kindOf(s)) }

// LogValue renders the source as a [Connection] prints it.
func (s StaticSource) LogValue() slog.Value { return slog.StringValue(kindOf(s)) }
