package conformance

import (
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// mintBound is the page bound every continuation below is minted at: small enough
// that a paged instance's first page is full and a continuation exists.
const mintBound = 3

// mintedRows is how many rows each paged instance below holds, three pages at the
// mint bound.
const mintedRows = 3 * mintBound

// mintContinuation reads one list's first page at the mint bound with the options
// given and answers its continuation, failing the case's setup where none exists.
func mintContinuation(t *testing.T, e spec.Entry, client *forgeapi.Client, pi *pagedInstance, s subject, opts ...forgeapi.ListOption) forgeapi.Cursor {
	t.Helper()
	opts = append([]forgeapi.ListOption{forgeapi.WithPageBound(mintBound)}, opts...)
	got, _, err := callList(t, e, client, pi.rec, s, opts...)
	if err != nil {
		t.Fatalf("Setup: %s on %s = error %v, want a first page", e.Method, e.Product, err)
	}
	_, next, ok := pageParts(got)
	if !ok || next == "" {
		t.Fatalf("Setup: %s on %s over %d rows at a page bound of %d = (%v, Next %q), want a continuation", e.Method, e.Product, mintedRows, mintBound, got, next)
	}
	return next
}

// checkCursorRefused holds one resumed call to the refusal a continuation earns
// from a call other than the one that minted it: the cursor code, and no request.
func checkCursorRefused(t *testing.T, call string, err error, window []sent) {
	t.Helper()
	if len(window) != 0 {
		t.Errorf("%s sent %d request(s) [%s], want none: the continuation is refused before any request", call, len(window), describeRequests(window))
	}
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) || fe.Code != forgeapi.CodeCursorInvalid {
		t.Errorf("%s = error %v, want code %q: the continuation was minted by another call", call, err, forgeapi.CodeCursorInvalid)
	}
}

// A continuation resumes the call that minted it, at the bound it was minted at, at
// the page after the one it was minted on.
func TestAPageNumberedContinuationResumesTheCallThatMintedItAtItsBound(t *testing.T) {
	for _, p := range spec.Products {
		for _, e := range pageNumberedLists(t, p) {
			t.Run(caseName(e), func(t *testing.T) {
				pi := newPagedInstance(t, p, mintedRows, 50)
				client := pagedClient(t, p, pi.serve(t))
				s := canonicalSubject(p)
				next := mintContinuation(t, e, client, pi, s)

				got, window, err := callList(t, e, client, pi.rec, s, forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
				if err != nil {
					t.Fatalf("%s(WithPageBound(%d), WithAfter(%q)) on %s = (%v, error %v), want the second page", e.Method, mintBound, next, p, got, err)
				}
				pages := pi.listRequests(window)
				if len(pages) == 0 || pages[0].query.Get("page") != "2" {
					t.Errorf("%s(WithPageBound(%d), WithAfter(%q)) on %s sent [%s], want the second page", e.Method, mintBound, next, p, describeRequests(window))
				}
			})
		}
	}
}

// One list's continuation names that list, so another list of the same product,
// whose rows are another collection, refuses it.
func TestAPageNumberedContinuationHandedToAnotherListIsRefused(t *testing.T) {
	for _, p := range spec.Products {
		entries := pageNumberedLists(t, p)
		for _, minted := range entries {
			for _, other := range entries {
				if other.Method == minted.Method {
					continue
				}
				t.Run(caseName(minted)+"_to_"+other.Method, func(t *testing.T) {
					pi := newPagedInstance(t, p, mintedRows, 50)
					client := pagedClient(t, p, pi.serve(t))
					s := canonicalSubject(p)
					next := mintContinuation(t, minted, client, pi, s)

					_, window, err := callList(t, other, client, pi.rec, s, forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
					checkCursorRefused(t, other.Method+" on "+string(p)+" handed "+minted.Method+"'s continuation", err, window)
				})
			}
		}
	}
}

// A continuation names the family whose client minted it, so the same list on a
// client of another family refuses it although the two calls share the repository,
// the state, the scope and the bound: the page number counts pages of the listing
// that family read, and the other family's listing is another collection.
func TestAPageNumberedContinuationHandedToAnotherFamilyIsRefused(t *testing.T) {
	for _, minter := range spec.Products {
		for _, resumer := range spec.Products {
			if family(minter) == family(resumer) {
				continue
			}
			resumable := map[string]spec.Entry{}
			for _, e := range pageNumberedLists(t, resumer) {
				resumable[e.Method] = e
			}
			for _, minted := range pageNumberedLists(t, minter) {
				other, ok := resumable[minted.Method]
				if !ok {
					continue
				}
				t.Run(caseName(minted)+"_to_"+string(resumer), func(t *testing.T) {
					began := newPagedInstance(t, minter, mintedRows, 50)
					next := mintContinuation(t, minted, pagedClient(t, minter, began.serve(t)), began, canonicalSubject(minter))

					elsewhere := newPagedInstance(t, resumer, mintedRows, 50)
					_, window, err := callList(t, other, pagedClient(t, resumer, elsewhere.serve(t)), elsewhere.rec, canonicalSubject(resumer),
						forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
					checkCursorRefused(t, other.Method+" on "+string(resumer)+" handed the continuation "+string(minter)+" minted", err, window)
				})
			}
		}
	}
}

// crossRepositoryList reports whether a list reads across repositories, which is
// the one kind of list a repository does not address.
func crossRepositoryList(method string) bool {
	return method == "Client.ListRepos"
}

// A repository-addressed list's continuation names its repository, so the same list
// on another repository refuses it.
func TestAPageNumberedContinuationOnAnotherRepositoryIsRefused(t *testing.T) {
	for _, p := range spec.Products {
		for _, e := range pageNumberedLists(t, p) {
			if crossRepositoryList(e.Method) {
				continue
			}
			t.Run(caseName(e), func(t *testing.T) {
				pi := newPagedInstance(t, p, mintedRows, 50)
				client := pagedClient(t, p, pi.serve(t))
				s := canonicalSubject(p)
				next := mintContinuation(t, e, client, pi, s)

				elsewhere := s
				elsewhere.repo = otherRepo(p)
				_, window, err := callList(t, e, client, pi.rec, elsewhere, forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
				checkCursorRefused(t, e.Method+" on "+string(p)+" for "+elsewhere.repo.Selector, err, window)
			})
		}
	}
}
