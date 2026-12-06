package spec

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/limits"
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
}

// TestEveryVariantNamesAKnownPool holds the pool mapping total (6497): every
// operation a product sends has variants, each naming one of the product's
// pool constants, the Gitea family's the whole service; an operation with one
// variant names it by itself, one with several names each "<op>:<alternative>"
// with a selector; and every product sending the operation maps the same
// variants.
func TestEveryVariantNamesAKnownPool(t *testing.T) {
	products := map[Product]limits.Product{GitHub: limits.ProductGitHub, GitLab: limits.ProductGitLab, Gitea: limits.ProductGitea, Forgejo: limits.ProductGitea}
	names := map[string][]string{}
	for _, e := range Table {
		op := strings.TrimPrefix(e.Method, "Client.")
		if e.Requests.Max > 0 && len(e.Variants) == 0 {
			t.Errorf("%s on %s sends requests and maps no variant", e.Method, e.Product)
		}
		var got []string
		for _, v := range e.Variants {
			got = append(got, v.Name)
			if !limits.Known(products[e.Product], v.Pool) {
				t.Errorf("%s on %s: variant %q names pool %q, no pool constant of the product", e.Method, e.Product, v.Name, v.Pool)
			}
			if (e.Product == Gitea || e.Product == Forgejo) && v.Pool != PoolService {
				t.Errorf("%s on %s: variant %q names %q, want %q", e.Method, e.Product, v.Name, v.Pool, PoolService)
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
		if prior, ok := names[e.Method]; ok && !slices.Equal(prior, got) {
			t.Errorf("%s on %s maps variants %v, another product %v", e.Method, e.Product, got, prior)
		}
		names[e.Method] = got
	}
	if PoolService != limits.PoolService {
		t.Errorf("PoolService = %q, limits.PoolService %q", PoolService, limits.PoolService)
	}
}

// TestAPoolIsAnsweredOnlyForAVariant holds PoolOf to variants: a bare name an
// operation's inputs choose under and a name that is no operation answer no
// pool.
func TestAPoolIsAnsweredOnlyForAVariant(t *testing.T) {
	if pool, ok := PoolOf(GitHub, "ListRepos:owner"); !ok || pool != PoolGraphQL {
		t.Errorf("PoolOf(GitHub, ListRepos:owner) = (%q, %t), want (%q, true)", pool, ok, PoolGraphQL)
	}
	for _, v := range []string{"ListRepos", "BudgetState", "NoSuchOperation", ""} {
		if pool, ok := PoolOf(GitHub, v); ok || pool != "" {
			t.Errorf("PoolOf(GitHub, %q) = (%q, %t), want no pool", v, pool, ok)
		}
	}
}
