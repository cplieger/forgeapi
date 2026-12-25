package forgeapi

import "github.com/cplieger/forgeapi/v3/internal/transport"

// transport is c as the transport calls it, each label read from its Quoted.
func (c *Counters) transport() transport.Counters {
	var t transport.Counters
	if c.UnknownEnumValue != nil {
		t.UnknownEnumValue = func(fam transport.Product, field transport.Quoted) { c.UnknownEnumValue(Family(fam), field.String()) }
	}
	if c.RateLimited != nil {
		t.RateLimited = func(fam transport.Product) { c.RateLimited(Family(fam)) }
	}
	if c.Retried != nil {
		t.Retried = func(fam transport.Product, op transport.Quoted) { c.Retried(Family(fam), op.String()) }
	}
	if c.PartialResult != nil {
		t.PartialResult = func(fam transport.Product, reason transport.Partial) {
			c.PartialResult(Family(fam), PartialReason(reason))
		}
	}
	if c.EnvelopeError != nil {
		t.EnvelopeError = func(fam transport.Product, errType transport.Quoted) { c.EnvelopeError(Family(fam), errType.String()) }
	}
	if c.SunsetSeen != nil {
		t.SunsetSeen = func(fam transport.Product) { c.SunsetSeen(Family(fam)) }
	}
	if c.AddressRefusal != nil {
		t.AddressRefusal = func(fam transport.Product, kind transport.Quoted) { c.AddressRefusal(Family(fam), kind.String()) }
	}
	if c.RedirectHopCapExceeded != nil {
		t.RedirectHopCapExceeded = func(fam transport.Product) { c.RedirectHopCapExceeded(Family(fam)) }
	}
	if c.RedirectPortRefused != nil {
		t.RedirectPortRefused = func(fam transport.Product) { c.RedirectPortRefused(Family(fam)) }
	}
	if c.RefreshOutcome != nil {
		t.RefreshOutcome = func(fam transport.Product, state int) { c.RefreshOutcome(Family(fam), CredState(state)) }
	}
	if c.HelperDecline != nil {
		t.HelperDecline = func(reason transport.Quoted) { c.HelperDecline(reason.String()) }
	}
	if c.HelperErase != nil {
		t.HelperErase = func(fam transport.Product) { c.HelperErase(Family(fam)) }
	}
	if c.Deferred != nil {
		t.Deferred = func(fam transport.Product, op transport.Quoted) { c.Deferred(Family(fam), op.String()) }
	}
	return t
}
