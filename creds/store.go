package creds

// Mark names one committed state of a store.
type Mark struct {
	// Store is the store's identity, drawn when its file is first created.
	Store [16]byte
	// Seq is the commit sequence: 1 for the first commit, one more for each.
	Seq uint64
	// Digest is the SHA-256 of the committed file's bytes as written.
	Digest [32]byte
}
