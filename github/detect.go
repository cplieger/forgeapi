package github

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// versionsPath is where this product publishes the REST API versions an instance
// serves, which is the one-time fact the version pin turns on.
const versionsPath = "/versions"

// rerunFailedJobs is the last segment of this product's re-run route, which decides
// the jobs a re-run starts again.
const rerunFailedJobs = "rerun-failed-jobs"

// ConnectionCaps implements [forgeapi.Capabilities].
//
// It is connection setup, and what it costs is one request or two: the version set
// this instance serves is read here, because which REST API version this connection
// runs under is a one-time fact about the instance and this is the row that prices
// it, and the family is established from a header this product sends on every
// response including a refusal, so a connection that has already sent anything needs
// no request for that half and one that has not reads the metadata endpoint to get
// it. Every answer is held with the client, so every later call costs nothing.
//
// The one capability this scope carries is the re-run of failed checks, and it is
// UNKNOWN on this product by measurement rather than by omission: the workflow runner
// is enabled per REPOSITORY rather than per instance or per version, no
// connection-scope read names it, the read that answers it for one repository needs
// admin, and a workflow-runs read answers 200 whether the runner is enabled or merely
// unused. So the verdict is unknown with its evidence saying why, which renders a
// control with its reason, and what refuses a re-run in practice is the instance's own
// answer to it.
//
// A metadata read the credential cannot make is not a failure here, and that is a
// decision rather than a swallow: the header still names the product, so the family
// IS established, and what could not be read was a version this scope's verdict does
// not turn on. A response carrying no such header and no prior witness is REFUSED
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
	if c.sawWitness() {
		if err := c.askVersions(ctx, op); err != nil {
			return forgeapi.ConnectionCaps{}, err
		}
		return c.holdCaps(forgeapi.EvidenceResponseHeader,
			"a response on this connection carried "+headerRequestID+", which this product sends on every response including a refusal"), nil
	}
	var meta restMeta
	resp, err := c.readJSON(ctx, op, "/meta", nil, &meta)
	if sentinel := transport.ContextSentinel(err); sentinel != nil {
		return forgeapi.ConnectionCaps{}, sentinel
	}
	if transport.IsRefused(err) || transport.IsDeferred(err) {
		return forgeapi.ConnectionCaps{}, err
	}
	if !c.sawWitness() {
		return forgeapi.ConnectionCaps{}, c.undetected(ctx, op, resp, err)
	}
	if askErr := c.askVersions(ctx, op); askErr != nil {
		return forgeapi.ConnectionCaps{}, askErr
	}
	source, detail := forgeapi.EvidenceMetadata, "the metadata endpoint answered for "+productName(resp, meta.InstalledVersion)
	if err != nil {
		var fe *transport.Failure
		source, detail = forgeapi.EvidenceResponseHeader, "the metadata endpoint refused this credential, and "+headerRequestID+" established the family"
		if asForgeError(err, &fe) {
			detail = "the metadata endpoint answered " + http.StatusText(fe.Status) + ", and " + headerRequestID + " established the family"
		}
	}
	return c.holdCaps(source, detail), nil
}

// askVersions resolves whether this instance serves the version this family pins,
// which decides whether every later REST request of this connection carries the pin.
// A read the credential cannot make, a route the instance does not serve and a set
// without the pinned version leave the pin OFF, the instance's own default, which an
// appliance below that version takes, so none of them fails setup. It answers only
// the caller's context ending, a refused attempt and a deferral, which asked nothing.
func (c *Client) askVersions(ctx context.Context, op string) error {
	var served []string
	_, err := c.readJSON(ctx, op, versionsPath, nil, &served)
	switch {
	case transport.IsRefused(err), transport.IsDeferred(err):
		return err
	case err == nil:
		c.holdPin(slices.Contains(served, APIVersion))
	}
	return ctx.Err()
}

// holdCaps records this connection's one-time answers and returns them. source and
// detail are what established the family, which both the re-run verdict and its
// scope rest on.
func (c *Client) holdCaps(source forgeapi.EvidenceSource, detail string) forgeapi.ConnectionCaps {
	caps := forgeapi.ConnectionCaps{
		Caps: map[forgeapi.Capability]forgeapi.Support{forgeapi.CapRerunChecks: forgeapi.SupportUnknown},
		Ev: map[forgeapi.Capability]forgeapi.Evidence{forgeapi.CapRerunChecks: {
			Source: source,
			Detail: detail + "; the workflow runner is enabled per repository on this product, so no connection-scope read answers this capability and the per-repository read that would needs admin",
		}},
		Product: forgeapi.ProductGitHub,
		// The re-run is not gated on the verdict, so it is sent on every connection.
		RerunScope: forgeapi.RerunScopeFailedJobs,
		RerunScopeEv: forgeapi.Evidence{
			Source: source,
			Detail: detail + "; this product's re-run posts to /repos/{owner}/{repo}/actions/runs/{run_id}/" + rerunFailedJobs + ", which re-runs a run's failed jobs and their dependents",
		},
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.caps = &caps
	return caps
}

// productName is which product of this family answered, which the metadata endpoint's
// version member is what says: an appliance reports its installed version and the
// hosted instance carries no such key. The version is the instance's text, so it is
// quoted as resp's.
func productName(resp *transport.Response, version string) string {
	if version == "" {
		return "the hosted instance, which reports no installed version"
	}
	return "an appliance at " + resp.Quote(version).String()
}

// undetected is the refusal a connection whose family cannot be established answers.
// It carries the real status where a request was made and answered, because the
// request WAS made and identified no family, which is what separates this code from
// the refusals reached before anything was sent: err's own where the read failed,
// else resp's.
func (c *Client) undetected(ctx context.Context, op string, resp *transport.Response, err error) *transport.Failure {
	const message = "no witness of this family on the instance: no response has carried the " + headerRequestID +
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

// GrantCaps implements [forgeapi.Capabilities].
//
// It costs AT MOST one request, the identity read whose response header carries what
// the credential is trusted with, and nothing on a connection that has already made
// that read.
//
// What it publishes is whether the merge STATE is readable, and on this product that
// is yes whatever the grant, measured: one document answered the merge state beside a
// viewer permission of READ and a viewer that could not update the pull request. So
// routing it through an unknown would render a disabled control with a reason that is
// not true, and the grant-scoped unknown belongs to the family whose recheck needs a
// project role. What the scope header does add is the EVIDENCE, which names the scopes
// the credential actually holds, and a fine-grained token reports an empty set there,
// which is why the detail says what was read rather than inferring from it.
func (c *Client) GrantCaps(ctx context.Context) (forgeapi.GrantCaps, error) {
	v, err := c.grantCaps(ctx)
	return v, bridge.Err(err)
}

func (c *Client) grantCaps(ctx context.Context) (forgeapi.GrantCaps, error) {
	const op = "GrantCaps"
	ctx = transport.Call(ctx, op)
	if grant := c.cachedGrant(); grant != nil {
		return *grant, nil
	}
	_, resp, err := c.readUser(ctx, op)
	if err != nil {
		return forgeapi.GrantCaps{}, err
	}
	return c.heldGrant(resp, scopesOf(resp.Header)), nil
}

// heldGrant records the grant verdict and its evidence, scopes being what the
// identity read resp carried, and returns it.
func (c *Client) heldGrant(resp *transport.Response, scopes []string) forgeapi.GrantCaps {
	detail := "the identity read's scope header carries " + scopeList(resp, scopes) +
		", and the merge state this capability names is readable on this product whatever the grant"
	grant := forgeapi.GrantCaps{
		Caps: map[forgeapi.Capability]forgeapi.Support{forgeapi.CapReadMergeState: forgeapi.SupportYes},
		Ev: map[forgeapi.Capability]forgeapi.Evidence{
			forgeapi.CapReadMergeState: {Source: forgeapi.EvidenceResponseHeader, Detail: detail},
		},
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.grant = &grant
	return grant
}

// scopeList is the scope set as the evidence detail spells it, naming the empty case
// rather than rendering nothing: a fine-grained token is documented to report no
// scopes at all, so an empty list is a fact about the credential kind. The scopes
// are the instance's text, so they are quoted as resp's.
func scopeList(resp *transport.Response, scopes []string) string {
	if len(scopes) == 0 {
		return "no scopes, which is what a fine-grained credential reports"
	}
	return resp.Quote(strings.Join(scopes, ", ")).String()
}

func (c *Client) cachedGrant() *forgeapi.GrantCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.grant
}

// readUser is the identity read two operations share: the account body, whose email
// is the PUBLIC profile one and null where the profile carries none, and the answer,
// whose HEADER carries the scopes on this product ([scopesOf], measured on a classic
// credential).
// It names no [transport.Request.Into], so it is never revalidated: this product's
// 304 omits that header (measured), and the cache holds no scopes to serve.
func (c *Client) readUser(ctx context.Context, op string) (restUser, *transport.Response, error) {
	resp, err := c.core.Do(ctx, &transport.Request{
		Op: op, Method: http.MethodGet, Exchange: transport.ExchangeRead, Replay: transport.ReplayRead, Path: "/user", Page: 1, Headers: c.restHeaders(),
	})
	c.noteResponse(resp)
	if err != nil {
		return restUser{}, nil, err
	}
	var user restUser
	if err := transport.Decode(resp.Body, &user); err != nil {
		return restUser{}, nil, c.core.FailDecode(ctx, op, transport.REST(http.MethodGet), resp, err)
	}
	return user, resp, nil
}

// scopesOf reads the comma-separated scope list from an authenticated identity
// response's X-OAuth-Scopes header.
func scopesOf(header http.Header) []string {
	raw := strings.TrimSpace(header.Get("X-OAuth-Scopes"))
	if raw == "" {
		return nil
	}
	var out []string
	for field := range strings.SplitSeq(raw, ",") {
		if scope := strings.TrimSpace(field); scope != "" {
			out = append(out, scope)
		}
	}
	return out
}

// RepoAffordances implements [forgeapi.Capabilities] from the repository's own
// record, read on every call and revalidated while the read cache is on, so an
// unchanged record's not-modified answer bills nothing when the request carries an
// Authorization header. A merge queue is a ruleset property here, which the record
// carries on neither route and which costs a request per ruleset to read, so
// [forgeapi.RepoAffordances.MergeTrain] is [forgeapi.SupportUnknown] with default
// evidence. A listing row carries no merge-strategy flags (measured), so a caller
// that needs [forgeapi.RepoAffordances.MergeStrategies] pays this read.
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
	var record restRepo
	if _, err := c.readRepoJSON(ctx, op, repoRoute(repo, ""), nil, &record); err != nil {
		return forgeapi.RepoAffordances{}, err
	}
	return normalizeAffordances(&record), nil
}
