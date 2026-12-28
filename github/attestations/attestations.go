// Package attestations reads the signed statements GitHub holds about a
// file, each a Sigstore bundle: which workflow of which repository built it,
// what is in it, or that its release cannot change any more. Only github.com
// serves them: on any other product, GHES included, every function answers
// [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported] before
// any request.
//
// Nothing here is verified. A bundle proves something only once its
// signature, its certificate and the identity in that certificate were
// checked against the file, which is the caller's to do.
package attestations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The predicate types GitHub names by a word
// (https://docs.github.com/en/rest/repos/attestations#list-attestations).
// [List] takes any other by its own URI.
const (
	// PredicateProvenance is how and where the file was built.
	PredicateProvenance = "provenance"
	// PredicateSBOM is what the file contains.
	PredicateSBOM = "sbom"
	// PredicateRelease is GitHub's own statement about an immutable release
	// holding the file. It does not say who built the file.
	PredicateRelease = "release"
)

// Attestation is one signed statement about a file.
type Attestation struct {
	// Initiator is who asked for the statement as GitHub spells it, "github"
	// for one, empty where GitHub sends none.
	Initiator string
	// Bundle is the Sigstore bundle, a JSON object, byte for byte as GitHub
	// keeps it (https://docs.sigstore.dev/about/bundle/).
	Bundle json.RawMessage
	// RepositoryID is the id of the repository the statement was made in.
	RepositoryID int64
}

// maxBundle bounds one bundle, packed and unpacked. A predicate holds at most
// 16 MiB (https://github.com/actions/attest#usage), which base64 grows by a third.
const maxBundle = 32 << 20

type wireList struct {
	Attestations []wireAttestation `json:"attestations"`
}

type wireAttestation struct {
	Initiator    string          `json:"initiator"`
	BundleURL    string          `json:"bundle_url"`
	Bundle       json.RawMessage `json:"bundle"`
	RepositoryID int64           `json:"repository_id"`
}

// held is whether w's answer carries the bundle itself.
func (w *wireAttestation) held() bool {
	return len(w.Bundle) > 0 && !bytes.Equal(w.Bundle, []byte("null"))
}

// List is one page, at most 100, of the statements GitHub holds in repo about
// the file whose SHA-256 is sum, all of them or, where predicate is not
// empty, those of that type. A file with none answers an empty page. A bundle
// that cannot be read ends the call with its error, so a page never leaves
// one out.
//
// GitHub answers most bundles as an address on its file store. Each costs one
// more request, to that store alone, which is sent without the connection's
// credential and headers and counts against no rate limit. An address on any
// other host is refused [forgeapi.CodeAnswerMismatch] with nothing sent to it,
// and a bundle that is no JSON object [forgeapi.CodeValidation]. The store's
// own refusal is [forgeapi.KindTransient] where it may pass, else
// [forgeapi.KindUpstream]: it never reads as a repository or file unknown to
// GitHub.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/attestations/{subject_digest}, with the predicate type where the call names one; then, for each bundle the answer names by address alone, one GET of that address on GitHub's file store, without the credential; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	attestations.List  GitHub core, estimate 1, 1 point, served anonymously
func List(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, sum [sha256.Size]byte, predicate string, opts ...forgeapi.ListOption) (_ forgeapi.Page[Attestation], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return forgeapi.Page[Attestation]{}, err
	}
	call := &seam.Call{Segments: append(segments, "sha256:"+hex.EncodeToString(sum[:])), Names: []int{len(segments)}, Query: url.Values{}}
	if predicate != "" {
		call.Query.Set("predicate_type", predicate)
	}
	var answer seam.Answer
	listed, err := seam.List(ctx, x, opList, call, opts, func(a seam.Answer, w *wireList) (seam.Rows[wireAttestation], error) {
		answer = a
		return seam.Rows[wireAttestation]{Items: w.Attestations, Answered: len(w.Attestations)}, nil
	})
	if err != nil {
		return forgeapi.Page[Attestation]{}, err
	}
	page := forgeapi.Page[Attestation]{Items: make([]Attestation, 0, len(listed.Items)), Next: listed.Next, Total: listed.Total, Partial: listed.Partial}
	for i := range listed.Items {
		w := &listed.Items[i]
		bundle := w.Bundle
		if !w.held() {
			packed, err := x.ReadStored(ctx, opList, w.BundleURL, maxBundle)
			if err != nil {
				return forgeapi.Page[Attestation]{}, err
			}
			if bundle, err = unsnappy(packed, maxBundle); err != nil {
				return forgeapi.Page[Attestation]{}, answer.Refuse(forgeapi.CodeValidation, seam.Say("a stored bundle does not unpack"))
			}
		}
		if !object(bundle) {
			return forgeapi.Page[Attestation]{}, answer.Refuse(forgeapi.CodeValidation, seam.Say("a bundle is not a JSON object"))
		}
		page.Items = append(page.Items, Attestation{Bundle: bundle, RepositoryID: w.RepositoryID, Initiator: w.Initiator})
	}
	return page, nil
}

// object reports whether b is one JSON object.
func object(b []byte) bool {
	return json.Valid(b) && bytes.HasPrefix(bytes.TrimLeft(b, " \t\r\n"), []byte("{"))
}

// Offered is whether c serves [List], and why, from what c holds; it sends
// nothing.
func Offered(c *forgeapi.Client) (forgeapi.Support, forgeapi.Evidence) {
	return seam.Of(c).Support(opList)
}
