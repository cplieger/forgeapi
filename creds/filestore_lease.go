package creds

import "github.com/cplieger/forgeapi/v3/internal/credfile"

const lockName = "credentials.sealed.lock"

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
