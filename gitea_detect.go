package forgeapi

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The evidence order on this family runs version body, then swagger, then the
// default. Neither product sends a version response header, measured on both, so
// the cheapest evidence here is the version BODY, whose Gitea substring separates
// the two products; the header order above it matters only if a future release
// restores one.
const (
	// giteaRerunFailedJobs is the swagger path fragment of the re-run of a run's failed
	// jobs, which Gitea declares and Forgejo does not.
	giteaRerunFailedJobs = "rerun-failed-jobs"

	// giteaForgejoWholeRun is Forgejo's re-run of a whole finished run, RerunActionRun,
	// declared from 17. It is matched exactly: Gitea declares a whole-run route
	// too, under {run}, beside its failed-jobs one, and that one is never taken.
	giteaForgejoWholeRun = "/repos/{owner}/{repo}/actions/runs/{run_id}/" + giteaWholeRun
	giteaWholeRun        = "rerun"
	// giteaLockPath is the issue lock route as both products' documents
	// spell it.
	giteaLockPath = "/repos/{owner}/{repo}/issues/{index}/lock"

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

// giteaSwaggerDoc is the instance's swagger document as the driver holds it.
type giteaSwaggerDoc struct {
	giteawire.SwaggerDoc
	// rerunPath is the first declared path, sorted, of the failed-jobs re-run
	// route, quoted by the answer the document came on; empty where none is.
	rerunPath string
	// absent is an instance answering 404 for the document, which declares
	// nothing and leaves the lock and the re-run to the version.
	absent bool
}

// connectionCaps is [Open]'s detection read on this family, held with the
// client, which [Client.Caps] reads.
//
// A read that fails after the version body's own marker, or a version header, has
// named the product answers that product alone beside the failure, with no capability
// state: the product is identified, so the failure is that product's rather than this
// family's absence, which nothing on the failure itself says. Every other failure
// answers the zero value.
func (c *giteaClient) connectionCaps(ctx context.Context) (ConnectionCaps, error) {
	const op = "Open"
	ctx = call(ctx, c.core, op, op)
	// resolveMaximum's caller holds the resolution owner.
	if err := c.takeResolve(ctx); err != nil {
		return ConnectionCaps{}, err
	}
	defer c.giveResolve()
	if err := c.resolveVersion(ctx); err != nil {
		return ConnectionCaps{}, err
	}
	swagger, err := c.resolveSwagger(ctx, op)
	if err != nil {
		return c.identified(), err
	}
	// The family is established before any capability state is cached, because
	// every route, enumeration table and error mapping below this point is per
	// family: a server this one cannot identify must not be served as if it had
	// been.
	if err := c.establishFamily(ctx, swagger); err != nil {
		return ConnectionCaps{}, err
	}
	// The instance's stated maximum page size is the last of setup's reads, and setup
	// does not fail on its answer: only a page-numbered list needs the fact, and a list
	// on a connection holding none reads it again before its first page, so a refusal
	// or a malformed answer here leaves the connection holding nothing. The caller's
	// context ending in it still ends setup with its sentinel.
	_, _ = c.resolveMaximum(ctx, op)
	if err := ctx.Err(); err != nil {
		return c.identified(), err
	}
	version, _ := c.versions.held()
	c.mu.Lock()
	caps := giteaCaps(c.product, version, swagger)
	c.caps = &caps
	c.mu.Unlock()
	return caps, nil
}

// heldCaps answers with no request: the detection read's answer where Open's walk
// read it, else the product the witness named, with the lock and the re-run from
// the API document, or from the version where the instance serves none, and
// unknown while the connection has read neither answer.
func (c *giteaClient) heldCaps() ConnectionCaps {
	if caps := c.cachedCaps(); caps != nil {
		return *caps
	}
	version, _ := c.versions.held()
	c.mu.Lock()
	product, doc := c.product, c.swagger
	c.mu.Unlock()
	caps := giteaCaps(product, version, doc)
	if doc == nil {
		unread := Evidence{Source: EvidenceDefault, Detail: "the connection has not read the instance's API document"}
		caps.rerunEv = unread
		caps.hold(CapRerunChecks, SupportUnknown, unread)
		caps.hold(CapLockIssues, SupportUnknown, unread)
	}
	return caps
}

// giteaCaps is this family's connection scope for product at version around
// what the API document doc declares, nil where no readable one is held.
func giteaCaps(product Product, version string, doc *giteaSwaggerDoc) ConnectionCaps {
	rerun, ev, verb := giteaRerunCapability(product, version, doc)
	caps := ConnectionCaps{
		Family:     FamilyGitea,
		Product:    product,
		rerunScope: giteaRerunScope(verb),
		rerunEv:    ev,
	}
	caps.hold(CapRerunChecks, rerun, ev)
	lock, lockEv := giteaLockCapability(product, version, doc)
	caps.hold(CapLockIssues, lock, lockEv)
	row := spec.Gitea
	if product == ProductForgejo {
		row = spec.Forgejo
	}
	withPacing(&caps, row, "")
	return caps
}

// giteaRerunCapability is the verdict, the evidence behind it and the last path segment
// of the re-run route the document declares, empty where it declares none. The
// failed-jobs route wins wherever it is declared, because it re-runs only what
// failed. Where the instance answers 404 for the document, an administrator's
// switch on a working instance, the verdict is product's at version: Gitea serves
// both routes from the same release and takes failed-jobs, Forgejo serves the
// whole-run one alone. It is unknown where no readable document is held.
func giteaRerunCapability(product Product, version string, doc *giteaSwaggerDoc) (Support, Evidence, string) {
	switch {
	case doc == nil:
		return SupportUnknown, giteaUnreadDocument, ""
	case doc.absent:
		floor, verb := spec.FloorGiteaRerun, giteaRerunFailedJobs
		if product == ProductForgejo {
			floor, verb = spec.FloorForgejoRerun, giteaWholeRun
		}
		s, ev := giteaServedFrom(version, floor)
		if s != SupportYes {
			verb = ""
		}
		return s, ev, verb
	}
	if doc.rerunPath != "" {
		return SupportYes, Evidence{
			Source: EvidenceSwagger,
			Detail: "swagger declares " + doc.rerunPath,
		}, giteaRerunFailedJobs
	}
	if _, ok := doc.Paths[giteaForgejoWholeRun]; ok {
		return SupportYes, Evidence{
			Source: EvidenceSwagger,
			Detail: "swagger declares " + giteaForgejoWholeRun,
		}, giteaWholeRun
	}
	return SupportNo, Evidence{
		Source: EvidenceSwagger,
		Detail: "swagger declares neither a " + giteaRerunFailedJobs + " route nor " + giteaForgejoWholeRun,
	}, ""
}

// giteaLockCapability is the verdict on the issue lock and the evidence
// behind it: the document's route where one was read, product's at version
// where the instance answered 404 for it, and unknown where it holds no
// readable document.
func giteaLockCapability(product Product, version string, doc *giteaSwaggerDoc) (Support, Evidence) {
	switch {
	case doc == nil:
		return SupportUnknown, giteaUnreadDocument
	case doc.absent:
		floor := spec.FloorGiteaLock
		if product == ProductForgejo {
			floor = spec.FloorForgejoLock
		}
		return giteaServedFrom(version, floor)
	}
	if _, ok := doc.Paths[giteaLockPath]; ok {
		return SupportYes, Evidence{Source: EvidenceSwagger, Detail: "swagger declares " + giteaLockPath}
	}
	return SupportNo, Evidence{Source: EvidenceSwagger, Detail: "swagger declares no " + giteaLockPath}
}

// fallbackVersion is the version a write's verdict on doc reads: where the
// instance answered 404 for its document, the version holder's, read again
// once its window has passed, a failed read keeping the version held before
// it; "" where the holder holds a refusal or a failure and no version, and
// where a document is served, which wins over any version.
func (c *giteaClient) fallbackVersion(ctx context.Context, doc *giteaSwaggerDoc) (context.Context, string, error) {
	if doc == nil || !doc.absent {
		return ctx, "", nil
	}
	ctx, version, err := c.versions.need(ctx)
	if err == nil {
		return ctx, version, nil
	}
	if _, state := c.versions.held(); ctx.Err() == nil && (state == VersionRefused || state == VersionFailed) {
		return ctx, "", nil
	}
	return ctx, "", err
}

// giteaUnreadDocument is the evidence where the connection holds no
// readable document: none read yet, or an answer that did not decode.
var giteaUnreadDocument = Evidence{Source: EvidenceSwagger, Detail: "no readable swagger document on this instance"}

// giteaServedFrom is a route's verdict on an instance serving no document,
// from floor, the release that first serves it; unknown where the connection
// holds no version, or a development build of floor itself.
func giteaServedFrom(version, floor string) (Support, Evidence) {
	const absent = "no swagger document on this instance; served from "
	switch {
	case version == "":
		return SupportUnknown, Evidence{Source: EvidenceSwagger, Detail: "no swagger document on this instance, and no version read"}
	case giteaDevBuildOf(version, floor):
		return SupportUnknown, Evidence{Source: EvidenceVersion, Detail: absent + floor + ", and a development build of it can predate the route"}
	case spec.VersionAtLeast(version, floor):
		return SupportYes, Evidence{Source: EvidenceVersion, Detail: absent + floor}
	}
	return SupportNo, Evidence{Source: EvidenceVersion, Detail: absent + floor, Floor: floor}
}

// giteaDevBuildOf reports whether version is a development build cut toward
// floor's own release, as 17.0.0-dev-753-6bcc6da0+gitea-1.22.0 and
// 1.24.0+dev-12-g1f3981a301 are: the numbers meet the floor, the route may not.
func giteaDevBuildOf(version, floor string) bool {
	release := floor + strings.Repeat(".0", giteaReleaseComponents-1-strings.Count(floor, "."))
	rest, ok := strings.CutPrefix(version, release)
	return ok && (strings.HasPrefix(rest, "-dev") || strings.HasPrefix(rest, "+dev"))
}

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

func (c *giteaClient) cachedCaps() *ConnectionCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// resolveVersion reads the version body once per connection and holds it with the
// client. It is what identifies the product, so every capability that turns on
// which of the two answered reads it rather than repeating the request.
//
// What it accepts is the FORM both products report, three dot-separated numeric
// components and whatever each appends to them, because a bare string is no witness
// at all: any service answering this route with a version key would otherwise be
// served as this family, and the routes, tables and mappings selected from here on
// are one family's. It also records the version header, which neither product sends
// today and either could restore, and whether the Gitea marker inside the body names
// the other product.
func (c *giteaClient) resolveVersion(ctx context.Context) error {
	const op = "Open"
	c.mu.Lock()
	known := c.version != ""
	c.mu.Unlock()
	if known {
		return nil
	}
	var body giteawire.Version
	resp, err := c.core.Do(ctx, declare(c.core, "GET /version", &transport.Request{
		Op: op, Method: http.MethodGet, Path: "/version", Into: &body,
	}))
	if err != nil {
		return err
	}
	answer := giteaVersionAnswer(resp, body.Version)
	version := answer.raw
	if version == "" {
		return c.undetected(ctx, op, resp,
			"the version body carries no release this family's products report")
	}
	c.versions.detected(ctx, op, answer, nil)
	c.mu.Lock()
	c.version = version
	c.forgejo = strings.Contains(version, giteawire.ForgejoMarker)
	c.namedBy = giteaNamingHeader(resp.Header)
	c.versionAnswer = resp
	c.mu.Unlock()
	return nil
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

// establishFamily is the second witness, taken after the version body's form is the
// first: the Gitea marker inside the body, which names the product that is not Gitea;
// a version header, which neither product sends today and either could restore; or
// the API document's own TITLE, which names the product on both.
//
// Each of the three names a product, and that is what makes it a witness. A release
// number does not, because any service can answer one, and neither does a document
// any service can serve: two observations of which neither identifies anybody are
// still no identification, so the document counts only where its title says whose it
// is. A connection with none of the three is REFUSED rather than served.
//
// Accepted cost, stated because it is a real loss: a Gitea-family instance whose API
// document is switched off, or whose document titles itself something else, carries
// no product mark on these two reads and is reported undetected rather than taken on
// the version string alone.
func (c *giteaClient) establishFamily(ctx context.Context, doc *giteaSwaggerDoc) error {
	c.mu.Lock()
	forgejo, namedBy, answer := c.forgejo, c.namedBy, c.versionAnswer
	c.mu.Unlock()
	product := giteaWitnessedProduct(namedBy, forgejo, doc)
	if product == ProductUnknown {
		return c.undetected(ctx, "Open", answer,
			"no second witness of this family on the instance: the version body carries neither product's own marker, no version header names one, and no API document of this family's own names the product")
	}
	c.mu.Lock()
	c.product = product
	c.mu.Unlock()
	return nil
}

// witness holds a pinned connection to this family before any business read:
// the version body, then, only where neither it nor a version header names
// the product, the API document. A version route answering no release or
// nothing, a document naming neither product or absent, and a product other
// than want (where want is not [ProductUnknown]) answer [CodeFamilyMismatch];
// every other failure is answered unchanged.
func (c *giteaClient) witness(ctx context.Context, want Product) error {
	const op = "Open"
	ctx = call(ctx, c.core, op, op)
	if err := c.resolveVersion(ctx); err != nil {
		var fe *transport.Failure
		if giteaAsForgeError(err, &fe) && !fe.Source && (fe.Code == CodeFamilyUndetected || fe.Kind == codes.KindNotFound) {
			return c.core.FailOn(ctx, op, transport.REST(http.MethodGet), fe, CodeFamilyMismatch, codes.KindUnsupported,
				"the instance's version route answered no release of Gitea or Forgejo, which the connection's family names")
		}
		return err
	}
	c.mu.Lock()
	forgejo, namedBy, answer := c.forgejo, c.namedBy, c.versionAnswer
	c.mu.Unlock()
	var doc *giteaSwaggerDoc
	if !forgejo && namedBy == "" {
		var err error
		if doc, err = c.resolveSwagger(ctx, op); err != nil {
			return err
		}
	}
	product := giteaWitnessedProduct(namedBy, forgejo, doc)
	switch {
	case product == ProductUnknown:
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeFamilyMismatch, codes.KindUnsupported,
			"neither the version body nor an API document names Gitea or Forgejo, which the connection's family names")
	case want != ProductUnknown && product != want:
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeFamilyMismatch, codes.KindUnsupported,
			"the instance names another product than the known instance's")
	}
	c.mu.Lock()
	c.product = product
	c.mu.Unlock()
	return nil
}

// giteaWitnessedProduct is the product the first witness names, in the evidence order: a
// version header, then the version body's marker, then the API document's title. An
// absent document names nobody, and so does one titled for something else.
func giteaWitnessedProduct(namedBy string, marker bool, doc *giteaSwaggerDoc) Product {
	switch {
	case namedBy == giteaHeaderForgejoVersion, namedBy == "" && marker:
		return ProductForgejo
	case namedBy == giteaHeaderGiteaVersion:
		return ProductGitea
	case doc == nil:
		return ProductUnknown
	case strings.Contains(doc.Info.Title, giteaTitleForgejo):
		return ProductForgejo
	case strings.Contains(doc.Info.Title, giteaTitleGitea):
		return ProductGitea
	}
	return ProductUnknown
}

// undetected is the refusal a connection whose family cannot be established answers.
// It carries the real status of answer, because the request WAS made and identified no
// family, which is what separates this code from the refusals reached before anything
// was sent.
func (c *giteaClient) undetected(ctx context.Context, op string, answer *transport.Response, message string) *transport.Failure {
	return c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeFamilyUndetected, codes.KindUnknown, message)
}

// identified is the product a read before a failure has already named, nothing else:
// the version body's Gitea marker and a version header each name one whatever the API
// document says. It is what separates a capability read that failed on an identified
// product from this family's absence, which a detection factory
// (Open) cannot read off the failure itself. A connection whose only
// possible witness was the document carries no product here, since nothing named one.
func (c *giteaClient) identified() ConnectionCaps {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ConnectionCaps{Product: giteaWitnessedProduct(c.namedBy, c.forgejo, nil)}
}

// document is the instance's API document for op: an absent one where it
// answered 404, nil where its answer did not decode. It is read under the
// connection's one resolution owner so two first callers send one read.
func (c *giteaClient) document(ctx context.Context, op string) (*giteaSwaggerDoc, error) {
	if doc := c.heldSwagger(); doc != nil {
		return doc, nil
	}
	if err := c.takeResolve(ctx); err != nil {
		return nil, err
	}
	defer c.giveResolve()
	return c.resolveSwagger(ctx, op)
}

// heldSwagger is the document the connection holds, nil where it holds none.
func (c *giteaClient) heldSwagger() *giteaSwaggerDoc {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.swagger
}

// resolveSwagger fetches the document once per connection and holds it, never
// per call and never per repository: a repeated read of a document this size
// would dominate every other figure in the budget. A 404 is held as an absent
// document; an answer that does not decode is no error, answers nil and holds
// nothing, since a served document is not an absent one.
func (c *giteaClient) resolveSwagger(ctx context.Context, op string) (*giteaSwaggerDoc, error) {
	if doc := c.heldSwagger(); doc != nil {
		return doc, nil
	}
	target := strings.TrimSuffix(c.core.WebBase().String(), "/") + "/swagger.v1.json"
	req := declare(c.core, "GET /swagger.v1.json", &transport.Request{
		Op: op, Method: http.MethodGet, AbsoluteURL: target,
		MaxBytes: giteaMaxSwaggerBytes,
	})
	resp, err := c.core.Do(ctx, req)
	if err != nil {
		var fe *transport.Failure
		if ok := giteaAsForgeError(err, &fe); ok && fe.Kind == codes.KindNotFound {
			return c.holdSwagger(&giteaSwaggerDoc{absent: true}), nil
		}
		return nil, err
	}
	var doc giteaSwaggerDoc
	if err := transport.Decode(&req.Row, resp.Body, &doc.SwaggerDoc); err != nil {
		return nil, nil
	}
	for _, path := range slices.Sorted(maps.Keys(doc.Paths)) {
		if strings.HasSuffix(path, "/"+giteaRerunFailedJobs) {
			doc.rerunPath = resp.Quote(path).String()
			break
		}
	}
	return c.holdSwagger(&doc), nil
}

func (c *giteaClient) holdSwagger(doc *giteaSwaggerDoc) *giteaSwaggerDoc {
	c.mu.Lock()
	c.swagger = doc
	c.mu.Unlock()
	return doc
}

// giteaMaxSwaggerBytes bounds the one document that is legitimately large: the two
// products' documents measure near a megabyte, so a bound below that would refuse
// a working instance.
const giteaMaxSwaggerBytes = 4 << 20

// giteaSettingsPath is the route both products state their API settings on, the most
// rows one page of a list serves among them.
const giteaSettingsPath = "/settings/api"

// statedMaximum is the most rows one page of a list serves on this instance, read
// once per connection and held with the client.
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
	if held := c.heldMaximum(); held > 0 {
		return held, nil
	}
	if err := c.takeResolve(ctx); err != nil {
		return 0, err
	}
	defer c.giveResolve()
	return c.resolveMaximum(ctx, op)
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

func (c *giteaClient) heldMaximum() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxItems
}

// resolveMaximum reads the settings route where the connection holds no maximum. Its
// caller holds the resolution owner. An answer carrying no positive maximum is
// refused as malformed, because it states nothing a page can be measured against.
func (c *giteaClient) resolveMaximum(ctx context.Context, op string) (int, error) {
	if held := c.heldMaximum(); held > 0 {
		return held, nil
	}
	var body giteawire.Settings
	resp, err := c.core.Do(ctx, declare(c.core, "GET /settings/api", &transport.Request{
		Op: op, Method: http.MethodGet, Path: giteaSettingsPath, Into: &body,
	}))
	if err != nil {
		return 0, err
	}
	if body.MaxResponseItems <= 0 {
		return 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream,
			"the API settings answered no positive max_response_items, which is what says whether a short page is the end of a list")
	}
	c.mu.Lock()
	c.maxItems = body.MaxResponseItems
	c.mu.Unlock()
	return body.MaxResponseItems, nil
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
