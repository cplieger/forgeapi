package forgeapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The evidence order on this family runs version body, then the default.
// Neither product sends a version response header, measured on both, so the
// cheapest evidence here is the version BODY, whose Gitea substring separates
// the two products; the header order above it matters only if a future release
// restores one.
const (
	// giteaRerunFailedJobs is the last segment of Gitea's re-run of a run's
	// failed jobs, which Forgejo does not serve.
	giteaRerunFailedJobs = "rerun-failed-jobs"
	// giteaWholeRun is the last segment of Forgejo's re-run of a whole finished
	// run, RerunActionRun. Gitea serves one too, beside its failed-jobs route,
	// and that one is never taken.
	giteaWholeRun = "rerun"

	// The two product names the API document titles itself with, measured as
	// "Gitea API" on gitea.com and "Forgejo API" on codeberg.org. The document is
	// a witness of the FAMILY only where it names one of them: a document is a
	// thing any service can serve, and its presence alone identifies nobody.
	giteaTitleGitea   = "Gitea"
	giteaTitleForgejo = "Forgejo"

	// The two headers a product of this family would name itself with, in the
	// precedence order the evidence rule states. Neither product sends one today,
	// measured on both, which is why the version body is this family's evidence
	// source; they are read because a release that restored one would be the
	// cheapest witness there is.
	giteaHeaderForgejoVersion = "X-Forgejo-Version"
	giteaHeaderGiteaVersion   = "X-Gitea-Version"

	// giteaReleaseComponents is how many dot-separated numeric components both
	// products open their version body with, measured on gitea.com and
	// codeberg.org: 1.27.0+dev-954-g1f3981a301 and
	// 16.0.0-dev-753-6bcc6da0+gitea-1.22.0.
	giteaReleaseComponents = 3
)

// connectionCaps is [Open]'s detection read on this family.
//
// A context that ends after the family is established answers its product alone
// beside the context's error, with no capability state: the product is identified,
// so the failure is that product's rather than this family's absence, which nothing
// on the failure itself says. Every other failure answers the zero value.
func (c *giteaClient) connectionCaps(ctx context.Context) (ConnectionCaps, error) {
	const op = "Open"
	ctx = call(ctx, c.core, op, op)
	// resolveMaximum's caller holds the resolution owner.
	if err := c.takeResolve(ctx); err != nil {
		return ConnectionCaps{}, err
	}
	defer c.giveResolve()
	last, err := c.resolveVersion(ctx)
	if err != nil {
		return ConnectionCaps{}, err
	}
	// The family is established before any capability is answered, because
	// every route, enumeration table and error mapping below this point is per
	// family: a server this one cannot identify must not be served as if it had
	// been.
	if err := c.establishFamily(ctx, last); err != nil {
		return ConnectionCaps{}, err
	}
	// The instance's stated maximum page size is the last of setup's reads, and setup
	// does not fail on its answer: only a page-numbered list needs the fact, and a list
	// on a connection holding none reads it again before its first page, so a refusal
	// or a malformed answer here leaves the connection holding nothing. The caller's
	// context ending in it still ends setup with its sentinel.
	_, _ = c.resolveMaximum(ctx, op)
	if err := ctx.Err(); err != nil {
		return ConnectionCaps{Product: c.heldProduct()}, err
	}
	version, _ := c.versions.held()
	return c.heldCaps(version), nil
}

// heldCaps answers with no request, from the product the detection read or
// the witness named and version, the one the connection holds, so a version
// read again after an upgrade moves the lock and the re-run with it.
func (c *giteaClient) heldCaps(version string) ConnectionCaps {
	return giteaCaps(c.heldProduct(), version)
}

// heldProduct is the product the detection read or the witness named,
// unknown before either.
func (c *giteaClient) heldProduct() Product {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.product
}

// giteaCaps is this family's connection scope for product at version, ""
// where the connection holds none.
func giteaCaps(product Product, version string) ConnectionCaps {
	rerun, ev, verb := giteaRerunCapability(product, version)
	caps := ConnectionCaps{
		Family:     FamilyGitea,
		Product:    product,
		rerunScope: giteaRerunScope(verb),
		rerunEv:    ev,
	}
	caps.hold(CapRerunChecks, rerun, ev)
	lock, lockEv := giteaLockCapability(product, version)
	caps.hold(CapLockIssues, lock, lockEv)
	row := spec.Gitea
	if product == ProductForgejo {
		row = spec.Forgejo
	}
	withPacing(&caps, row, "")
	return caps
}

// giteaRerunCapability is the re-run's verdict on product at version, the
// evidence behind it and the last path segment of the route it posts to,
// empty where none is served. Gitea serves both routes from the same release
// and takes failed-jobs, which re-runs only what failed; Forgejo serves the
// whole-run one alone.
func giteaRerunCapability(product Product, version string) (Support, Evidence, string) {
	floor, verb := spec.FloorGiteaRerun, giteaRerunFailedJobs
	if product == ProductForgejo {
		floor, verb = spec.FloorForgejoRerun, giteaWholeRun
	}
	s, ev := giteaVersionPlaced(version, floor)
	if s != SupportYes {
		verb = ""
	}
	return s, ev, verb
}

// giteaLockCapability is the issue lock's verdict on product at version and
// the evidence behind it.
func giteaLockCapability(product Product, version string) (Support, Evidence) {
	floor := spec.FloorGiteaLock
	if product == ProductForgejo {
		floor = spec.FloorForgejoLock
	}
	return giteaVersionPlaced(version, floor)
}

// writeVersion is the product and the version op, a lock or a re-run sent
// with method, is gated on, with the context the write is sent on: the
// [giteaClient.heldProduct], what [versionHolder.need] answers, "" where that
// is a held refusal or failure, and the error it passes through unheld. The
// write's bound starts after the read, which spends its own. A connection
// that would refuse op's write refuses it first, so it sends no version read
// for it.
func (c *giteaClient) writeVersion(ctx context.Context, op, method string) (context.Context, Product, string, error) {
	if fe := c.core.RefuseWrite(ctx, op, method); fe != nil {
		return ctx, ProductUnknown, "", fe
	}
	ctx, version, state, err := c.versions.needState(ctx)
	if err != nil && state == VersionUnread {
		return ctx, ProductUnknown, "", err
	}
	return transport.Nested(ctx), c.heldProduct(), version, nil
}

// giteaVersionPlaced is a route's verdict at version, from floor, the release
// that first serves it. A version the table cannot place answers unknown and
// never yes: none held, which no read, a refused one and a failed one leave,
// and an unreleased build of floor's own release, whose numbers meet the floor
// while its routes may not.
func giteaVersionPlaced(version, floor string) (Support, Evidence) {
	const served = "served from "
	switch {
	case version == "":
		return SupportUnknown, Evidence{Source: EvidenceDefault, Detail: "the connection holds no version, which this route is served by"}
	case giteaUnreleasedBuildOf(version, floor):
		return SupportUnknown, Evidence{Source: EvidenceVersion, Detail: served + floor + ", and this is a development, pre-release or other unreleased build of it, which can predate the route"}
	case spec.VersionAtLeast(version, floor):
		return SupportYes, Evidence{Source: EvidenceVersion, Detail: served + floor}
	}
	return SupportNo, Evidence{Source: EvidenceVersion, Detail: served + floor, Floor: floor}
}

// giteaUnreleasedBuildOf reports whether version is a build of floor's own
// release other than the release and other than a build past its tag
// ([giteaDescribedPast]): anything after its numbers but Forgejo's +gitea-
// compatibility mark, which its releases carry.
func giteaUnreleasedBuildOf(version, floor string) bool {
	release := floor + strings.Repeat(".0", giteaReleaseComponents-1-strings.Count(floor, "."))
	rest, ok := strings.CutPrefix(version, release)
	if !ok || rest == "" || strings.HasPrefix(rest, giteaCompatibleMark) || giteaDescribedPast(rest) {
		return false
	}
	return rest[0] == '-' || rest[0] == '+'
}

// giteaDescribedPast reports whether rest, what follows a release's numbers, is
// the git describe form each product's build reports N > 0 commits past the
// release's tag, as instances such as codeberg.org run: Forgejo's -N-<hash> with
// one +gitea- mark or none, and Gitea's +N-g<hash>
// (https://codeberg.org/forgejo/forgejo/src/tag/v17.0.0/Makefile#L98-L103,
// https://github.com/go-gitea/gitea/blob/v1.26.0/Makefile#L98). Such a build is
// checked against its tagged release.
func giteaDescribedPast(rest string) bool {
	if rest == "" || rest[0] != '-' && rest[0] != '+' {
		return false
	}
	count, hash, ok := strings.Cut(rest[1:], "-")
	if !ok || strings.Trim(count, "0") == "" || strings.Trim(count, "0123456789") != "" {
		return false
	}
	hash, mark, marked := strings.Cut(hash, "+")
	api, ok := strings.CutPrefix("+"+mark, giteaCompatibleMark)
	if marked && (!ok || api == "" || strings.ContainsAny(api, "+ ")) {
		return false
	}
	hash = strings.TrimPrefix(hash, "g")
	return len(hash) >= 7 && len(hash) <= 40 && strings.Trim(hash, "0123456789abcdefABCDEF") == ""
}

// giteaCompatibleMark opens the build metadata Forgejo appends to each
// release's version, naming the Gitea API it keeps compatible with.
const giteaCompatibleMark = "+gitea-"

// giteaRerunScope is what the re-run through verb starts again, the same verb
// [giteaClient.rerunRoute] posts to.
func giteaRerunScope(verb string) RerunScope {
	switch verb {
	case giteaRerunFailedJobs:
		return RerunScopeFailedJobs
	case giteaWholeRun:
		return RerunScopeWholeRun
	}
	return RerunScopeUnknown
}

// resolveVersion reads the version body once per connection and holds it with the
// client, with the version header and whether the body's Gitea marker names the
// other product: the first reads the product is established from. It answers the
// read it made, none where the connection held the version already. It accepts only
// the FORM both products report, three dot-separated numeric components and what
// each appends, because any service answering this route with a version key would
// otherwise be served as this family.
func (c *giteaClient) resolveVersion(ctx context.Context) (giteaRead, error) {
	const op = "Open"
	c.mu.Lock()
	known := c.version != ""
	c.mu.Unlock()
	if known {
		return giteaRead{}, nil
	}
	var body giteawire.Version
	resp, err := c.core.Do(ctx, declare(c.core, "GET /version", &transport.Request{
		Op: op, Method: http.MethodGet, Path: "/version", Into: &body,
	}))
	if err != nil {
		return giteaRead{}, err
	}
	read := giteaRead{resp: resp}
	answer := giteaVersionAnswer(resp, body.Version)
	version := answer.raw
	if version == "" {
		return read, c.refuse(ctx, read, CodeFamilyUndetected, codes.KindUnknown,
			"the version body carries no release this family's products report")
	}
	c.versions.detected(ctx, op, answer, nil)
	c.mu.Lock()
	c.version = version
	c.forgejo = strings.Contains(version, giteawire.ForgejoMarker)
	c.namedBy = giteaNamingHeader(resp.Header)
	c.mu.Unlock()
	return read, nil
}

// giteaNamingHeader is the version header a product of this family named itself with,
// empty where the response carried neither, which is what both products do today.
func giteaNamingHeader(header http.Header) string {
	for _, name := range []string{giteaHeaderForgejoVersion, giteaHeaderGiteaVersion} {
		if value := header.Get(name); value != "" {
			return name
		}
	}
	return ""
}

// giteaNumericRelease reports whether a version body opens with the release form both
// products report. It is the first of the two witnesses detection needs.
func giteaNumericRelease(version string) bool {
	rest := version
	for i := range giteaReleaseComponents {
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		if digits == 0 {
			return false
		}
		rest = rest[digits:]
		if i == giteaReleaseComponents-1 {
			return true
		}
		if !strings.HasPrefix(rest, ".") {
			return false
		}
		rest = rest[1:]
	}
	return true
}

// establishFamily names the product by a second witness after the version body's
// form and refuses a connection it cannot name, since a release number or a document
// any service can serve names none. A walk takes no product from the route's 404: an
// unrelated server also answers a path it lacks 404, which only a connection naming
// the family may read as Gitea ([giteaClient.witness]).
func (c *giteaClient) establishFamily(ctx context.Context, last giteaRead) error {
	const op = "Open"
	c.mu.Lock()
	forgejo, namedBy := c.forgejo, c.namedBy
	c.mu.Unlock()
	var doc *giteawire.SwaggerDoc
	var route giteaRouteAnswer
	if !forgejo && namedBy == "" {
		var err error
		if doc, last, err = c.resolveSwagger(ctx, op); err != nil {
			return err
		}
		if last.notFound != nil {
			if route, last, err = c.forgejoRoute(ctx, op, last); err != nil {
				return err
			}
		}
	}
	product := giteaWitnessedProduct(namedBy, forgejo, doc, route)
	if product == ProductUnknown {
		return c.refuse(ctx, last, CodeFamilyUndetected, codes.KindUnknown,
			"no second witness of this family on the instance: the version body carries neither product's own marker, no version header names one, no API document of this family's own names the product, nor, where the instance serves none, a release on Forgejo's own version route; a Gitea that serves no API document opens on a connection that names FamilyGitea, with an APIBaseURL, where one is set, ending in /api/v1")
	}
	c.mu.Lock()
	c.product = product
	c.mu.Unlock()
	return nil
}

// witness holds a pinned connection to this family before any business read: the
// version body, then, where neither it nor a version header names the product,
// Forgejo's own version route, never the API document. The pin names the family, so
// the route's 404 names Gitea, which mounts none. No release on the version route,
// any other answer on Forgejo's, and a product other than want (unless want is
// [ProductUnknown]) answer [CodeFamilyMismatch]; an API base that places no route
// where one is needed answers [CodeConnectionInvalid]; other failures are unchanged.
func (c *giteaClient) witness(ctx context.Context, want Product) error {
	const op = "Open"
	ctx = call(ctx, c.core, op, op)
	last, err := c.resolveVersion(ctx)
	if err != nil {
		fe, absent := giteaNotFound(err)
		if !absent && (!giteaAsForgeError(err, &fe) || fe.Source || fe.Code != CodeFamilyUndetected) {
			return err
		}
		return c.core.FailOn(ctx, op, transport.REST(http.MethodGet), fe, CodeFamilyMismatch, codes.KindUnsupported,
			"the instance's version route answered no release of Gitea or Forgejo, which the connection's family names")
	}
	c.mu.Lock()
	forgejo, namedBy := c.forgejo, c.namedBy
	c.mu.Unlock()
	var route giteaRouteAnswer
	if !forgejo && namedBy == "" {
		if route, last, err = c.forgejoRoute(ctx, op, last); err != nil {
			return err
		}
	}
	product := giteaWitnessedProduct(namedBy, forgejo, nil, route)
	if product == ProductUnknown && route == giteaRouteAbsent {
		product = ProductGitea
	}
	switch {
	case route == giteaRouteUnplaced:
		return c.refuse(ctx, last, CodeConnectionInvalid, codes.KindUnknown,
			"the version body names no product, and a Gitea-family API base URL that does not end in /api/v1 does not show where the forge mounts Forgejo's version route, which would name one; name an APIBaseURL ending in /api/v1, or none")
	case product == ProductUnknown:
		return c.refuse(ctx, last, CodeFamilyMismatch, codes.KindUnsupported,
			"neither the version body nor Forgejo's own version route names Gitea or Forgejo, which the connection's family names: the route answered neither a release nor a 404")
	case want != ProductUnknown && product != want:
		return c.refuse(ctx, last, CodeFamilyMismatch, codes.KindUnsupported,
			"the instance names another product than the known instance's")
	}
	c.mu.Lock()
	c.product = product
	c.mu.Unlock()
	return nil
}

// giteaWitnessedProduct is the product the first witness names, in the evidence order: a
// version header, the version body's marker, a release on Forgejo's own version route,
// then the API document's title. A missing document, one titled for something else,
// and the route's 404 name nobody: any server answers a path it lacks with 404.
func giteaWitnessedProduct(namedBy string, marker bool, doc *giteawire.SwaggerDoc, route giteaRouteAnswer) Product {
	switch {
	case namedBy == giteaHeaderForgejoVersion, namedBy == "" && marker:
		return ProductForgejo
	case namedBy == giteaHeaderGiteaVersion:
		return ProductGitea
	case route == giteaRouteRelease:
		return ProductForgejo
	case doc == nil:
		return ProductUnknown
	case strings.Contains(doc.Info.Title, giteaTitleForgejo):
		return ProductForgejo
	case strings.Contains(doc.Info.Title, giteaTitleGitea):
		return ProductGitea
	}
	return ProductUnknown
}

// giteaRead is one detection read's outcome: the answer it came on, or the
// forge's own 404 it ended in, both nil where nothing was sent.
type giteaRead struct {
	resp     *transport.Response
	notFound *transport.Failure
}

// refuse is Open's detection refusal of code, built on last, the last read it made:
// the request WAS made, so the refusal carries that read's status and figures, which
// is what separates these codes from the refusals reached before anything was sent.
func (c *giteaClient) refuse(ctx context.Context, last giteaRead, code string, kind codes.Kind, message string) *transport.Failure {
	const op = "Open"
	ex := transport.REST(http.MethodGet)
	if last.notFound != nil {
		return c.core.FailOn(ctx, op, ex, last.notFound, code, kind, message)
	}
	return c.core.Fail(ctx, op, ex, last.resp, code, kind, message)
}

// giteaNotFound is err's failure where it is a 404 read whole that the transport
// classified not found, whoever wrote it, a proxy in front of the forge included: the
// answer that says the route is not served there. A credential source's refusal can
// carry a 404 of its own, and a 404 cut short or over the bound keeps its own verdict.
func giteaNotFound(err error) (*transport.Failure, bool) {
	var fe *transport.Failure
	if !giteaAsForgeError(err, &fe) || fe.Source || fe.Status != http.StatusNotFound || fe.Kind != codes.KindNotFound {
		return nil, false
	}
	return fe, true
}

// giteaDocument is the API document's read as the connection holds it. The held
// answer drops its body, which would otherwise stay held for the connection's life.
type giteaDocument struct {
	doc  *giteawire.SwaggerDoc
	read giteaRead
}

// resolveSwagger reads the API document for the product its title names once per
// connection and holds it with its read, never per call and never per repository: a
// repeated read of a document this size would dominate every other figure in the
// budget. A 404 and an answer that does not decode are no error and answer nil.
func (c *giteaClient) resolveSwagger(ctx context.Context, op string) (*giteawire.SwaggerDoc, giteaRead, error) {
	c.mu.Lock()
	held := c.document
	c.mu.Unlock()
	if held != nil {
		return held.doc, held.read, nil
	}
	target := strings.TrimSuffix(c.core.WebBase().String(), "/") + "/swagger.v1.json"
	req := declare(c.core, "GET /swagger.v1.json", &transport.Request{
		Op: op, Method: http.MethodGet, AbsoluteURL: target,
		MaxBytes: giteaMaxSwaggerBytes,
	})
	resp, err := c.core.Do(transport.Asking(ctx, transport.NotFound), req)
	held = &giteaDocument{}
	if err != nil {
		fe, ok := giteaNotFound(err)
		if !ok {
			return nil, giteaRead{}, err
		}
		held.read = giteaRead{notFound: fe}
	} else {
		var doc giteawire.SwaggerDoc
		if transport.Decode(&req.Row, resp.Body, &doc) == nil {
			held.doc = &doc
		}
		answer := *resp
		answer.Body = nil
		held.read = giteaRead{resp: &answer}
	}
	c.mu.Lock()
	c.document = held
	c.mu.Unlock()
	return held.doc, held.read, nil
}

// giteaRouteAnswer is what Forgejo's own version route answered, its zero
// value where nothing asked it.
type giteaRouteAnswer int

const (
	_ giteaRouteAnswer = iota
	// giteaRouteRelease is a version body opening with a release, which
	// names Forgejo.
	giteaRouteRelease
	// giteaRouteAbsent is the route's 404.
	giteaRouteAbsent
	// giteaRouteNeither is a body carrying no release.
	giteaRouteNeither
	// giteaRouteUnplaced is an API base not ending in /api/v1, beside which
	// no such route is known, so nothing was sent.
	giteaRouteUnplaced
)

// forgejoRoute reads Forgejo's own version route beside the REST root, on the API
// host and with the credential: where the instance requires sign-in, so does the
// route
// (https://codeberg.org/forgejo/forgejo/src/tag/v17.0.0/routers/api/shared/middleware.go#L43-L45).
// It answers the read it made, and last where it made none: an API base not ending in
// /api/v1 does not show where the forge mounts the route, and a guessed place would
// carry the credential there, so nothing is sent for it.
func (c *giteaClient) forgejoRoute(ctx context.Context, op string, last giteaRead) (giteaRouteAnswer, giteaRead, error) {
	target, ok := giteawire.ForgejoVersionURL(c.core.APIBase())
	if !ok {
		return giteaRouteUnplaced, last, nil
	}
	var body giteawire.Version
	resp, err := c.core.Do(transport.Asking(ctx, transport.NotFound), declare(c.core, "GET /api/forgejo/v1/version", &transport.Request{
		Op: op, Method: http.MethodGet, AbsoluteURL: target, Into: &body,
	}))
	if err != nil {
		if fe, ok := giteaNotFound(err); ok {
			return giteaRouteAbsent, giteaRead{notFound: fe}, nil
		}
		return 0, last, err
	}
	read := giteaRead{resp: resp}
	if !giteaNumericRelease(body.Version) {
		return giteaRouteNeither, read, nil
	}
	return giteaRouteRelease, read, nil
}

// giteaMaxSwaggerBytes bounds the one document that is legitimately large: the two
// products' documents measure near a megabyte, so a bound below that would refuse
// a working instance.
const giteaMaxSwaggerBytes = 4 << 20

// giteaSettingsPath is the route both products state their API settings on, the most
// rows one page of a list serves among them.
const giteaSettingsPath = "/settings/api"

// giteaSettingsLife is how long a page size the instance stated is believed. An
// administrator can lower it while the client is in use, and then every page is
// short, which is how a list ends. One small read a minute keeps a list from
// ending in silence for good.
const giteaSettingsLife = time.Minute

// giteaRefreshWait bounds the read of a size the client already holds one of, so
// a slow answer leaves the call its time.
var giteaRefreshWait = 2 * time.Second

// statedMaximum is the most rows one page of a list serves on this instance, read
// again after [giteaSettingsLife] and held with the client.
//
// Both products cap a page at the administrator's max_response_items whatever limit
// is asked for, so a page short of a limit the instance never honoured would read as
// the end of the list. A connection holding no maximum, one never set up or one whose
// setup could not read it, reads it here, under the connection's one resolution
// owner, and that read is the connection's discovery rather than the call's. Where it
// still fails, the caller fails with the read's own refusal and sends nothing, since
// no limit it could send has a short page it could read; no default stands in for
// the instance's statement, because an administrator can set the maximum below the
// products' shipped one.
func (c *giteaClient) statedMaximum(ctx context.Context, op string) (int, error) {
	if held := c.heldSize(ctx, op, &c.maxItems); held > 0 {
		return held, nil
	}
	if err := c.takeResolve(ctx); err != nil {
		return 0, err
	}
	defer c.giveResolve()
	return c.resolveMaximum(ctx, op)
}

// heldSize is one of the page sizes the client holds, zero for none. One caller
// asks for a size older than [giteaSettingsLife] again; the others go on with
// what is held meanwhile, and all of them do where the answer does not come or
// states none.
func (c *giteaClient) heldSize(ctx context.Context, op string, size *int) int {
	held, old := c.lastSize(size)
	if held == 0 || !old {
		return held
	}
	select {
	case c.resolve <- struct{}{}:
	default:
		return held
	}
	defer c.giveResolve()
	ctx, cancel := context.WithTimeout(ctx, giteaRefreshWait)
	defer cancel()
	_, _, _ = c.readSettings(ctx, op)
	held, _ = c.lastSize(size)
	return held
}

// lastSize is a page size as it was last read, and whether that is too long ago.
func (c *giteaClient) lastSize(size *int) (last int, old bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return *size, c.clock().Sub(c.settingsAt) >= giteaSettingsLife
}

// takeResolve makes the caller the connection's resolution owner, waiting no longer
// than ctx allows, so a call behind a setup read that has not answered ends at its
// own deadline with the context's own error.
func (c *giteaClient) takeResolve(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.resolve <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *giteaClient) giveResolve() { <-c.resolve }

// resolveMaximum reads the settings route where the connection holds no maximum. Its
// caller holds the resolution owner. An answer carrying no positive maximum is
// refused as malformed, because it states nothing a page can be measured against.
func (c *giteaClient) resolveMaximum(ctx context.Context, op string) (int, error) {
	if held, _ := c.lastSize(&c.maxItems); held > 0 {
		return held, nil
	}
	body, resp, err := c.readSettings(ctx, op)
	if err != nil {
		return 0, err
	}
	if body.MaxResponseItems <= 0 {
		return 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream,
			"the API settings answered no positive max_response_items, which is what says whether a short page is the end of a list")
	}
	return body.MaxResponseItems, nil
}

// treePageSize is the most entries one page of a tree read serves on this
// instance, read as [giteaClient.statedMaximum] reads its fact: both products
// cut a tree page at default_git_trees_per_page whatever per_page asks above
// it (services/repository/files/tree.go GetTreeBySHA), so a walk counts pages
// of that size.
func (c *giteaClient) treePageSize(ctx context.Context, op string) (int, error) {
	if held := c.heldSize(ctx, op, &c.treesPerPage); held > 0 {
		return held, nil
	}
	if err := c.takeResolve(ctx); err != nil {
		return 0, err
	}
	defer c.giveResolve()
	if held, _ := c.lastSize(&c.treesPerPage); held > 0 {
		return held, nil
	}
	body, resp, err := c.readSettings(ctx, op)
	if err != nil {
		return 0, err
	}
	if body.DefaultGitTreesPerPage <= 0 {
		return 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream,
			"the API settings answered no positive default_git_trees_per_page, which is the size every tree page is cut at")
	}
	return body.DefaultGitTreesPerPage, nil
}

// readSettings reads the settings route and holds each positive page size it
// states. Its caller holds the resolution owner.
func (c *giteaClient) readSettings(ctx context.Context, op string) (giteawire.Settings, *transport.Response, error) {
	var body giteawire.Settings
	resp, err := c.core.Do(ctx, declare(c.core, "GET /settings/api", &transport.Request{
		Op: op, Method: http.MethodGet, Path: giteaSettingsPath, Into: &body,
	}))
	c.mu.Lock()
	defer c.mu.Unlock()
	// An answer that failed is asked for again after as long as one that came.
	c.settingsAt = c.clock()
	if err != nil {
		return body, resp, err
	}
	if body.MaxResponseItems > 0 {
		c.maxItems = body.MaxResponseItems
	}
	if body.DefaultGitTreesPerPage > 0 {
		c.treesPerPage = body.DefaultGitTreesPerPage
	}
	return body, resp, nil
}

// pageLimit is the limit one page of a page-numbered list asks for: the smaller of the
// call's page bound and the instance's stated maximum, so a page short of it is the
// end of the list.
func (c *giteaClient) pageLimit(ctx context.Context, op string, bound int) (int, error) {
	most, err := c.statedMaximum(ctx, op)
	if err != nil {
		return 0, err
	}
	return min(bound, most), nil
}

func giteaAsForgeError(err error, out **transport.Failure) bool {
	fe, ok := err.(*transport.Failure)
	if !ok {
		return false
	}
	*out = fe
	return true
}

// grantCaps costs no request and carries no evidence object, and both follow from the
// same fact: this product has no grant endpoint, and the one grant-dependent value
// on this surface, the merge state, rides the pull-request record's own mergeable
// flag, which every read of a pull request already carries. So a credential that can read a pull
// request can read its merge state, and there is nothing separate to probe.
// A probe is answered unknown with no request: the token states no scopes.
func (*giteaClient) grantCaps(_ context.Context, probe grantProbe) (GrantCaps, error) {
	grant := GrantCaps{
		caps: map[GrantCap]verdict{CapReadMergeState: {s: SupportYes}},
	}
	if !probe.set {
		return grant, nil
	}
	return unprobedGrant(grant, &probe, Evidence{
		Source: EvidenceDefault,
		Detail: "this product states no token's scopes or reach, and the probe reads a GitHub fine-grained token only",
	}), nil
}

// A [RepoAffordances] carries no move, so a repository that moved answers
// [CodeRepoRefStale] under [KindMoved] naming its new home.
func (c *giteaClient) repoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error) {
	const op = "RepoAffordances"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return RepoAffordances{}, err
	}
	addr := &giteaAddress{named: repo}
	var record giteawire.Repo
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}", addr, "", nil, &record); err != nil {
		return RepoAffordances{}, err
	}
	if stale := c.moved(ctx, op, addr, &record); stale != nil {
		return RepoAffordances{}, stale
	}
	return c.normalizeAffordances(&record), nil
}
