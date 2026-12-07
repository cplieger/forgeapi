package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/githubwire"
	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// githubVersionsPath is where this product publishes the REST API versions an instance
// serves, which is the one-time fact the version pin turns on.
const githubVersionsPath = "/versions"

// githubRerunFailedJobs is the last segment of this product's re-run route, which decides
// the jobs a re-run starts again.
const githubRerunFailedJobs = "rerun-failed-jobs"

// It is connection setup, and what it costs is one request or two: the version set
// this instance serves is read here where no earlier REST request read it
// ([githubClient.ensurePin]), and the family is established from a header this product sends on every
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
// with [CodeFamilyUndetected], because every route, enumeration table and
// error mapping below this point is one family's.
func (c *githubClient) connectionCaps(ctx context.Context) (ConnectionCaps, error) {
	const op = "ConnectionCaps"
	ctx = call(ctx, c.core, op, op)
	if caps := c.cachedCaps(); caps != nil {
		return *caps, nil
	}
	if c.sawWitness() {
		if err := c.setupPin(ctx, op); err != nil {
			return ConnectionCaps{}, err
		}
		return c.holdCaps(EvidenceResponseHeader,
			"a response on this connection carried "+githubHeaderRequestID+", which this product sends on every response including a refusal"), nil
	}
	var meta githubwire.RestMeta
	resp, err := c.rawJSON(ctx, op, "GET /meta", "/meta", nil, &meta)
	if sentinel := transport.ContextSentinel(err); sentinel != nil {
		return ConnectionCaps{}, sentinel
	}
	if transport.IsRefused(err) || transport.IsHeld(err) || transport.BodyRefused(err) {
		return ConnectionCaps{}, err
	}
	if !c.sawWitness() {
		return ConnectionCaps{}, c.undetected(ctx, op, resp, err)
	}
	if askErr := c.setupPin(ctx, op); askErr != nil {
		return ConnectionCaps{}, askErr
	}
	source, detail := EvidenceMetadata, "the metadata endpoint answered for "+githubProductName(resp, meta.InstalledVersion)
	if err != nil {
		var fe *transport.Failure
		source, detail = EvidenceResponseHeader, "the metadata endpoint refused this credential, and "+githubHeaderRequestID+" established the family"
		if githubAsForgeError(err, &fe) {
			detail = "the metadata endpoint answered " + http.StatusText(fe.Status) + ", and " + githubHeaderRequestID + " established the family"
		}
	}
	return c.holdCaps(source, detail), nil
}

// ensurePin reads the versions this instance serves, once per connection and
// before its first business REST request, and hands the transport the pin
// where the set holds [githubwire.APIVersion]. A refusal the instance
// answered, a body that is not JSON and a set without the version leave the
// connection unpinned for good, on the instance's default, which an appliance
// below that version takes. A context end, a refused or deferred attempt, a
// throttle, a 401, a failure that reached no answer and a 2xx body the
// validation refused are the call's answer, and the next call reads again.
func (c *githubClient) ensurePin(ctx context.Context, op string) error {
	select {
	case c.pinGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.pinGate }()
	if c.pinRead {
		return nil
	}
	resp, err := c.rawJSON(ctx, op, "GET /versions", githubVersionsPath, nil, nil)
	if err != nil {
		fe, ok := errors.AsType[*transport.Failure](err)
		if !ok || fe.Status < http.StatusMultipleChoices || fe.Kind == codes.KindRateLimited || fe.Kind == codes.KindUnauthorized || fe.Code == CodeFamilyMismatch {
			return err
		}
		c.pinRead = true
		return nil
	}
	c.pinRead = true
	var served []string
	if transport.Decode(resp.Body, &served) == nil && slices.Contains(served, githubwire.APIVersion) {
		c.core.Pin(transport.VersionPin{Header: githubwire.APIVersionHeader, Version: githubwire.APIVersion, Echo: githubwire.HeaderVersionSelected})
	}
	return nil
}

// setupPin is [githubClient.ensurePin] at connection setup, where a versions
// read the credential is refused does not undo the family the witness
// established; the pin stays unread and the next REST call reads it again.
func (c *githubClient) setupPin(ctx context.Context, op string) error {
	err := c.ensurePin(ctx, op)
	if fe, ok := errors.AsType[*transport.Failure](err); ok && fe.Kind == codes.KindUnauthorized {
		return nil
	}
	return err
}

// holdCaps records this connection's one-time answers and returns them. source and
// detail are what established the family, which both the re-run verdict and its
// scope rest on.
func (c *githubClient) holdCaps(source EvidenceSource, detail string) ConnectionCaps {
	caps := ConnectionCaps{
		Caps: map[Capability]Support{CapRerunChecks: SupportUnknown},
		Ev: map[Capability]Evidence{CapRerunChecks: {
			Source: source,
			Detail: detail + "; the workflow runner is enabled per repository on this product, so no connection-scope read answers this capability and the per-repository read that would needs admin",
		}},
		Product: ProductGitHub,
		// The re-run is not gated on the verdict, so it is sent on every connection.
		RerunScope: RerunScopeFailedJobs,
		RerunScopeEv: Evidence{
			Source: source,
			Detail: detail + "; this product's re-run posts to /repos/{owner}/{repo}/actions/runs/{run_id}/" + githubRerunFailedJobs + ", which re-runs a run's failed jobs and their dependents",
		},
	}
	host := ""
	if githubwire.IsDotcom(c.core.WebBase()) {
		host = "github.com"
	}
	withPacing(&caps, spec.GitHub, host)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.caps = &caps
	return caps
}

// githubProductName is which product of this family answered, which the metadata endpoint's
// version member is what says: an appliance reports its installed version and the
// hosted instance carries no such key. The version is the instance's text, so it is
// quoted as resp's.
func githubProductName(resp *transport.Response, version string) string {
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
func (c *githubClient) undetected(ctx context.Context, op string, resp *transport.Response, err error) *transport.Failure {
	const message = "no witness of this family on the instance: no response has carried the " + githubHeaderRequestID +
		" header, which this product sends on every response including a refusal"
	var fe *transport.Failure
	if githubAsForgeError(err, &fe) {
		return c.core.FailOn(ctx, op, transport.REST(http.MethodGet), fe, CodeFamilyUndetected, codes.KindUnknown, message)
	}
	return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeFamilyUndetected, codes.KindUnknown, message)
}

func (c *githubClient) cachedCaps() *ConnectionCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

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
func (c *githubClient) grantCaps(ctx context.Context) (GrantCaps, error) {
	const op = "GrantCaps"
	ctx = call(ctx, c.core, op, op)
	if grant := c.cachedGrant(); grant != nil {
		return *grant, nil
	}
	_, resp, err := c.readUser(ctx, op)
	if err != nil {
		return GrantCaps{}, err
	}
	return c.heldGrant(resp, githubScopesOf(resp.Header)), nil
}

// heldGrant records the grant verdict and its evidence, scopes being what the
// identity read resp carried, and returns it.
func (c *githubClient) heldGrant(resp *transport.Response, scopes []string) GrantCaps {
	detail := "the identity read's scope header carries " + githubScopeList(resp, scopes) +
		", and the merge state this capability names is readable on this product whatever the grant"
	grant := GrantCaps{
		Caps: map[Capability]Support{CapReadMergeState: SupportYes},
		Ev: map[Capability]Evidence{
			CapReadMergeState: {Source: EvidenceResponseHeader, Detail: detail},
		},
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.grant = &grant
	return grant
}

// githubScopeList is the scope set as the evidence detail spells it, naming the empty case
// rather than rendering nothing: a fine-grained token is documented to report no
// scopes at all, so an empty list is a fact about the credential kind. The scopes
// are the instance's text, so they are quoted as resp's.
func githubScopeList(resp *transport.Response, scopes []string) string {
	if len(scopes) == 0 {
		return "no scopes, which is what a fine-grained credential reports"
	}
	return resp.Quote(strings.Join(scopes, ", ")).String()
}

func (c *githubClient) cachedGrant() *GrantCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.grant
}

// readUser is the identity read two operations share: the account body, whose email
// is the PUBLIC profile one and null where the profile carries none, and the answer,
// whose HEADER carries the scopes on this product ([githubScopesOf], measured on a classic
// credential).
// It names no [transport.Request.Into], so it is never revalidated: this product's
// 304 omits that header (measured), and the cache holds no scopes to serve.
func (c *githubClient) readUser(ctx context.Context, op string) (githubwire.RestUser, *transport.Response, error) {
	if err := c.ensurePin(ctx, op); err != nil {
		return githubwire.RestUser{}, nil, err
	}
	resp, err := c.core.Do(ctx, declare(c.core, "GET /user", &transport.Request{
		Op: op, Method: http.MethodGet, Path: "/user", Page: 1,
	}))
	c.noteResponse(resp)
	if err != nil {
		return githubwire.RestUser{}, nil, err
	}
	var user githubwire.RestUser
	if err := transport.Decode(resp.Body, &user); err != nil {
		return githubwire.RestUser{}, nil, c.core.FailDecode(ctx, op, transport.REST(http.MethodGet), resp, err)
	}
	return user, resp, nil
}

// githubScopesOf reads the comma-separated scope list from an authenticated identity
// response's X-OAuth-Scopes header.
func githubScopesOf(header http.Header) []string {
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

// repoAffordances reads from the repository's own
// record, read on every call and revalidated while the read cache is on, so an
// unchanged record's not-modified answer bills nothing when the request carries an
// Authorization header. A merge queue is a ruleset property here, which the record
// carries on neither route and which costs a request per ruleset to read, so
// [RepoAffordances.MergeTrain] is [SupportUnknown] with default
// evidence. A listing row carries no merge-strategy flags (measured), so a caller
// that needs [RepoAffordances.MergeStrategies] pays this read.
func (c *githubClient) repoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error) {
	const op = "RepoAffordances"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return RepoAffordances{}, err
	}
	var record githubwire.RestRepo
	if _, err := c.readRepoJSON(ctx, op, "GET /repos/{owner}/{repo}", githubRepoRoute(repo, ""), nil, &record); err != nil {
		return RepoAffordances{}, err
	}
	return githubNormalizeAffordances(&record), nil
}
