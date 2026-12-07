package forgeapi

import (
	"errors"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// detectedVersion is the version and its state a detection read ended in:
// read where it answered a version (shown, as the answer quotes it), refused
// on a 401 or a 403 the family's mapper reads as forbidden, else failed.
// raw is the version the answer carried before quoting.
func detectedVersion(raw, shown string, err error) (string, VersionState) {
	if err == nil {
		if raw == "" {
			return "", VersionFailed
		}
		return shown, VersionRead
	}
	if fe, ok := errors.AsType[*transport.Failure](err); ok && (fe.Kind == codes.KindUnauthorized || fe.Kind == codes.KindForbidden) {
		return "", VersionRefused
	}
	return "", VersionFailed
}
