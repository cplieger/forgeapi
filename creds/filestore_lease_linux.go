//go:build linux

package creds

import "github.com/cplieger/forgeapi/v3/internal/credfile"

const lockName = "credentials.sealed.lock"

// takeLease holds the directory against a second writer until Close. Every
// error of the lease refuses the open, so no answer of filesafe's, an
// unsupported mode included, opens a Linux writer without its exclusion.
func (s *fileStore) takeLease() error {
	l, err := s.dir.TakeLease(lockName)
	switch {
	case err == nil:
		s.lease = l
		return nil
	case credfile.Held(err):
		return failure(ErrWriterHeld, err)
	default:
		return custodyFailure(err)
	}
}
