package creds

// Entry is one key's state in a store: a record, or the absence the last
// removal under the key left.
type Entry struct {
	// Record is the zero Record where Present is false.
	Record Record
	// AbsentAt is, where Present is false, the Binding of the last record
	// removed under the key, and 0 where the key never held one. A Create
	// passes it back, so a key created and removed since is refused.
	AbsentAt uint64
	Present  bool
	// Unopenable is true where a sealed value of the record does not open,
	// sealed under no key the store's Sealer holds or for another store, key,
	// Binding, family, web base URL or field: its field is zero in Record
	// and the file keeps the value as it is. A Remove, or a Replace taking a
	// new Binding, clears it.
	Unopenable bool
}
