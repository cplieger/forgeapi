// Package attestations reads the signed statements GitHub holds about a
// file, each a Sigstore bundle: which workflow of which repository built it,
// what is in it, or that its release cannot change any more. Only github.com
// serves them: on any other product, GHES included, [List] answers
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
	"errors"
	"net/http"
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

// maxStored bounds what one page takes from the store, unpacked. A predicate
// holds at most 16 MiB (https://github.com/actions/attest#usage), which base64
// grows by a third, so two of the largest fit.
const maxStored = 64 << 20

// rowRepo is the read that tells a repository with no attestation from one
// GitHub does not show, both of which the list answers 404.
const rowRepo = "GET /repos/{owner}/{repo}"

// errAnswered stops a page whose 404 the call reads itself.
var errAnswered = errors.New("attestations: the page answered 404")

type wireList struct {
	Attestations []wireAttestation `json:"attestations"`
}

type wireAttestation struct {
	Initiator    string          `json:"initiator"`
	BundleURL    string          `json:"bundle_url"`
	Bundle       json.RawMessage `json:"bundle"`
	RepositoryID int64           `json:"repository_id"`
}

// bundle is w's bundle, from listed, the answer that names it, or from the
// store it points to, where it takes at most room bytes and lessens it.
func (w *wireAttestation) bundle(ctx context.Context, x *seam.Conn, listed seam.Answer, room *int) (json.RawMessage, error) {
	b := w.Bundle
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		packed, err := x.ReadStored(ctx, opList, w.BundleURL, int64(*room))
		if err != nil {
			return nil, err
		}
		if b, err = unsnappy(packed, *room); err != nil {
			if errors.Is(err, errTooLarge) {
				return nil, listed.Refuse(forgeapi.CodeResponseTooLarge, seam.Say("the page's bundles pass 64 MiB together: ask for fewer a page"))
			}
			return nil, listed.Refuse(forgeapi.CodeValidation, seam.Say("a stored bundle does not unpack"))
		}
		*room -= len(b)
	}
	if !json.Valid(b) || !bytes.HasPrefix(bytes.TrimLeft(b, " \t\r\n"), []byte("{")) {
		return nil, listed.Refuse(forgeapi.CodeValidation, seam.Say("a bundle is not a JSON object"))
	}
	return b, nil
}

// List is one page, at most 100, of the statements GitHub holds in repo about
// the file whose SHA-256 is sum: all of them or, where predicate is not empty,
// those of that type. A file with none answers an empty page. A bundle that
// cannot be read ends the call with its error, so a page never leaves one out.
//
// GitHub answers 404 for a public repository that never held a statement, as
// it does for one it does not show, so List then reads the repository to tell
// the two apart. For a private repository it cannot:
// [forgeapi.CodeAnswerAmbiguous].
//
// GitHub answers many bundles as an address on its file store. Each costs one
// more request, to that store alone, sent without the connection's credential
// and headers, counted against no rate limit and beside the requests below.
// Each request has the client's operation time for itself, so bound a whole
// call by ctx. An address on any other host is refused
// [forgeapi.CodeAnswerMismatch] with nothing sent to it. A bundle that is no
// JSON object is refused [forgeapi.CodeValidation], and a page whose stored
// bundles pass 64 MiB together [forgeapi.CodeResponseTooLarge], where a
// smaller [forgeapi.WithPageBound] helps. The store's own refusal is
// [forgeapi.KindUpstream] whatever its status.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/attestations/{subject_digest}, with the predicate type where the call names one; on its 404, then GET /repos/{owner}/{repo}, which tells a repository with no attestation from a missing one; then, for each bundle the answer names by address alone, one GET of that address on GitHub's file store, without the credential and not counted here; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests per page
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
	listing, err := seam.Resolve(opts)
	if err != nil {
		return forgeapi.Page[Attestation]{}, err
	}
	if listing.After == "" {
		call.Answers = []int{http.StatusNotFound}
	}
	var answer seam.Answer
	listed, err := seam.List(ctx, x, opList, call, opts, func(a seam.Answer, w *wireList) (seam.Rows[wireAttestation], error) {
		answer = a
		if a.Status == http.StatusNotFound {
			return seam.Rows[wireAttestation]{}, errAnswered
		}
		if w.Attestations == nil {
			return seam.Rows[wireAttestation]{}, a.Refuse(forgeapi.CodeValidation, seam.Say("the answer holds no list of attestations"))
		}
		return seam.Rows[wireAttestation]{Items: w.Attestations, Answered: len(w.Attestations)}, nil
	})
	if errors.Is(err, errAnswered) {
		return forgeapi.Page[Attestation]{}, none(ctx, x, segments, answer)
	}
	if err != nil {
		return forgeapi.Page[Attestation]{}, err
	}
	page := forgeapi.Page[Attestation]{Items: make([]Attestation, 0, len(listed.Items)), Next: listed.Next, Total: listed.Total, Partial: listed.Partial}
	room := maxStored
	for i := range listed.Items {
		w := &listed.Items[i]
		bundle, err := w.bundle(ctx, x, answer, &room)
		if err != nil {
			return forgeapi.Page[Attestation]{}, err
		}
		page.Items = append(page.Items, Attestation{Bundle: bundle, RepositoryID: w.RepositoryID, Initiator: w.Initiator})
	}
	return page, nil
}

// none is what the list's 404 means: nil for a public repository, which holds
// no attestation of any file, and otherwise the error that says why nobody
// can tell.
func none(ctx context.Context, x *seam.Conn, segments []string, listed seam.Answer) error {
	var repo struct {
		Private *bool `json:"private"`
	}
	if _, err := x.Read(ctx, opList, &seam.Call{Row: rowRepo, Segments: segments}, &repo); err != nil {
		return err
	}
	if repo.Private == nil || *repo.Private {
		return listed.Refuse(forgeapi.CodeAnswerAmbiguous,
			seam.Say("GitHub answers 404 for a private repository with no attestation, and may for a token that must not read them"))
	}
	return nil
}

// Offered is whether c serves [List], and why, from what c holds; it sends
// nothing.
func Offered(c *forgeapi.Client) (forgeapi.Support, forgeapi.Evidence) {
	return seam.Of(c).Support(opList)
}
