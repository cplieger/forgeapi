package spec

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/limits"
)

func TestEveryProductStatesItsConditionalReads(t *testing.T) {
	for _, product := range Products {
		var rows []Revalidation
		for _, r := range Revalidations {
			if r.Product == product {
				rows = append(rows, r)
			}
		}
		if len(rows) != 1 {
			t.Errorf("Revalidations holds %d row(s) for %s, want 1", len(rows), product)
			continue
		}
		r := rows[0]
		if r.Validators == "" || r.Documents == "" || r.Says == "" || r.NotModifiedPrice < 0 || r.NotModifiedPrice > 1 {
			t.Errorf("the %s row = %+v, want every fact stated and a price of 0 or 1", product, r)
		}
	}
}

func TestEveryProductStatesEachRateLimitFigure(t *testing.T) {
	for _, product := range Products {
		for _, field := range FigureFields {
			var rows []Figure
			for _, f := range Figures {
				if f.Product == product && f.Field == field {
					rows = append(rows, f)
				}
			}
			if len(rows) != 1 {
				t.Errorf("Figures holds %d %s row(s) for %s, want 1", len(rows), field, product)
				continue
			}
			f := rows[0]
			if f.Says == "" || (f.Header != "" && f.Value == "") || (f.Header == "" && f.Value != "" && field != "Pool") || (f.Param != "" && f.Header == "") {
				t.Errorf("the %s %s row = %+v, want Says stated, a Value exactly where a Header is or a headerless Pool row names its reading, and a Param only on a Header", product, field, f)
			}
			if (f.Relative && field != "Reset") || (f.Message != "" && field != "Secondary") {
				t.Errorf("the %s %s row = %+v, want Relative only on Reset and Message only on Secondary", product, field, f)
			}
		}
	}
	for _, f := range Figures {
		if !slices.Contains(FigureFields[:], f.Field) {
			t.Errorf("Figures holds a %s row for %q, want one of %v", f.Product, f.Field, FigureFields)
		}
	}
}

// officialSources are the documentation sites and source repositories of the four
// products and of the components their answers come from; a cache fact cites one.
var officialSources = []string{
	"docs.github.com/", "docs.gitlab.com/", "github.com/rack/rack/",
	"docs.gitea.com/", "github.com/go-gitea/gitea/", "forgejo.org/docs/", "codeberg.org/forgejo/forgejo/",
}

var markdownLink = regexp.MustCompile(`\]\((https://[^)\s]+)\)`)

// TestEveryCacheFactCitesAnOfficialSource holds the per-product facts the read cache
// follows to a citation: each conditional-read fact links the product's own
// documentation or source.
func TestEveryCacheFactCitesAnOfficialSource(t *testing.T) {
	check := func(name, fact string) {
		t.Helper()
		links := markdownLink.FindAllStringSubmatch(fact, -1)
		if len(links) == 0 {
			t.Errorf("%s = %q, want it to link an official source", name, fact)
		}
		for _, link := range links {
			u, err := url.Parse(link[1])
			official := err == nil && slices.ContainsFunc(officialSources, func(prefix string) bool {
				return strings.HasPrefix(u.Host+u.Path, prefix)
			})
			if !official {
				t.Errorf("%s links %s, want one of the official sources %v", name, link[1], officialSources)
			}
		}
	}
	for _, r := range Revalidations {
		check(string(r.Product)+" validators", r.Validators)
		check(string(r.Product)+" documents", r.Documents)
		check(string(r.Product)+" not-modified price", r.Says)
	}
	for _, p := range Pacings {
		check(string(p.Product)+" "+p.Instance+" pacing", p.Says)
	}
}

// TestEveryProductStatesItsPacing holds the pacing rows whole: one row per
// product for its instances, github.com's own beside GitHub's, and figures
// exactly on a published row.
func TestEveryProductStatesItsPacing(t *testing.T) {
	for _, product := range Products {
		own := 0
		for _, p := range Pacings {
			if p.Product == product && p.Instance == "" {
				own++
			}
		}
		if own != 1 {
			t.Errorf("Pacings holds %d row(s) for every %s instance, want 1", own, product)
		}
	}
	for _, p := range Pacings {
		figures := len(p.Writes) > 0 || p.CPU > 0 || p.CPUGraphQL > 0 || p.CPUWindow > 0 || p.PointsREST > 0 || p.PointsGraph > 0 || p.Concurrent > 0
		if figures != (p.Standing == Published) {
			t.Errorf("the %s %q row = %+v, want figures exactly on a published row", p.Product, p.Instance, p)
		}
	}
	dotcom := PacingOf(GitHub, "github.com")
	want := Pacing{
		Writes: []Window{{80, time.Minute}, {500, time.Hour}}, CPU: 90 * time.Second, CPUGraphQL: 60 * time.Second,
		CPUWindow: 60 * time.Second, PointsREST: 900, PointsGraph: 2000, Concurrent: 100,
	}
	if dotcom.Standing != Published || !slices.Equal(dotcom.Writes, want.Writes) || dotcom.CPU != want.CPU || dotcom.CPUGraphQL != want.CPUGraphQL ||
		dotcom.CPUWindow != want.CPUWindow || dotcom.PointsREST != want.PointsREST || dotcom.PointsGraph != want.PointsGraph || dotcom.Concurrent != want.Concurrent {
		t.Errorf("PacingOf(GitHub, github.com) = %+v, want GitHub's published figures %+v", dotcom, want)
	}
	if got := PacingOf(GitHub, "ghe.example.com"); got.Standing != AdministratorSet {
		t.Errorf("PacingOf(GitHub, an appliance) = %+v, want %q", got, AdministratorSet)
	}
	if got := PacingOf(GitLab, "github.com"); got.Standing != Unpublished {
		t.Errorf("PacingOf(GitLab, github.com) = %+v, want GitLab's own row", got)
	}
}

// TestEveryVariantNamesAKnownPool holds the pool mapping total: every
// operation a product sends has variants, each starting on a row of the
// entry, and every row names one of the product's pool constants, the Gitea
// family's the whole service; an operation with one
// variant names it by itself, one with several names each "<op>:<alternative>"
// with a selector; and every product sending the operation maps the same
// variants.
func TestEveryVariantNamesAKnownPool(t *testing.T) {
	products := map[Product]limits.Product{GitHub: limits.ProductGitHub, GitLab: limits.ProductGitLab, Gitea: limits.ProductGitea, Forgejo: limits.ProductGitea}
	names := map[string][]string{}
	for _, e := range Table {
		op := strings.TrimPrefix(e.Method, "Client.")
		if e.Package != "" {
			op = e.Method
		}
		if e.Requests.Max > 0 && len(e.Variants) == 0 {
			t.Errorf("%s on %s sends requests and maps no variant", e.Method, e.Product)
		}
		for _, row := range e.Rows {
			if limits.Constant(products[e.Product], row.Pool) == "" {
				t.Errorf("%s on %s: row %q names pool %q, no pool constant of the product", e.Method, e.Product, row.Name, row.Pool)
			}
			if (e.Product == Gitea || e.Product == Forgejo) && row.Pool != PoolService {
				t.Errorf("%s on %s: row %q names %q, want %q", e.Method, e.Product, row.Name, row.Pool, PoolService)
			}
		}
		var got []string
		for _, v := range e.Variants {
			got = append(got, v.Name)
			if _, ok := e.Row(v.Row); !ok {
				t.Errorf("%s on %s: variant %q starts on %q, no row of the entry", e.Method, e.Product, v.Name, v.Row)
			}
			switch {
			case len(e.Variants) == 1 && (v.Name != op || v.Selects != ""):
				t.Errorf("%s on %s: its one variant = %+v, want the operation's own name and no selector", e.Method, e.Product, v)
			case len(e.Variants) > 1 && (!strings.HasPrefix(v.Name, op+":") || v.Selects == ""):
				t.Errorf("%s on %s: variant %+v, want %q and a selector", e.Method, e.Product, v, op+":<alternative>")
			}
		}
		if len(got) == 0 {
			continue
		}
		key := e.Package + " " + e.Method
		if prior, ok := names[key]; ok && !slices.Equal(prior, got) {
			t.Errorf("%s on %s maps variants %v, another product %v", e.Method, e.Product, got, prior)
		}
		names[key] = got
	}
	if PoolService != limits.PoolService {
		t.Errorf("PoolService = %q, limits.PoolService %q", PoolService, limits.PoolService)
	}
}

// TestAStartRowIsAnsweredOnlyForAVariant holds Start to variants: a bare name
// an operation's inputs choose under and a name that is no operation answer no
// row.
func TestAStartRowIsAnsweredOnlyForAVariant(t *testing.T) {
	if _, row, ok := Start(GitHub, "ListRepos:owner"); !ok || row.Pool != poolGraphQL {
		t.Errorf("Start(GitHub, ListRepos:owner) = row on pool %q, %t, want (%q, true)", row.Pool, ok, poolGraphQL)
	}
	for _, v := range []string{"ListRepos", "BudgetState", "NoSuchOperation", ""} {
		if _, row, ok := Start(GitHub, v); ok || row.Pool != "" {
			t.Errorf("Start(GitHub, %q) = row on pool %q, %t, want no row", v, row.Pool, ok)
		}
	}
}

// TestEveryRowStatesItsPrice holds each row to its price columns: an
// estimate of at least 1, exactly 1 on a request or a document off GitHub,
// a document on GitHub exactly where the row is charged to graphql, and
// GitHub's published secondary price for the row's kind of exchange, 5 on a
// write and 1 otherwise, where every other product publishes none.
func TestEveryRowStatesItsPrice(t *testing.T) {
	for e := range entries() {
		for _, row := range e.Rows {
			github := e.Product == GitHub
			if row.Estimate < 1 || ((!github || !row.Document) && row.Estimate != 1) {
				t.Errorf("%s on %s: row %q estimates %d, want at least 1, and 1 on a request", e.Method, e.Product, row.Name, row.Estimate)
			}
			if github && row.Document != (row.Pool == poolGraphQL) {
				t.Errorf("%s on %s: row %q is a document %t on pool %q, want a document exactly on graphql", e.Method, e.Product, row.Name, row.Document, row.Pool)
			}
			want := 0
			switch {
			case github && row.Exchange == ExchangeWrite:
				want = 5
			case github:
				want = 1
			}
			if row.Points != want {
				t.Errorf("%s on %s: %s row %q prices %d secondary points, want %d", e.Method, e.Product, row.Exchange, row.Name, row.Points, want)
			}
		}
	}
}

// TestADriverFindsEachRowByItsOperation holds Physical to the entry of the
// operation on the product: a shared route is each operation's own row, and
// a name no entry declares is none.
func TestADriverFindsEachRowByItsOperation(t *testing.T) {
	for _, op := range []string{"Whoami", "GrantCaps"} {
		if row, ok := Physical(GitHub, op, "GET /user"); !ok || row.Pool != PoolCore || row.Exchange != ExchangeRead {
			t.Errorf("Physical(GitHub, %s, GET /user) = (%+v, %t), want its core read", op, row, ok)
		}
	}
	if row, ok := Physical(GitLab, "ListRepos", "OwnerLookup"); !ok || !row.Document {
		t.Errorf("Physical(GitLab, ListRepos, OwnerLookup) = (%+v, %t), want its document", row, ok)
	}
	for _, c := range []struct{ op, name string }{{"Whoami", "GET /meta"}, {"NoSuchOperation", "GET /user"}, {"Whoami", ""}} {
		if row, ok := Physical(GitHub, c.op, c.name); ok {
			t.Errorf("Physical(GitHub, %s, %q) = %+v, want none", c.op, c.name, row)
		}
	}
}

// TestEveryFieldsRowNamesAnOperation holds Fields to the operations Table
// declares, so a count outlives no operation the module carries.
func TestEveryFieldsRowNamesAnOperation(t *testing.T) {
	for method := range Fields {
		declared := false
		for i := range Table {
			declared = declared || Table[i].Method == method
		}
		if !declared {
			t.Errorf("Fields counts %q, which no Table entry declares", method)
		}
	}
}

// TestTheIdentityWitnessAndGrantReadsFollowNoRedirect holds the reads whose
// answer vouches for the credential, the instance, its API versions or the grant to rows that
// follow no redirect, so that answer comes from the approved endpoint itself,
// and every other read to following one inside its boundary, which a
// rename's redirect needs.
func TestTheIdentityWitnessAndGrantReadsFollowNoRedirect(t *testing.T) {
	vouching := []string{"Client.Whoami", "Open", "Client.GrantCaps"}
	for _, e := range Table {
		for _, row := range e.Rows {
			want := RedirectFollow
			if slices.Contains(vouching, e.Method) || row.Exchange == ExchangeWrite || row.Name == "GET /versions" || row.Name == "GET /personal_access_tokens/self" {
				want = RedirectNone
			}
			if row.Redirect != want {
				t.Errorf("%s on %s: row %q redirect %q, want %q", e.Method, e.Product, row.Name, row.Redirect, want)
			}
		}
	}
}

// TestOnlyTheAnonymousReadsAreServedAnonymously holds the anonymous rows to
// the reads an anonymous connection is served, by product: Open's detection
// read, ResolveOwner where the forge's route answers anonymously (not GitLab's
// namespace route), ReadRepo, whose by-id route authenticates on the Gitea
// family, GitHub's Actions inbound domains from its metadata route, and the
// release and tag reads. Every
// other operation answers an anonymous connection CodeAnonymousRefused before
// any request, and the Gitea family's document probe carries no credential.
func TestOnlyTheAnonymousReadsAreServedAnonymously(t *testing.T) {
	anonymous := map[string][]Product{
		"Open":                   Products[:],
		"Client.ResolveOwner":    {GitHub, Gitea, Forgejo},
		"Client.ReadRepo":        Products[:],
		"owners.ReadByID":        {GitHub},
		"actions.InboundDomains": {GitHub},
		// A public repository's releases and tags answer an anonymous
		// caller: GitLab's lib/api/releases.rb:111 and tags.rb:54
		// allow_public_access, the Gitea family's reqRepoReader groups
		// (routers/api/v1/api.go:1332, :1416 at v1.27.3; :916, :1008 at
		// Forgejo v17.0.3).
		"Client.ListReleases":  Products[:],
		"Client.LatestRelease": Products[:],
		"Client.ReleaseByTag":  Products[:],
		"Client.ListTags":      Products[:],
		// A public repository's commits answer an anonymous caller:
		// GitLab's lib/api/commits.rb allow_public_access, the Gitea
		// family's reqRepoReader group of the git routes.
		"Client.ResolveRef": Products[:],
		// A public repository's git trees and blobs answer an anonymous
		// caller on GitHub, as every REST read of a public repository does;
		// on GitLab, whose repositories API reads code under
		// authorize_read_code! (lib/api/repositories.rb:77), which a public
		// project passes with no credential; and on the Gitea family, whose
		// git trees and raw routes sit in the reqRepoReader groups the
		// commits route does.
		"Client.ReadFile": Products[:],
		"Client.ListDir":  Products[:],
		// The commit list sits beside the single commit read on every
		// family: GitHub's REST read of a public repository, GitLab's
		// commits API under authorize_read_code!, and the Gitea family's
		// reqRepoReader commits group.
		"Client.ListCommits": Products[:],
		// A public repository's attestations answer an anonymous caller, as
		// GitHub did for cli/cli on 28 December 2026.
		"attestations.List": {GitHub},
	}
	for _, e := range Table {
		for _, row := range e.Rows {
			want := CredentialRequired
			switch {
			case row.Name == "GET /swagger.v1.json", e.Method == "apps.ConvertManifest" && e.Product == GitHub:
				want = CredentialNever
			case e.Method == "Client.ReadRepo" && row.Name == "GET /repositories/{id}" && (e.Product == Gitea || e.Product == Forgejo):
			case slices.Contains(anonymous[e.Method], e.Product):
				want = CredentialOptional
			}
			if row.Credential != want {
				t.Errorf("%s on %s: row %q credential %q, want %q", e.Method, e.Product, row.Name, row.Credential, want)
			}
			if row.Credential == CredentialOptional && row.Exchange != ExchangeRead {
				t.Errorf("%s on %s: row %q is served anonymously but is not a read; an anonymous client holds no mutation reserve (transport newGovernor)", e.Method, e.Product, row.Name)
			}
		}
	}
}

// TestAWholeGrantRowNeedsTheCredential holds that every whole-grant row
// is sent only with the credential, whose source's facts the transport reads.
func TestAWholeGrantRowNeedsTheCredential(t *testing.T) {
	for _, e := range Table {
		for _, row := range e.Rows {
			if row.WholeGrant && row.Credential != CredentialRequired {
				t.Errorf("%s on %s: whole-grant row %q credential %q, want %q", e.Method, e.Product, row.Name, row.Credential, CredentialRequired)
			}
		}
	}
}

// TestEachVersionRowIsAnAnonymousRead holds each product's version row to its
// route as a read, served anonymously and following no redirect, found by its
// operation, with a requirement never empty: GitLab's two credential forms,
// the others a sign-in.
func TestEachVersionRowIsAnAnonymousRead(t *testing.T) {
	routes := map[Product]string{GitLab: "GET /metadata", GitHub: "GET /meta", Gitea: "GET /version", Forgejo: "GET /version"}
	needs := map[Product][]string{GitLab: {"read_api", "Metadata: Read"}, GitHub: {NeedSignIn}, Gitea: {NeedSignIn}, Forgejo: {NeedSignIn}}
	for _, p := range Products {
		read, ok := Physical(p, VersionRead, routes[p])
		if !ok {
			t.Fatalf("Physical(%s, %s, %q) = none", p, VersionRead, routes[p])
		}
		if read.Exchange != ExchangeRead || read.Credential != CredentialOptional || read.Redirect != RedirectNone || read.Replay != ReplayRead {
			t.Errorf("%s: version row %+v, want a read, optional credential, no redirect, a read's replay", p, read)
		}
		if !slices.Equal(read.Needs, needs[p]) {
			t.Errorf("%s: version row needs %q, want %q", p, read.Needs, needs[p])
		}
		if _, row, ok := Start(p, VersionRead); !ok || row.Pool != read.Pool {
			t.Errorf("Start(%s, %s) = row on pool %q, %t, want (%q, true)", p, VersionRead, row.Pool, ok, read.Pool)
		}
	}
	for e := range entries() {
		if e.Method == VersionRead {
			continue
		}
		for _, row := range e.Rows {
			if row.Needs != nil && e.Package == "" {
				t.Errorf("%s on %s: row %q needs %q, a column only the version rows and extension rows fill", e.Method, e.Product, row.Name, row.Needs)
			}
		}
	}
}

// TestEveryPerNameFigureNamesItsNoun holds a per-name price to the noun its
// rendering spells, so no figure reads "per " and nothing.
func TestEveryPerNameFigureNamesItsNoun(t *testing.T) {
	for _, e := range Table {
		r := e.Requests
		if (r.PerName != 0 || r.PerNameCeiling != 0) != (r.Named != "") {
			t.Errorf("%s on %s: per-name figures %d and %d with noun %q, want a noun exactly where a figure is set", e.Method, e.Product, r.PerName, r.PerNameCeiling, r.Named)
		}
	}
}

// TestVersionAtLeast holds the floor comparison to version order: numeric
// members compared in order, a missing member zero, a suffix such as
// GitLab's "-ee" ignored.
func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		v, floor string
		want     bool
	}{
		{"3.9", "3.9", true},
		{"3.9.2", "3.9", true},
		{"3.10.0", "3.9", true},
		{"4.0", "3.9", true},
		{"3.8.9", "3.9", false},
		{"3", "3.9", false},
		{"2.99", "3.9", false},
		{"17.11.0-ee", "17.11", true},
		{"17.10.5-ee", "17.11", false},
		{"", "3.9", false},
	} {
		if got := VersionAtLeast(c.v, c.floor); got != c.want {
			t.Errorf("VersionAtLeast(%q, %q) = %v, want %v", c.v, c.floor, got, c.want)
		}
	}
}
