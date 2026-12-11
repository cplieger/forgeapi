package creds

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/observe"
)

// Store is the writer's view of a credential store, which a [StoredSource]
// refreshes through. Its unexported methods are the store's refresh custody,
// so a Store is a [*FileStore], or a type embedding one or a Store, whose
// overrides change what its own callers read and never what a source reads.
type Store interface {
	Load(key string) (Entry, error)
	LoadSettled(key string) (Entry, error)
	Keys() ([]string, error)
	Create(key string, absentAt uint64, rec Record) (Record, bool, error)
	Replace(key string, prev, next Record) (Record, bool, error)
	Remove(key string, prev Record) (bool, error)
	AwaitRefresh(ctx context.Context, key string) error
	Sync() error
	ID() [16]byte
	Scope() [16]byte
	Deferred(e *Events) Store

	writer() *fileStore
	deliver(b *observe.Batch)
}

var _ Store = (*FileStore)(nil)

// Mark names one committed state of a store.
type Mark struct {
	// Store is the store's identity, drawn when its file is first created.
	Store [16]byte
	// Seq is the commit sequence: 1 for the first commit, one more for each.
	Seq uint64
	// Digest is the SHA-256 of the committed file's bytes as written.
	Digest [32]byte
}
