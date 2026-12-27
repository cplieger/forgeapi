package creds

import (
	"context"
	"log/slog"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// place is one connection's row in an app's store, as a source was built for
// it.
type place struct {
	custody *Custody
	key     string
	want    forgeapi.Destination
	atRest  DestinationDigest
	binding int64
	family  forgeapi.Family
}

// placeOf is key's row under binding for conn under opts, or the refusal of
// [forgeapi.DestinationOf].
func placeOf(c *Custody, conn forgeapi.Connection, key string, binding int64, opts []forgeapi.Option) (place, error) {
	want, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return place{}, err
	}
	atRest, err := DigestDestination(conn, opts...)
	if err != nil {
		return place{}, err
	}
	return place{custody: c, key: key, want: want, atRest: atRest, binding: binding, family: conn.Family}, nil
}

// check refuses an entry that holds no credential of the place's: no row,
// one that does not open, or one saved for another connection.
func (p *place) check(op string, e *Entry) error {
	if text := p.differs(e); text != "" {
		return p.reconnect(op, text)
	}
	return nil
}

// differs is why e holds no credential of the place's, empty where it does.
func (p *place) differs(e *Entry) string {
	r := &e.Record
	switch {
	case !e.Present:
		return textGone
	case e.Unopenable:
		return textUnopenable
	case r.Binding != p.binding || r.Destination != p.atRest || r.WebBaseURL != p.want.Web() || r.Family != p.family:
		return textOtherConnection
	}
	return ""
}

// failed answers a store's err as a source does, logging its DiagID
// through b. Where ctx has ended it is ctx's own error, never the store's
// text of it; a deadline of the store's own is a store that failed.
func (p *place) failed(ctx context.Context, b *observe.Batch, op string, err error) error {
	if ended := ctx.Err(); ended != nil {
		return ended
	}
	return link.ErrorOf(p.storeFailure(b, op, err))
}

// storeFailure is a store's err with a fresh DiagID, logged through b.
func (p *place) storeFailure(b *observe.Batch, op string, err error) *transport.Failure {
	f := p.failure(op, forgeapi.CodeStoreFailed, codes.KindTransient, textStoreFailed)
	id, family := transport.DiagID(), p.family
	f.DiagID, f.Refusal = id, transport.KeepCause(err, textStoreFailed)
	p.custody.log(b, func(l *slog.Logger) {
		l.Warn("forgeapi credential store failed", "op", op, "family", family.String(),
			"code", forgeapi.CodeStoreFailed, "diag_id", id)
	})
	return f
}

func (p *place) reconnect(op, text string) error {
	return p.refusal(op, forgeapi.CodeReconnectRequired, codes.KindUnauthorized, text)
}

func (p *place) refusal(op, code string, kind codes.Kind, text string) error {
	return link.ErrorOf(p.failure(op, code, kind, text))
}

func (p *place) failure(op, code string, kind codes.Kind, text string) *transport.Failure {
	return &transport.Failure{
		Op: op, Code: code, Family: transport.Product(p.family), Source: true,
		Kind: kind, Retryable: transport.Retryable(kind, 0), Message: transport.Own(text),
	}
}
