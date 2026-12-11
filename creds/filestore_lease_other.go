//go:build !linux

package creds

// takeLease takes no lease: filesafe locks through a pinned directory on
// Linux alone, and a lock taken by path elsewhere could land on another
// file after the directory was checked, an exclusion weaker than the one
// [OpenFileStore] documents.
func (s *FileStore) takeLease() error { return nil }
