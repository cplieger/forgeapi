package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// gitlabHeaderMeta is the header this product names itself with. It is the family witness
// here, and the reason it can be one is that the NAME is this product's own: a
// release number identifies nobody, and every other service answering a metadata
// route would have to send a header called after this product to be mistaken for it.
//
// Measured on gitlab.com: it rides every response including a 401, which is what lets
// a connection whose credential cannot read the metadata endpoint still establish its
// family.
const gitlabHeaderMeta = "X-Gitlab-Meta"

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
// with [CodeFamilyUndetected], because every route, enumeration table and
// error mapping below this point is one family's.
func (c *gitlabClient) connectionCaps(ctx context.Context) (ConnectionCaps, error) {
	const op = "ConnectionCaps"
	ctx = call(ctx, c.core, op, op)
	if caps := c.cachedCaps(); caps != nil {
		return *caps, nil
	}
	var meta gitlabwire.RestMetadata
	resp, err := c.readJSON(ctx, op, "GET /metadata", []transport.Part{transport.Literal("/metadata")}, nil, &meta)
	if sentinel := transport.ContextSentinel(err); sentinel != nil {
		return ConnectionCaps{}, sentinel
	}
	if transport.IsRefused(err) || transport.IsHeld(err) || transport.BodyRefused(err) {
		return ConnectionCaps{}, err
	}
	if gitlabHeaderOf(resp).Get(gitlabHeaderMeta) == "" {
		return ConnectionCaps{}, c.undetected(ctx, op, resp, err)
	}
	if c.documentURL == "" {
		return ConnectionCaps{Product: ProductGitLab}, errGitLabRoot()
	}
	shown := resp.Quote(meta.Version).String()
	rerun, ev := gitlabRerunCapability(&meta, shown, err)
	scope, scopeEv := RerunScopeUnknown, ev
	if rerun == SupportYes {
		scope, scopeEv = RerunScopeFailedJobs, Evidence{
			Source: ev.Source,
			Detail: "gitlab " + shown + ", whose pipeline retry re-runs a pipeline's failed and canceled jobs",
		}
	}
	caps := ConnectionCaps{
		Caps:         map[Capability]Support{CapRerunChecks: rerun},
		Ev:           map[Capability]Evidence{CapRerunChecks: ev},
		Product:      ProductGitLab,
		RerunScope:   scope,
		RerunScopeEv: scopeEv,
	}
	withPacing(&caps, spec.GitLab, "")
	c.mu.Lock()
	c.caps = &caps
	c.mu.Unlock()
	return caps, nil
}

// gitlabRerunCapability is the verdict on the re-run of failed checks and the evidence
// behind it.
//
// This product carries the verb on every version in the supported set, so a metadata
// read that succeeded answers yes with the version it read. A read the credential
// could not make answers UNKNOWN with the status, rather than yes on the strength of a
// header: the header establishes the family and says nothing about what the verb needs.
// shown is meta's version as the evidence carries it, quoted as the answer's.
func gitlabRerunCapability(meta *gitlabwire.RestMetadata, shown string, err error) (Support, Evidence) {
	if err != nil {
		var fe *transport.Failure
		detail := "the metadata endpoint refused this credential"
		if gitlabAsForgeError(err, &fe) {
			detail = "the metadata endpoint answered " + http.StatusText(fe.Status)
		}
		return SupportUnknown, Evidence{Source: EvidenceMetadata, Detail: detail}
	}
	if meta.Version == "" {
		return SupportUnknown, Evidence{
			Source: EvidenceMetadata,
			Detail: "the metadata endpoint reported no version",
		}
	}
	return SupportYes, Evidence{
		Source: EvidenceMetadata,
		Detail: "gitlab " + shown + ", whose pipeline retry verb is on every version this library covers",
	}
}

// undetected is the refusal a connection whose family cannot be established answers.
// It carries the real status where a request was made and answered, because the
// request WAS made and identified no family, which is what separates this code from
// the refusals reached before anything was sent: err's own where the read failed,
// else resp's.
func (c *gitlabClient) undetected(ctx context.Context, op string, resp *transport.Response, err error) *transport.Failure {
	const message = "no witness of this family on the instance: the metadata response carries no " + gitlabHeaderMeta +
		" header, which this product sends on every response including a refusal"
	var fe *transport.Failure
	if gitlabAsForgeError(err, &fe) {
		return c.core.FailOn(ctx, op, transport.REST(http.MethodGet), fe, CodeFamilyUndetected, codes.KindUnknown, message)
	}
	return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeFamilyUndetected, codes.KindUnknown, message)
}

func (c *gitlabClient) cachedCaps() *ConnectionCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// grantCaps answers at no request: yes by default, since
// any reader can read the merge state and only its recalculation is refusable by
// role, and UNKNOWN after a [CodeScopeInsufficient] refusal, since this
// product checks a token's own permissions before the owner's access.
//
//nolint:revive // unused-parameter: the context is the published signature's, and this accessor answers from what the connection holds, so it performs no I/O
func (c *gitlabClient) grantCaps(ctx context.Context) (GrantCaps, error) {
	support, ev := SupportYes, Evidence{
		Source: EvidenceDefault,
		Detail: "no refusal on this connection names a missing permission, and the recalculation a caller can ask for is refusable by project role",
	}
	if refused, ok := c.heldRefusal(); ok {
		support, ev = SupportUnknown, refused
	}
	return GrantCaps{
		Caps: map[Capability]Support{CapReadMergeState: support},
		Ev:   map[Capability]Evidence{CapReadMergeState: ev},
	}, nil
}

// Two of its answers are three-valued for this product's sake: whether issues are
// enabled varies with the caller's permission, and push is reported as a role
// integer, from which no permission and no visibility are not the same answer.
// Whether merging goes through a train is read here from the project's own
// setting, because inferring it from a refusal would report a queue-protected
// merge request as unmergeable.
//
// [RepoAffordances.Ev] is empty, which is the expectation table's own row:
// measured anonymously, this product's project record carries none of the four keys
// the three capabilities would name a source for, so the evidence map would state a
// source for values the record did not supply.
func (c *gitlabClient) repoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error) {
	const op = "RepoAffordances"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return RepoAffordances{}, err
	}
	var record gitlabwire.RestProject
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}", gitlabProjectRoute(repo, ""), nil, &record)
	if resp != nil && resp.Redirected && transport.ContextSentinel(err) == nil {
		return RepoAffordances{}, c.moved(ctx, op, resp, err, &record)
	}
	if err != nil {
		return RepoAffordances{}, err
	}
	return gitlabNormalizeAffordances(&record), nil
}

// moved is the refusal of a repository-addressed read this product answered with a
// 301 to /projects/{id}, which is how it answers a moved project's old path: the
// forge id from the hop's location, the new home from the followed read where it
// answered one.
func (c *gitlabClient) moved(ctx context.Context, op string, resp *transport.Response, err error, record *gitlabwire.RestProject) error {
	reason := "this project answered from another address, which on this product is a rename or a transfer, and no readable project answered there, so re-point by its forge id or by listing the repositories again"
	var to *Repository
	if err == nil && record.PathWithNamespace != "" {
		home := gitlabNormalizeRepo(record)
		to = &home
		reason = "this project answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored"
	}
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved, reason)
	return movedError(fe, c.core.ForgeIDIn(resp.Ended), to)
}
