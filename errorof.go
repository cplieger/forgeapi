package forgeapi

import (
	"slices"

	"github.com/cplieger/forgeapi/v4/internal/link"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

func init() { link.ErrorOf = linkErrorOf }

// errorOf is the only builder of an [Error] from a transport failure, and the
// only root code turning a Quoted into an Error text field. to is the new home
// a driver read for a moved repository, kept only where f.Moved is set.
func errorOf(f *transport.Failure, to *Repository) *Error {
	held := *f
	held.Needs = slices.Clone(f.Needs)
	held.Evidence.Needs = slices.Clone(f.Evidence.Needs)
	e := &Error{
		Op:         f.Op,
		Code:       f.Code,
		Family:     Family(f.Family),
		Status:     f.Status,
		Source:     f.Source,
		Kind:       ErrorKind(f.Kind),
		Retryable:  f.Retryable,
		Message:    f.Message.String(),
		RetryAfter: f.RetryAfter,
		Pool:       f.Pool.String(),
		Remaining:  f.Remaining,
		Reset:      f.Reset,
		Secondary:  f.Secondary,
		DiagID:     f.DiagID,
		Capability: ConnectionCap(f.Capability),
		Evidence: Evidence{
			Source: EvidenceSource(f.Evidence.Source), Detail: f.Evidence.Detail.String(),
			Floor: f.Evidence.Floor, Needs: transport.Quotes(f.Evidence.Needs),
		},
		Needs:   transport.Quotes(f.Needs),
		Refusal: f.Refusal,
		origin:  &held,
	}
	if f.Moved != nil {
		e.Moved = &Move{ForgeID: f.Moved.ForgeID, To: to}
	}
	return e
}

// movedError is the refusal of a repository-addressed call whose repository
// moved: fe as errorOf builds it, with the new home the driver read, where it
// read one.
func movedError(fe *transport.Failure, forgeID int64, to *Repository) *Error {
	fe.Moved = &transport.Move{ForgeID: forgeID}
	return errorOf(fe, to)
}

// linkErrorOf is errorOf behind link.ErrorOf's type. A nil failure answers a nil
// error, never a non-nil error holding a nil *Error (https://go.dev/doc/faq#nil_error).
func linkErrorOf(f *transport.Failure) error {
	if f == nil {
		return nil
	}
	return errorOf(f, nil)
}
