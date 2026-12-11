package creds

// Entry is one key's state in a store: a record, or none.
type Entry struct {
	// Record is the zero Record where Present is false.
	Record  Record
	Present bool
}
