package forgeapi

import (
	"errors"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// errOwnerRowIncomplete is an owner list row answering no positive id or no
// login, which no caller can address.
var errOwnerRowIncomplete = errors.New("an owner row carries no positive id or no login")

// ownerListing resolves one ListOwners call's options, refusing an owner
// scope, since the list is the credential's own owners, and a visibility, a
// run state or an item filter, since an owner has none.
func ownerListing(opts []ListOption) (transport.ListSettings, error) {
	set, err := resolveList(opts...)
	if err != nil {
		return set, err
	}
	if set.OwnerSet {
		return transport.ListSettings{}, localError(CodeRequestInvalid, "ListOwners lists the credential's own owners and takes no WithOwner")
	}
	if set.VisibilitySet {
		return transport.ListSettings{}, localError(CodeRequestInvalid, "ListOwners lists owners and takes no WithVisibility")
	}
	if err := takesNoRunFilter(&set, "ListOwners"); err != nil {
		return transport.ListSettings{}, err
	}
	if err := takesNoItemFilter(&set, "ListOwners"); err != nil {
		return transport.ListSettings{}, err
	}
	return set, nil
}

// ownersPerPage is the rows one forge page of a ListOwners walk is asked
// for at page bound n: the own namespace takes one row of the first page,
// and at bound 1 that page is the own namespace alone.
func ownersPerPage(n int) int { return max(n-1, 1) }

// ownersHeld is the reason a read that failed with err marks the rows a call
// already has: the governor's hold, with the held pool, or the instance's
// throttle. Any other failure is the call's answer.
func ownersHeld(err error) (PartialReason, string, bool) {
	fe, ok := errors.AsType[*transport.Failure](err)
	switch {
	case !ok:
		return PartialUnknown, "", false
	case transport.IsDeferred(err) && fe.Code == CodeReserveHeld:
		return PartialReserveHeld, fe.Pool.String(), true
	case transport.IsThrottled(err):
		return PartialRateLimited, "", true
	}
	return PartialUnknown, "", false
}

// ownersAfterFailure is the page a ListOwners read that failed with err
// answers once the call holds rows: those rows, marked by the family's
// partial, and resume naming the read that did not run. With no rows, or a
// failure [ownersHeld] does not read, it is err.
func ownersAfterFailure(rows []Owner, resume Cursor, err error, partial func(PartialReason, int) *Partial) (Page[Owner], error) {
	reason, pool, ok := ownersHeld(err)
	if len(rows) == 0 || !ok {
		return Page[Owner]{}, err
	}
	p := partial(reason, len(rows))
	p.Pool = pool
	return Page[Owner]{Items: rows, Next: resume, Partial: p}, nil
}

// lacksScope reports a read the forge refused the credential for a scope it
// names.
func lacksScope(err error) bool {
	fe, ok := errors.AsType[*transport.Failure](err)
	return ok && !fe.Source && fe.Code == CodeScopeInsufficient
}

// forbidden reports a 403 of the forge itself that is no throttle. It is what the
// Gitea family answers a token without the scope for organizations: it names that
// scope in words alone.
func forbidden(err error) bool {
	fe, ok := errors.AsType[*transport.Failure](err)
	return ok && !fe.Source && fe.Kind == codes.KindForbidden && fe.Status == http.StatusForbidden
}

// ownAlone is the first page of a token that reads its account and that the
// forge refuses the list of the others: the own namespace, and no Next, since
// another try changes nothing.
func ownAlone(own []Owner, partial func(PartialReason, int) *Partial) (Page[Owner], error) {
	p := partial(PartialTokenScoped, len(own))
	p.OmittedAtLeast = 0
	return Page[Owner]{Items: own, Partial: p}, nil
}

// ownerRowOK reports whether a listed owner can be addressed.
func ownerRowOK(o *Owner) bool { return o.ForgeID > 0 && o.Login != "" }
