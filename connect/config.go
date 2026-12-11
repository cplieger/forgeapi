package connect

import (
	"context"
	"log/slog"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// Config is a [Connector]'s fixed setup; [New] validates it.
type Config struct {
	// Store holds every connection's record. It is fixed at New: a consumer
	// that reopens its store builds a new Connector over the reopened one.
	Store creds.Store
	// Commit runs fn holding the consumer's locks and answers fn's error, or its
	// own refusal before fn. It opens no storage transaction around fn, since the
	// store commits its own, and must run fn synchronously, at most once, before
	// it returns. nil runs fn under the Connector's own per-key lock.
	Commit func(ctx context.Context, fn func(ctx context.Context) error) error
	// Authorize answers the principal's save authority as it stands now; it runs
	// inside Commit's fn and may read the store, never save or remove through
	// this Connector. nil admits every authenticated principal.
	Authorize func(ctx context.Context, principal string) error
	// Owner is the consumer's account that owns the connections; a
	// single-owner consumer leaves it empty.
	Owner string
	// Checks are the consumer's forge-specific facts, run after connect's own
	// reads in this order; each Name is unique.
	Checks []Check
	// Omit names the rows the Connector neither serves nor declares.
	Omit []string
	// ClientOptions are passed to every client the Connector opens.
	ClientOptions []forgeapi.Option
	// Logger receives connect's own lines: a store failure or an unknown
	// outcome at Warn and a misused Commit at Error, each naming the
	// operation, the family and a DiagID, never a key, token or setting. nil
	// logs to slog.Default.
	Logger *slog.Logger
	// Require is the grant the consumer's job needs: a save whose check reads
	// any of them as forgeapi.SupportNo is refused before anything is stored.
	Require []forgeapi.GrantCap
}
