package forgeapi_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// admitted is every module this library's dependency set may contain: the six the
// transport is assembled from, the secret type every secret is held in, the sealer
// the credential store keeps its secrets under, and the transitive closure those
// bring with them.
//
// It is an ALLOWLIST with a reason per row, so a new module fails by name: a
// dependency type on the exported surface ties this library's next major to that
// module's, and no release tool reports it. Only [surfaceTypes] modules may appear there.
var admitted = map[string]string{
	"github.com/cplieger/forgeapi/v3":      "the main module",
	"github.com/cplieger/go/httpclient/v2": "retry, jittered backoff, retry-after parsing, transient classification, the retrying round tripper, the client constructor, the bounded body read, the drain and secret redaction",
	"github.com/cplieger/go/httpcache":     "the read cache: the held answers, their revalidation and the guard that keeps an observed request out of them",
	"github.com/cplieger/go/ssrf/v2":       "the base transport: address policy, dialer control, per-phase attempt bounds and the port allowlist",
	"github.com/cplieger/go/jsonx/v2":      "bounding what an untrusted response costs to decode",
	"github.com/cplieger/go/textsafe":      "sanitizing and bounding untrusted upstream text at the emit site",
	"github.com/cplieger/go/urlform":       "one refusal at entry, a pasted instance URL whose browser reading differs from net/url's, and the ASCII-only host gate and case fold an identifier from outside is compared under",
	"github.com/cplieger/go/masked":        "the secret type every connection and credential secret is kept in",
	"github.com/cplieger/go/sealed/v2":     "the credential store's secrets sealed at rest under the app's own key",
	"github.com/cplieger/go/filesafe":      "a requirement of sealed, and the credential store's private directory, atomic replace and writer lease",
	"github.com/cplieger/go/slogx":         "a requirement of sealed, linked into the credential store's builds through it",
	"github.com/cplieger/go/proxyrule":     "a requirement of httpclient, which checks a proxy URL and tells the statuses worth a retry with it, linked into every build through it",
	"pgregory.net/rapid":                   "a property-based testing dependency of the modules above, in the module graph and in no build of this library",
	"golang.org/x/net":                     "httpclient's proxy-function parser (http/httpproxy) and the IDNA mapping it reads hosts with, linked into every build through httpclient",
	"golang.org/x/text":                    "the Unicode tables golang.org/x/net's IDNA mapping reads, linked into every build through it",
	"golang.org/x/crypto":                  "a requirement of golang.org/x/net, in the module graph and in no build of this library",
	"golang.org/x/sys":                     "a requirement of golang.org/x/net, in the module graph and in no build of this library",
	"golang.org/x/term":                    "a requirement of golang.org/x/net, in the module graph and in no build of this library",
	"golang.org/x/mod":                     "a requirement of golang.org/x/text, in the module graph and in no build of this library",
	"golang.org/x/sync":                    "a requirement of golang.org/x/text, in the module graph and in no build of this library",
	"golang.org/x/tools":                   "a requirement of golang.org/x/text, in the module graph and in no build of this library",
}

// surfaceTypes are the dependencies a consumer-facing package may name, each with
// why its type belongs on this library's surface: its major is adopted on purpose,
// because translating it at the boundary would defeat what it is for.
var surfaceTypes = map[string]string{
	"github.com/cplieger/go/masked":    "a secret crosses this surface still masked in both directions, a connection's key, proxy password and header values in and a credential out, so neither side reveals it to hand it over",
	"github.com/cplieger/go/sealed/v2": "the credential store seals with the app's own key, handed over as its Sealer, and joins the app's key rotation through sealed's re-seal hook, so translating either would hand the key or the hook's contract through a copy",
}

// TestDependencySetIsTheAdmittedOne holds the module graph to the allowlist above,
// in both directions: a module in the graph and not on the list fails, and a module
// on the list and not in the graph fails too, because a row for a dependency
// nothing links is a claim about this library nobody checks.
func TestDependencySetIsTheAdmittedOne(t *testing.T) {
	graph := moduleGraph(t)
	for _, module := range graph {
		if _, ok := admitted[module]; !ok {
			t.Errorf("the module graph carries %q, which this library admits no reason for; every dependency is named in the transport's own table and nothing else may enter", module)
		}
	}
	for module, reason := range admitted {
		if !slices.Contains(graph, module) {
			t.Errorf("this library admits %q for %q and the module graph does not carry it, so the row states a dependency nothing links", module, reason)
		}
	}
}

// TestNoDependencyIsLinkedOutsideTheTransport walks the direct imports of every
// consumer-facing package over every module path, golang.org/x included, and admits
// only stdlib, this module's own packages (internal/ is where a dependency is named)
// and the [surfaceTypes] modules; a surfaceTypes row no package imports fails as stale.
// The packages are DERIVED rather than listed, so one added later is covered the day
// it lands, with no row for its author to remember.
func TestNoDependencyIsLinkedOutsideTheTransport(t *testing.T) {
	named := map[string]bool{}
	for _, pkg := range consumerFacingPackages(t) {
		for _, dep := range directImports(t, pkg) {
			if _, ok := surfaceTypes[dep]; ok {
				named[dep] = true
				continue
			}
			if stdlib(dep) || ownPackage(dep) {
				continue
			}
			t.Errorf("package %s imports %q; the transport core under internal/ is what holds every dependency type, so a consumer-facing package importing one puts that dependency's next major on this library's surface", pkg, dep)
		}
	}
	for module, reason := range surfaceTypes {
		if !named[module] {
			t.Errorf("this library lets %q reach its surface for %q and no consumer-facing package imports it, so the row states a carve-out nothing uses", module, reason)
		}
	}
}

// TestTheBaseImportsNoExtension holds the import boundary in one direction: no
// package outside an extension, nor its tests, imports one. A base that did
// would not build without the extension, and the slice ships without them all.
// The extensions are the packages the spec table's entries name, so one added
// later is covered by its first row.
func TestTheBaseImportsNoExtension(t *testing.T) {
	const module = "github.com/cplieger/forgeapi/v3/"
	extensions := map[string]bool{}
	for i := range spec.Table {
		if pkg := spec.Table[i].Package; pkg != "" {
			extensions[module+pkg] = true
		}
	}
	if len(extensions) == 0 {
		t.Fatal("Setup: spec.Table names no extension package, so this rule would hold nothing")
	}
	for _, line := range run(t, "go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{len .GoFiles}}{{"\t"}}{{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}`, "./...") {
		pkg, rest, _ := strings.Cut(line, "\t")
		files, imports, _ := strings.Cut(rest, "\t")
		// A package of tests alone is compiled by no build of the module, so
		// it may hold an extension beside the base.
		if extensions[pkg] || files == "0" {
			continue
		}
		for dep := range strings.FieldsSeq(imports) {
			if extensions[dep] {
				t.Errorf("package %s or its tests import the extension %s, so the base does not build without it", pkg, dep)
			}
		}
	}
}

// stdlib reports whether an import path is a standard-library one, which is the one
// class the placement rule admits anywhere: a module path's first element is a
// domain and so carries a dot, and no standard-library path does.
func stdlib(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

// ownPackage reports whether an import path is this module's own, which includes
// internal/ and is the second class the rule admits: a package of this module is
// not a dependency of it.
func ownPackage(path string) bool {
	const module = "github.com/cplieger/forgeapi/v3"
	return path == module || strings.HasPrefix(path, module+"/")
}

// consumerFacingPackages is every package of this module a consumer can import,
// which is the population the placement rule binds: `go list ./...` less the
// internal/ tree, which is the one place a dependency type may be named.
func consumerFacingPackages(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, pkg := range run(t, "go", "list", "-f", "{{.ImportPath}}", "./...") {
		if !strings.Contains(pkg, "/internal/") {
			out = append(out, pkg)
		}
	}
	if len(out) == 0 {
		t.Fatal("Setup: go list ./... named no consumer-facing package, so this rule would hold nothing")
	}
	return out
}

// moduleGraph is `go list -m all`, which is the graph a consumer resolves.
func moduleGraph(t *testing.T) []string {
	t.Helper()
	out := run(t, "go", "list", "-m", "-f", "{{.Path}}", "all")
	return slices.Sorted(slices.Values(out))
}

// directImports is what one package imports itself, which is where the placement
// rule binds: the transport core imports the dependencies, so a package a consumer
// imports must reach them only THROUGH it.
func directImports(t *testing.T, pkg string) []string {
	t.Helper()
	return run(t, "go", "list", "-f", `{{join .Imports "\n"}}`, pkg)
}

func run(t *testing.T, name string, args ...string) []string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("Setup: %s %v: %v", name, args, err)
	}
	var lines []string
	for line := range strings.Lines(string(out)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}
