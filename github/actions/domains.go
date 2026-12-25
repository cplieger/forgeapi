package actions

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Domains are the hosts a self-hosted runner reaches GitHub Actions on,
// for a runner host's DNS or egress allow-list. The two lists match
// differently, so they stay apart.
type Domains struct {
	// Full are hosts matched exactly.
	Full []string
	// Wildcard are patterns, "*.githubusercontent.com", each matching the
	// subdomains of the part after "*.".
	Wildcard []string
}

// InboundDomains is the Actions inbound domains of c's instance, from its
// metadata, answered to an anonymous client too. An instance whose metadata
// carries neither list answers [forgeapi.KindUnsupported] with
// [forgeapi.CodeCapabilityUnsupported], never two empty lists.
//
// Per forge:
//
//	GitHub   GET /meta, the domains.actions_inbound lists of the instance's metadata, answered to an anonymous client too; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	actions.InboundDomains  GitHub core, estimate 1, 1 point, served anonymously
func InboundDomains(ctx context.Context, c *forgeapi.Client) (_ Domains, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	var w struct {
		Domains struct {
			ActionsInbound struct {
				Full     *[]string `json:"full_domains"`
				Wildcard *[]string `json:"wildcard_domains"`
			} `json:"actions_inbound"`
		} `json:"domains"`
	}
	a, err := x.Read(ctx, opInboundDomains, &seam.Call{}, &w)
	if err != nil {
		return Domains{}, err
	}
	in := w.Domains.ActionsInbound
	if in.Full == nil && in.Wildcard == nil {
		return Domains{}, a.Refuse(forgeapi.CodeCapabilityUnsupported, seam.Say("the instance's metadata names no Actions inbound domains"))
	}
	d := Domains{Full: []string{}, Wildcard: []string{}}
	if in.Full != nil {
		d.Full = *in.Full
	}
	if in.Wildcard != nil {
		d.Wildcard = *in.Wildcard
	}
	return d, nil
}
