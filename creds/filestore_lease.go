package creds

import "github.com/cplieger/forgeapi/v3/internal/credfile"

const lockName = "credentials.sealed.lock"

// takeLease takes the store's lock file, then refuses a path that no longer
// names the directory held, so the file of a directory swapped while the open
// warned of its reach is never read or written.
func (s *fileStore) takeLease() error {
	l, err := s.dir.TakeLease(lockName)
	if err != nil {
		return leaseRefused(err)
	}
	if err = s.dir.Held(); err != nil {
		_ = l.Close()
		return custodyFailure(err)
	}
	s.lease = l
	return nil
}

func leaseRefused(err error) error {
	if credfile.Held(err) {
		return failure(ErrWriterHeld, err)
	}
	return custodyFailure(err)
}
