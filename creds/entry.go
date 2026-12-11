package creds

// Entry is one key's state in a store: a record, or the absence the last
// removal under the key left.
type Entry struct {
	// Record is the zero Record where Present is false.
	Record  Record
	Present bool
	// AbsentAt is, where Present is false, the Binding of the last record
	// removed under the key, and 0 where the key never held one. A Create
	// passes it back, so a key created and removed since is refused.
	AbsentAt uint64
}
