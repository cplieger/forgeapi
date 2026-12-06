package forgeapi

import (
	"slices"

	"github.com/cplieger/forgeapi/v4/internal/link"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

func init() { link.ErrorOf = linkErrorOf }

// errorOf is the only builder of an [Error] from a transport failure, and the
// only root code turning a Quoted into an Error text field.
func errorOf(f *transport.Failure) *Error {
	held := *f
	held.Needs = slices.Clone(f.Needs)
	e := &Error{
		Op:         f.Op,
		Code:       f.Code,
		Family:     Family(f.Family),
		Status:     f.Status,
		Kind:       ErrorKind(f.Kind),
		Retryable:  f.Retryable,
		Message:    f.Message.String(),
		RetryAfter: f.RetryAfter,
		Pool:       f.Pool.String(),
		Remaining:  f.Remaining,
		Reset:      f.Reset,
		Secondary:  f.Secondary,
		DiagID:     f.DiagID,
		Capability: Capability(f.Capability),
		Evidence:   Evidence{Source: EvidenceSource(f.Evidence.Source), Detail: f.Evidence.Detail.String()},
		Needs:      transport.Quotes(f.Needs),
		Refusal:    f.Refusal,
		origin:     &held,
	}
	if f.Moved != nil {
		e.Successor = &RepoRef{ID: f.Moved.ID, Family: Family(f.Moved.Family), Selector: f.Moved.Selector, DisplayPath: f.Moved.DisplayPath}
	}
	return e
}

// linkErrorOf is errorOf behind link.ErrorOf's type. A nil failure answers a nil
// error, never a non-nil error holding a nil *Error (https://go.dev/doc/faq#nil_error).
func linkErrorOf(f *transport.Failure) error {
	if f == nil {
		return nil
	}
	return errorOf(f)
}
