package creds

import "github.com/cplieger/forgeapi/v3/internal/credfile"

const lockName = "credentials.sealed.lock"

func (s *fileStore) takeLease() error {
	l, err := s.dir.TakeLease(lockName)
	if err != nil {
		return leaseRefused(err)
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
