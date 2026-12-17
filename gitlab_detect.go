package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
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

// connectionCaps is [Open]'s detection read on this family, one request, held
// with the client for [Client.Caps]. The family is established from the header
// the metadata read carries, which rides a refusal too, so a credential refused
// the read still opens, its re-run verdict unknown with the status as evidence;
// an answer without the header is [CodeFamilyUndetected].
func (c *gitlabClient) connectionCaps(ctx context.Context) (ConnectionCaps, error) {
	const op = "Open"
	ctx = call(ctx, c.core, op, op)
	var meta gitlabwire.RestMetadata
	resp, err := c.readJSON(ctx, op, "GET /metadata", []transport.Part{transport.Literal("/metadata")}, &meta)
	// A source's failure may wrap a context sentinel of its own, and is still
	// the source's, so it is read before the sentinel.
	if transport.IsRefused(err) || transport.IsProxyRefused(err) || transport.IsUnsent(err) || transport.IsSource(err) ||
		transport.IsDeferred(err) || transport.BodyRefused(err) {
		return ConnectionCaps{}, err
	}
	if sentinel := transport.ContextSentinel(err); sentinel != nil {
		return ConnectionCaps{}, sentinel
	}
	if gitlabHeaderOf(resp).Get(gitlabHeaderMeta) == "" {
		return ConnectionCaps{}, c.undetected(ctx, op, resp, err)
	}
	if c.documentURL == "" {
		return ConnectionCaps{Family: FamilyGitLab, Product: ProductGitLab}, errGitLabRoot()
	}
	shown := resp.Quote(meta.Version).String()
	c.versions.detected(ctx, op, versionAnswer{resp: resp, raw: meta.Version, shown: shown}, err)
	rerun, ev := gitlabRerunCapability(&meta, shown, err)
	scope, scopeEv := RerunScopeUnknown, ev
	if rerun == SupportYes {
		scope, scopeEv = RerunScopeFailedJobs, Evidence{
			Source: ev.Source,
			Detail: "gitlab " + shown + ", whose pipeline retry re-runs a pipeline's failed and canceled jobs",
		}
	}
	caps := gitlabCaps(rerun, ev, scope, scopeEv)
	c.mu.Lock()
	c.caps = &caps
	c.mu.Unlock()
	return caps, nil
}

// heldCaps answers with no request: the detection read's answer where Open's walk
// read it, else the family's scope with the re-run unknown, since only the
// metadata read answers it.
func (c *gitlabClient) heldCaps(string) ConnectionCaps {
	if caps := c.cachedCaps(); caps != nil {
		return *caps
	}
	ev := Evidence{Source: EvidenceDefault, Detail: "the connection has not read the instance's metadata"}
	return gitlabCaps(SupportUnknown, ev, RerunScopeUnknown, ev)
}

// gitlabCaps is this family's connection scope around the re-run verdict and
// scope.
func gitlabCaps(rerun Support, ev Evidence, scope RerunScope, scopeEv Evidence) ConnectionCaps {
	caps := ConnectionCaps{
		Family:     FamilyGitLab,
		Product:    ProductGitLab,
		rerunScope: scope,
		rerunEv:    scopeEv,
	}
	caps.hold(CapRerunChecks, rerun, ev)
	caps.hold(CapLockIssues, SupportYes, Evidence{Source: EvidenceDefault, Detail: "this product serves the issue lock on every version"})
	withPacing(&caps, spec.GitLab, "")
	return caps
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

// grantCaps answers at no request but a probe's: yes by default, since
// any reader can read the merge state and only its recalculation is refusable by
// role, and UNKNOWN after a [CodeScopeInsufficient] refusal, since this
// product checks a token's own permissions before the owner's access.
func (c *gitlabClient) grantCaps(ctx context.Context, probe grantProbe) (GrantCaps, error) {
	support, ev := SupportYes, Evidence{
		Source: EvidenceDefault,
		Detail: "no refusal on this connection names a missing permission, and the recalculation a caller can ask for is refusable by project role",
	}
	if refused, ok := c.heldRefusal(); ok {
		support, ev = SupportUnknown, refused
	}
	grant := GrantCaps{
		caps: map[GrantCap]verdict{CapReadMergeState: {s: support, ev: ev}},
	}
	if !probe.set {
		return grant, nil
	}
	const op = "GrantCaps"
	return c.probeGrant(call(ctx, c.core, op, op), op, grant, &probe)
}

// Two of its answers are three-valued for this product's sake: whether issues are
// enabled varies with the caller's permission, and push is reported as a role
// integer, from which no permission and no visibility are not the same answer.
//
// Each answer's evidence is zero, which is the expectation table's own row:
// measured anonymously, this product's project record carries none of the keys
// the two capabilities would name a source for, so evidence would state a
// source for values the record did not supply.
func (c *gitlabClient) repoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error) {
	const op = "RepoAffordances"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return RepoAffordances{}, err
	}
	var record gitlabwire.RestProject
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}", gitlabProjectRoute(repo, ""), &record)
	if resp != nil && resp.Redirected && transport.ContextSentinel(err) == nil {
		return RepoAffordances{}, c.moved(ctx, op, resp, err, &record)
	}
	if err != nil {
		return RepoAffordances{}, err
	}
	affordances := gitlabNormalizeAffordances(&record)
	if err := c.narrowPush(ctx, op, &affordances); err != nil {
		return RepoAffordances{}, err
	}
	return affordances, nil
}

// moved is the refusal of a repository-addressed read this product answered with a
// 301 to /projects/{id}, which is how it answers a moved project's old path: the
// forge id from the hop's location, the new home from the followed read where it
// answered one.
func (c *gitlabClient) moved(ctx context.Context, op string, resp *transport.Response, err error, record *gitlabwire.RestProject) error {
	reason := "this project answered from another address, which on this product is a rename or a transfer, and no readable project answered there, so re-point by its forge id or by listing the repositories again"
	var to *Repository
	if err == nil && record.PathWithNamespace != "" {
		home := gitlabNormalizeRepo(c.core, record)
		if err := c.narrowPush(ctx, op, &home.Affordances); err != nil {
			return err
		}
		to = &home
		reason = "this project answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored"
	}
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved, reason)
	return movedError(fe, c.core.ForgeIDIn(resp.Ended), to)
}
