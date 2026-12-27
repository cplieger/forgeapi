package creds

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

const (
	opAppKey = "AppKey"

	textNotAnApp = "the stored record is not a GitHub App"
	textAppGone  = "the App's stored key is gone or was replaced"
)

// AppCredential is a GitHub App as GitHub hands it over: on the App's page, or
// once, in the answer that completes a manifest.
type AppCredential struct {
	// PEM is the private key file GitHub issued the App.
	PEM masked.Secret
	// Slug is the App's name in its URLs.
	Slug string
	// ClientID is the App's client id. Where it is empty the App signs under
	// its ID.
	ClientID string
	// ID is the App's numeric id.
	ID int64
}

// NewAppRecord builds the record of app for conn under opts, with a Binding of
// its own, sending nothing. It answers what [ParseAppKeyPEM] and
// [forgeapi.Open] under an App credential refuse, and
// [forgeapi.CodeAppKeyInvalid] an ID that is not positive. An app that gets a
// key GitHub answers only once saves this record before anything else.
func NewAppRecord(conn forgeapi.Connection, app AppCredential, opts ...forgeapi.Option) (Record, error) {
	if app.ID <= 0 {
		return Record{}, appKeyInvalid("the App's ID is not positive")
	}
	issuer := app.ClientID
	if issuer == "" {
		issuer = strconv.FormatInt(app.ID, 10)
	}
	if err := appConnection(conn, opts); err != nil {
		return Record{}, err
	}
	key, err := ParseAppKeyPEM(issuer, []byte(app.PEM.Reveal()))
	if err != nil {
		return Record{}, err
	}
	at, err := placeOf(nil, conn, "", 0, opts)
	if err != nil {
		return Record{}, err
	}
	return Record{
		Family: forgeapi.FamilyGitHub, WebBaseURL: at.want.Web(), Kind: forgeapi.CredKindAppJWT, Issued: time.Now(),
		AppKey: key.private, ClientID: issuer, AccountID: app.ID, Account: app.Slug,
		Destination: at.atRest, Binding: NewBinding(),
	}, nil
}

// appConnection refuses conn as the connection of an App's credential.
func appConnection(conn forgeapi.Connection, opts []forgeapi.Option) error {
	if conn.Credential != nil || conn.Anonymous {
		return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous"))
	}
	return link.AppConnection(conn, opts)
}

// AppKey is the key of the GitHub App saved at key under binding, for conn
// under opts, to build the App's sources with: [NewAppJWTSource] for the App
// itself and one [NewAppSource] for each installation. It reads the row once.
// The private key stays in the store: every signature reads the row again, and
// an App source reads it before it hands out a token it has, so a row that was
// removed, replaced or saved for another connection ends them all at their
// next call with [forgeapi.CodeReconnectRequired]. A store failure is
// [forgeapi.CodeStoreFailed] and hands out nothing. An invalid key or a binding
// that is not positive answers [ErrRecordInvalid].
func (c *Custody) AppKey(ctx context.Context, conn forgeapi.Connection, key string, binding int64, opts ...forgeapi.Option) (*AppKey, error) {
	if !validKey(key) || binding <= 0 {
		return nil, ErrRecordInvalid
	}
	if err := appConnection(conn, opts); err != nil {
		return nil, err
	}
	at, err := placeOf(c, conn, key, binding, opts)
	if err != nil {
		return nil, err
	}
	at.family = forgeapi.FamilyGitHub
	rec, err := at.appRecord(ctx, opAppKey)
	if err != nil {
		return nil, signRefusal(err)
	}
	return &AppKey{stored: &at, issuer: rec.ClientID, app: rec.AccountID}, nil
}

// serves refuses a stored key for another destination than its own.
func (k *AppKey) serves(want forgeapi.Destination) error {
	if k.stored != nil && k.stored.want != want {
		return link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "the App key is stored for another connection"))
	}
	return nil
}

// stands refuses where k is stored and its row is no longer its own.
func (k *AppKey) stands(ctx context.Context, op string) error {
	if k.stored == nil {
		return nil
	}
	_, err := k.stored.appRecord(ctx, op)
	return signRefusal(err)
}

// state is [forgeapi.CredValid], and for a stored key what its row says.
func (k *AppKey) state() forgeapi.CredState {
	if k.stored == nil {
		return forgeapi.CredValid
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	e, err := k.stored.custody.Load(ctx, k.stored.key)
	switch {
	case err != nil:
		return forgeapi.CredUnknown
	case k.stored.check(opAppKey, &e) != nil || e.Record.Kind != forgeapi.CredKindAppJWT:
		return forgeapi.CredReconnectRequired
	}
	return forgeapi.CredValid
}

// appRecord reads the App's row. It answers a [transport.Failure], which
// [signRefusal] turns into the caller's error, or the context's own error.
func (p *place) appRecord(ctx context.Context, op string) (Record, error) {
	e, err := p.custody.Load(ctx, p.key)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return Record{}, err
		}
		var b observe.Batch
		f := p.storeFailure(&b, op, err)
		observe.Emit(ctx, b.Deliver)
		return Record{}, f
	}
	if text := p.differs(&e); text != "" {
		return Record{}, p.lost(op, text)
	}
	if e.Record.Kind != forgeapi.CredKindAppJWT {
		return Record{}, p.lost(op, textNotAnApp)
	}
	return e.Record, nil
}

// lost is the refusal of a row that needs a person.
func (p *place) lost(op, text string) *transport.Failure {
	return p.failure(op, forgeapi.CodeReconnectRequired, codes.KindUnauthorized, text)
}

// signRefusal is err as a caller of the package reads it.
func signRefusal(err error) error {
	if f, ok := errors.AsType[*transport.Failure](err); ok {
		return link.ErrorOf(f)
	}
	return err
}
