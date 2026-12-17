package forgeapi_test

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func TestEvidenceSource_String_renders_the_wire_spelling(t *testing.T) {
	for _, test := range []struct {
		source forgeapi.EvidenceSource
		want   string
	}{
		{source: forgeapi.EvidenceUnknown, want: "unknown"},
		{source: forgeapi.EvidenceProbe, want: "probe"},
		{source: forgeapi.EvidenceResponseHeader, want: "response-header"},
		// No capability answers from the document, and the member keeps its
		// wire spelling, which an envelope written before still carries.
		{source: forgeapi.EvidenceSwagger, want: "swagger"},
	} {
		t.Run(test.want, func(t *testing.T) {
			if got := test.source.String(); got != test.want {
				t.Errorf("EvidenceSource(%q).String() = %q, want %q", string(test.source), got, test.want)
			}
		})
	}
}

func TestProduct_String_renders_each_product(t *testing.T) {
	for product, want := range map[forgeapi.Product]string{
		forgeapi.ProductUnknown:   "unknown",
		forgeapi.ProductGitHubCom: "github.com",
		forgeapi.ProductGHES:      "ghes",
		forgeapi.ProductGitLab:    "gitlab",
		forgeapi.ProductGitea:     "gitea",
		forgeapi.ProductForgejo:   "forgejo",
		forgeapi.Product(99):      "unknown",
	} {
		if got := product.String(); got != want {
			t.Errorf("Product(%d).String() = %q, want %q", int(product), got, want)
		}
	}
}

func TestRerunScope_String_renders_each_member(t *testing.T) {
	for scope, want := range map[forgeapi.RerunScope]string{
		forgeapi.RerunScopeUnknown:    "unknown",
		forgeapi.RerunScopeFailedJobs: "failed_jobs",
		forgeapi.RerunScopeWholeRun:   "whole_run",
		forgeapi.RerunScope(9):        "unknown",
	} {
		if got := scope.String(); got != want {
			t.Errorf("RerunScope(%d).String() = %q, want %q", int(scope), got, want)
		}
	}
}

// verdictOf is a support answer's first result, for an assertion on it alone.
func verdictOf[T any](v T, _ forgeapi.Evidence) T { return v }

// evidenceOf is a support answer's second result.
func evidenceOf[T any](_ T, ev forgeapi.Evidence) forgeapi.Evidence { return ev }
