package creds

import (
	"context"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// AppJWTSource is the [forgeapi.CredentialSource] of one GitHub App's own
// routes, and a [forgeapi.BoundSource] and [forgeapi.Acquirer]: every Token
// is a JWT signed afresh, each vouched as the same App's, so a client sends
// every one of them, and none goes to another destination's hosts. It is safe
// for concurrent use where its key's signer is.
type AppJWTSource struct {
	key         *AppKey
	identity    string
	destination string
	want        forgeapi.Destination
	app         int64
}

var (
	_ forgeapi.CredentialSource = (*AppJWTSource)(nil)
	_ forgeapi.BoundSource      = (*AppJWTSource)(nil)
	_ forgeapi.Acquirer         = (*AppJWTSource)(nil)
)

// NewAppJWTSource builds key's App's JWT source for conn under opts, sending
// nothing; its Destination is [forgeapi.DestinationOf](conn, opts...). A nil
// key answers [forgeapi.CodeAppKeyInvalid], a conn setting Credential or
// Anonymous [forgeapi.CodeConnectionInvalid], and a conn [forgeapi.Open]
// refuses under an App credential Open's refusal: a plaintext base is
// [forgeapi.CodePlaintextRefused] whatever [forgeapi.WithPlaintextHTTP] says.
func NewAppJWTSource(conn forgeapi.Connection, key *AppKey, opts ...forgeapi.Option) (*AppJWTSource, error) {
	switch {
	case key == nil || key.issuer == "":
		return nil, appKeyInvalid("the App JWT source has no App key")
	case conn.Credential != nil || conn.Anonymous:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous"))
	}
	if err := link.AppConnection(conn, opts); err != nil {
		return nil, err
	}
	want, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return nil, err
	}
	if err := key.serves(want); err != nil {
		return nil, err
	}
	sum := want.Digest()
	return &AppJWTSource{
		key: key, want: want, app: key.app,
		identity: jwtIdentity(key.issuer, sum), destination: string(sum[:]),
	}, nil
}

// appID is the App's numeric id where issuer is one, and 0 for a client ID.
func appID(issuer string) int64 {
	id, err := strconv.ParseInt(issuer, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// Token answers a fresh App JWT, as [AppKey.JWT] does.
func (s *AppJWTSource) Token(ctx context.Context) (string, error) {
	jwt, err := s.key.sign(ctx, opToken)
	return jwt.Reveal(), signRefusal(err)
}

// Acquire answers Token's JWT with the App's identity, the same for the
// source's life, and its numeric App ID where the issuer is one.
func (s *AppJWTSource) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	if link.Peeked(ctx) {
		if s.app > 0 {
			return newAcquisition(masked.Secret{}, s.facts()), nil
		}
		return nil, nil
	}
	jwt, err := s.key.sign(ctx, opToken)
	if err != nil {
		return nil, signRefusal(err)
	}
	return newAcquisition(jwt, s.facts()), nil
}

func (s *AppJWTSource) facts() forgeapi.SourceFacts {
	return forgeapi.SourceFacts{Identity: s.identity, Destination: s.destination, App: s.app}
}

// Kind is [forgeapi.CredKindAppJWT].
func (*AppJWTSource) Kind() forgeapi.CredKind { return forgeapi.CredKindAppJWT }

// State is [forgeapi.CredValid], since a JWT is signed for each request and
// none is ever due. Where the App's key is stored it reads the row, as
// [StoredSource.State] does.
func (s *AppJWTSource) State() forgeapi.CredState { return s.key.state() }

// Destination is DestinationOf the connection the source was built for.
func (s *AppJWTSource) Destination() forgeapi.Destination { return s.want }
