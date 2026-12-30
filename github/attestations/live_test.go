package attestations_test

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/attestations"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitHub variables, the conformance suite's. Unset, the case
// skips, so the default run is offline.
const (
	liveURLVar   = "FORGEAPI_LIVE_GITHUB_URL"
	liveTokenVar = "FORGEAPI_LIVE_GITHUB_TOKEN"
)

// liveDigest is a release file of cli/cli its own workflow signed on 16
// December 2026.
const liveDigest = "09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e"

// TestLiveAttestations reads the statements about one signed file, whole and
// by type, and none about a file GitHub never saw. It only reads.
func TestLiveAttestations(t *testing.T) {
	base, tok := os.Getenv(liveURLVar), os.Getenv(liveTokenVar)
	if base == "" || tok == "" {
		t.Skipf("%s or %s is unset, so no live instance is named", liveURLVar, liveTokenVar)
	}
	conn := forgeapi.Connection{WebBaseURL: base, Family: forgeapi.FamilyGitHub}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(tok))
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)

	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "cli/cli", DisplayPath: "cli/cli"}
	var file [32]byte
	if _, err := hex.Decode(file[:], []byte(liveDigest)); err != nil {
		t.Fatal(err)
	}
	for _, predicate := range []string{"", attestations.PredicateProvenance} {
		page, err := attestations.List(t.Context(), c, repo, file, predicate)
		if err != nil || len(page.Items) == 0 {
			t.Fatalf("List(%q) = (%d items, %v), want at least one", predicate, len(page.Items), err)
		}
		for i := range page.Items {
			var bundle struct {
				DSSE struct {
					Payload string `json:"payload"`
				} `json:"dsseEnvelope"`
			}
			if err := json.Unmarshal(page.Items[i].Bundle, &bundle); err != nil {
				t.Fatalf("bundle %d: %v", i, err)
			}
			if said, err := base64.StdEncoding.DecodeString(bundle.DSSE.Payload); err != nil || !strings.Contains(string(said), liveDigest) {
				t.Errorf("bundle %d of %q (%v) does not name the file", i, predicate, err)
			}
		}
	}
	if page, err := attestations.List(t.Context(), c, repo, [32]byte{1}, ""); err != nil || len(page.Items) != 0 {
		t.Errorf("List of an unknown file = (%d items, %v), want an empty page", len(page.Items), err)
	}
	// golang/go publishes no attestation, which GitHub answers 404.
	never := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "golang/go", DisplayPath: "golang/go"}
	if page, err := attestations.List(t.Context(), c, never, file, ""); err != nil || len(page.Items) != 0 {
		t.Errorf("List in a repository with none = (%d items, %v), want an empty page", len(page.Items), err)
	}
}
