package githubtest

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// storeHost is the host github.com keeps attestation bundles on, which this
// fake answers beside the API as the client's wire sends both to it.
const storeHost = "tmaproduction.blob.core.windows.net"

// Attestations is the signed statements about files a [Fake] serves, each
// answered as github.com does: by an address on GitHub's file store, where
// the bundle lies as one Snappy block. The fake signs nothing, so a test
// brings bundles its own checks accept or refuse.
type Attestations struct {
	held []attestation
	mu   sync.Mutex
}

type attestation struct {
	repo, digest, predicate string
	bundle                  []byte
}

// Add stores bundle, a statement of type predicate ("provenance", "sbom",
// "release" or a URI) about the file whose SHA-256 is digest ("sha256:" and
// 64 hexadecimal digits) in repo ("owner/name").
func (a *Attestations) Add(repo, digest, predicate string, bundle []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.held = append(a.held, attestation{repo, digest, predicate, slices.Clone(bundle)})
}

func (a *Attestations) routes(m *seam.Mux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/attestations/{digest}", withRepo(a.list))
	m.HandleFunc("GET /attestations/{file}", a.file)
}

// list answers newest first, paged by GitHub's after cursor, the last row's
// id, and 404 for a repository that holds no attestation at all, as github.com
// did for golang/go on 28 December 2026.
func (a *Attestations) list(w http.ResponseWriter, r *http.Request, repo *Repo) {
	q := r.URL.Query()
	after, err := strconv.Atoi(q.Get("after"))
	if err != nil {
		after = 1 << 30
	}
	_, size := pageOf(q)
	type row struct {
		Bundle       *json.RawMessage `json:"bundle"`
		BundleURL    string           `json:"bundle_url"`
		Initiator    string           `json:"initiator"`
		RepositoryID int64            `json:"repository_id"`
	}
	rows, last := []row{}, 0
	name := repo.Owner.Login + "/" + repo.Name
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.ContainsFunc(a.held, func(s attestation) bool { return s.repo == name }) {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	for i, s := range slices.Backward(a.held) {
		id := i + 1
		if s.repo != name || s.digest != r.PathValue("digest") || id >= after || q.Get("predicate_type") != "" && q.Get("predicate_type") != s.predicate {
			continue
		}
		if len(rows) == min(size, maxPerPage) {
			q.Set("after", strconv.Itoa(last))
			w.Header().Set("Link", seam.NextLink(r, q))
			break
		}
		last = id
		rows = append(rows, row{BundleURL: "https://" + storeHost + "/attestations/" + strconv.Itoa(id) + ".json.sn?sig=signed", Initiator: "github", RepositoryID: repo.ID})
	}
	send(w, map[string]any{"attestations": rows})
}

// file answers a stored bundle to a request naming the store by a signed
// address, with none of GitHub's own headers.
func (a *Attestations) file(w http.ResponseWriter, r *http.Request) {
	clear(w.Header())
	if r.URL.Query().Get("sig") != "signed" {
		raw(w, http.StatusForbidden, "")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, s := range a.held {
		if r.Host == storeHost && r.PathValue("file") == strconv.Itoa(i+1)+".json.sn" {
			w.Header().Set("Content-Type", "application/x-snappy")
			_, _ = w.Write(snappyBlock(s.bundle))
			return
		}
	}
	raw(w, http.StatusNotFound, notFoundBody)
}

// snappyBlock is b as one Snappy block of literals
// (https://github.com/google/snappy/blob/main/format_description.txt).
func snappyBlock(b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(len(b)))
	for chunk := range slices.Chunk(b, 1<<16) {
		n := len(chunk) - 1
		out = append(out, 61<<2, byte(n), byte(n>>8)) //nolint:gosec // n is below 1<<16
		out = append(out, chunk...)
	}
	return out
}
