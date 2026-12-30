package forgewire

import (
	"context"
	"log/slog"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// Config is a [Connector]'s fixed setup; [New] validates it.
type Config struct {
	// Custody is the consumer's one custody of its connections' credentials.
	Custody *creds.Custody
	// Authorize answers the principal's save authority as it stands now. It
	// runs before a save or removal and again right before the consumer's own
	// save or removal runs, and before a check or device start sends a kept
	// secret to a new destination. A refusal wraps [ErrNotAuthorized], which a
	// row answers connection_forbidden; a row answers any other error
	// internal_error. nil admits every principal the rows admit, so [Adapter]
	// takes it only where Rows.Access and Rows.Change are the same.
	Authorize func(ctx context.Context, principal string) error
	// Checks are the consumer's forge-specific facts, run after forgewire's own
	// reads in this order; each Name is unique. They run while forgewire holds
	// the key, so they use the client they are given and never the consumer's
	// own source of that connection.
	Checks []Check
	// ClientOptions are passed to every client the Connector opens. What only
	// one connection may do is its draft's [Reach].
	ClientOptions []forgeapi.Option
	// Logger receives forgewire's own lines, whose message is a fixed name: at
	// Info forgewire.connection.tested for each test, with the server it asked,
	// and at Warn a store failure, an unknown outcome or a failed revoke, each
	// naming the operation, the family and a DiagID. None names a key, a token or
	// a setting. nil logs to slog.Default.
	Logger *slog.Logger
	// Require is the grant the consumer's job needs: a save whose check reads
	// any of them as forgeapi.SupportNo is refused before anything is stored.
	// It holds no GitHub App, whose grants are its installations'.
	Require []forgeapi.GrantCap
	// Apps admits a GitHub App as a connection's credential, for a consumer
	// that acts through its installations. Without it a draft with one is
	// refused as a [RefusedError] of [ReasonAppUnsupported], nothing sent.
	Apps bool
}

// Saving is a checked connection for the consumer to save, in one transaction
// of its own store. The consumer writes the credential's row and its own data
// of the connection there, and answers nil once the save survives a power cut.
//
// It answers [ErrConnectionChanged] where the row's Binding is not Expected,
// and an error wrapping [ErrNothingSaved] where it knows that nothing was
// saved. An *httpwire.Error of a code [Rows].SaveCodes lists answers itself.
// Any other error is an unknown outcome: the same request sent again decides
// it.
//
// The same request may arrive again after it landed, with Stored nil. So
// where Stored is nil and the consumer's own data already equals the
// request's, the consumer answers nil, before it compares a version of its
// own.
type Saving struct {
	// Stored is the row's new content, its Text to be sealed, and nil where
	// the credential stays as it is stored and only the consumer's own data
	// changes.
	Stored *creds.Stored
	Key    string
	Caller Caller
	// Connection is where the credential goes, as it was checked, every kept
	// secret filled in: what the consumer stores of the address, its headers,
	// certificates and proxy, the secrets among them sealed.
	Connection forgeapi.Connection
	// Reach is what Connection may do beyond [Config].ClientOptions, to be
	// stored with it.
	Reach Reach
	// Record is the credential the row then holds, to read its account or
	// kind from.
	Record creds.Record
	// Expected is the Binding the row at Key has now, 0 where there is none.
	Expected int64
}

// Removing is a connection for the consumer to remove, its credential's row
// and its own data in one transaction. The errors are [Saving]'s. A connection
// that is gone already is no error.
type Removing struct {
	Key    string
	Caller Caller
	// Connection is the consumer's to set, from the data it removes: where the
	// credential was used. forgewire ends the credential there. Left zero,
	// forgewire uses the record's web base and family alone, which match a
	// connection carrying no header, certificate or proxy.
	Connection forgeapi.Connection
	// Reach is the consumer's to set beside Connection.
	Reach Reach
	// Record is the credential the row holds, the zero Record where it has
	// none that reads.
	Record creds.Record
	// Expected is the Binding the row at Key has now, 0 where there is none.
	Expected int64
	// EndToken is whether a token that a person made and gave is ended at its forge
	// too, where other programs may use it. forge.delete sets it from end_token, and
	// the consumer may set it in its removal. For what a sign-in brought the forge is
	// always asked, where it can end a token.
	EndToken bool
}
