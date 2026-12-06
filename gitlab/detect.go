package gitlab

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// headerMeta is the header this product names itself with. It is the family witness
// here, and the reason it can be one is that the NAME is this product's own: a
// release number identifies nobody, and every other service answering a metadata
// route would have to send a header called after this product to be mistaken for it.
//
// Measured on gitlab.com: it rides every response including a 401, which is what lets
// a connection whose credential cannot read the metadata endpoint still establish its
// family.
const headerMeta = "X-Gitlab-Meta"

// ConnectionCaps implements [forgeapi.Capabilities].
//
// It is connection setup, and it is where everything this connection learns once
// about its instance is learned: TWO requests on the first call, the metadata read
// and the one bounded schema question that settles whether this instance accepts the
// documents this family ships, and zero on every later call because both answers are
// held with the client. The family is established from the header the metadata read
// carries rather than from its body, and the capability is answered from the version
// the body reports.
//
// Those two requests are priced HERE rather than on the operations that need what
// they learn. That is what lets every operation publish an exact figure: a merge
// -state read is one request, a pull-request list is one per page, and a re-run costs
// the same on a connection that has just been opened as on one that has been used,
// because no operation resolves a connection property of its own.
//
// A metadata read the credential cannot make is not a failure here, and that is a
// decision rather than a swallow: the header still names the product, so the family
// IS established, and the capability it could not read is reported unknown with the
// status in its evidence. An unknown renders a disabled control with its reason,
// where an error at this accessor would make every other operation unreachable on a
// connection whose public reads work. A response carrying no such header is REFUSED
// with [forgeapi.CodeFamilyUndetected], because every route, enumeration table and
// error mapping below this point is one family's.
func (c *Client) ConnectionCaps(ctx context.Context) (forgeapi.ConnectionCaps, error) {
	v, err := c.connectionCaps(ctx)
	return v, bridge.Err(err)
}

func (c *Client) connectionCaps(ctx context.Context) (forgeapi.ConnectionCaps, error) {
	const op = "ConnectionCaps"
	ctx = transport.Call(ctx, op)
	if caps := c.cachedCaps(); caps != nil {
		return *caps, nil
	}
	var meta restMetadata
	resp, err := c.readJSON(ctx, op, "/metadata", nil, &meta)
	if sentinel := transport.ContextSentinel(err); sentinel != nil {
		return forgeapi.ConnectionCaps{}, sentinel
	}
	if transport.IsRefused(err) || transport.IsDeferred(err) {
		return forgeapi.ConnectionCaps{}, err
	}
	if headerOf(resp).Get(headerMeta) == "" {
		return forgeapi.ConnectionCaps{}, c.undetected(ctx, op, resp, err)
	}
	shown := resp.Quote(meta.Version).String()
	rerun, ev := rerunCapability(&meta, shown, err)
	scope, scopeEv := forgeapi.RerunScopeUnknown, ev
	if rerun == forgeapi.SupportYes {
		scope, scopeEv = forgeapi.RerunScopeFailedJobs, forgeapi.Evidence{
			Source: ev.Source,
			Detail: "gitlab " + shown + ", whose pipeline retry re-runs a pipeline's failed and canceled jobs",
		}
	}
	caps := forgeapi.ConnectionCaps{
		Caps:         map[forgeapi.Capability]forgeapi.Support{forgeapi.CapRerunChecks: rerun},
		Ev:           map[forgeapi.Capability]forgeapi.Evidence{forgeapi.CapRerunChecks: ev},
		Product:      forgeapi.ProductGitLab,
		RerunScope:   scope,
		RerunScopeEv: scopeEv,
	}
	c.mu.Lock()
	c.caps = &caps
	c.mu.Unlock()
	return caps, nil
}

// rerunCapability is the verdict on the re-run of failed checks and the evidence
// behind it.
//
// This product carries the verb on every version in the supported set, so a metadata
// read that succeeded answers yes with the version it read. A read the credential
// could not make answers UNKNOWN with the status, rather than yes on the strength of a
// header: the header establishes the family and says nothing about what the verb needs.
// shown is meta's version as the evidence carries it, quoted as the answer's.
func rerunCapability(meta *restMetadata, shown string, err error) (forgeapi.Support, forgeapi.Evidence) {
	if err != nil {
		var fe *transport.Failure
		detail := "the metadata endpoint refused this credential"
		if asForgeError(err, &fe) {
			detail = "the metadata endpoint answered " + http.StatusText(fe.Status)
		}
		return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceMetadata, Detail: detail}
	}
	if meta.Version == "" {
		return forgeapi.SupportUnknown, forgeapi.Evidence{
			Source: forgeapi.EvidenceMetadata,
			Detail: "the metadata endpoint reported no version",
		}
	}
	return forgeapi.SupportYes, forgeapi.Evidence{
		Source: forgeapi.EvidenceMetadata,
		Detail: "gitlab " + shown + ", whose pipeline retry verb is on every version this library covers",
	}
}

// undetected is the refusal a connection whose family cannot be established answers.
// It carries the real status where a request was made and answered, because the
// request WAS made and identified no family, which is what separates this code from
// the refusals reached before anything was sent: err's own where the read failed,
// else resp's.
func (c *Client) undetected(ctx context.Context, op string, resp *transport.Response, err error) *transport.Failure {
	const message = "no witness of this family on the instance: the metadata response carries no " + headerMeta +
		" header, which this product sends on every response including a refusal"
	var fe *transport.Failure
	if asForgeError(err, &fe) {
		return c.core.FailOn(ctx, op, transport.REST(http.MethodGet), fe, forgeapi.CodeFamilyUndetected, codes.KindUnknown, message)
	}
	return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, forgeapi.CodeFamilyUndetected, codes.KindUnknown, message)
}

func (c *Client) cachedCaps() *forgeapi.ConnectionCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// GrantCaps implements [forgeapi.Capabilities] at no request: yes by default, since
// any reader can read the merge state and only its recalculation is refusable by
// role, and UNKNOWN after a [forgeapi.CodeScopeInsufficient] refusal, since this
// product checks a token's own permissions before the owner's access.
//
//nolint:revive // unused-parameter: the context is the published signature's, and this accessor answers from what the connection holds, so it performs no I/O
func (c *Client) GrantCaps(ctx context.Context) (forgeapi.GrantCaps, error) {
	support, ev := forgeapi.SupportYes, forgeapi.Evidence{
		Source: forgeapi.EvidenceDefault,
		Detail: "no refusal on this connection names a missing permission, and the recalculation a caller can ask for is refusable by project role",
	}
	if refused, ok := c.heldRefusal(); ok {
		support, ev = forgeapi.SupportUnknown, refused
	}
	return forgeapi.GrantCaps{
		Caps: map[forgeapi.Capability]forgeapi.Support{forgeapi.CapReadMergeState: support},
		Ev:   map[forgeapi.Capability]forgeapi.Evidence{forgeapi.CapReadMergeState: ev},
	}, nil
}

// RepoAffordances implements [forgeapi.Capabilities].
//
// Two of its answers are three-valued for this product's sake: whether issues are
// enabled varies with the caller's permission, and push is reported as a role
// integer, from which no permission and no visibility are not the same answer.
// Whether merging goes through a train is read here from the project's own
// setting, because inferring it from a refusal would report a queue-protected
// merge request as unmergeable.
//
// [forgeapi.RepoAffordances.Ev] is empty, which is the expectation table's own row:
// measured anonymously, this product's project record carries none of the four keys
// the three capabilities would name a source for, so the evidence map would state a
// source for values the record did not supply.
func (c *Client) RepoAffordances(ctx context.Context, repo forgeapi.RepoRef) (forgeapi.RepoAffordances, error) {
	v, err := c.repoAffordances(ctx, repo)
	return v, bridge.Err(err)
}

func (c *Client) repoAffordances(ctx context.Context, repo forgeapi.RepoRef) (forgeapi.RepoAffordances, error) {
	const op = "RepoAffordances"
	ctx = transport.Call(ctx, op)
	if err := checkRepo(repo); err != nil {
		return forgeapi.RepoAffordances{}, err
	}
	var record restProject
	if _, err := c.readJSON(ctx, op, projectRoute(repo, ""), nil, &record); err != nil {
		return forgeapi.RepoAffordances{}, err
	}
	return normalizeAffordances(&record), nil
}
