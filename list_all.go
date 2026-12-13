package forgeapi

import (
	"context"
	"slices"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ListAll walks list from its first page to its last and answers every row,
// or no rows and an error, for a caller that applies a list whole or not at
// all. key is the row's own identity, such as a repository's forge id. list
// is a list method value or a closure over one; opts are handed to every
// page, with the walk's own [WithAfter] last.
//
// A [WithAfter] continuation in opts is refused with [CodeRequestInvalid]
// before any request, since a walk begun past the first page answers only
// the rest of the list. A page that answers an error ends the walk with that
// error, and a context ended between pages with the context's error. Every
// other way the walk cannot answer the whole list ends it with no rows:
//   - a page partial for any reason but [PartialPaginationCap], or a page
//     whose continuation is one the walk already asked or is empty on a
//     capped page, [WithListPages] of 0 among them: [CodeListIncomplete];
//     [PartialReserveHeld] answers [CodeReserveHeld], as a held call does;
//   - a page whose repository moved: [CodeRepoRefStale], [KindMoved], with
//     the page's [Move];
//   - one key met twice, pages stating different totals, or a count other
//     than the stated total: [CodeListChanged].
//
// Equal counts and unique keys do not prove a list whole: a row that left
// and another that joined between two pages show neither, so a caller that
// retires a stored row the walk lacks confirms its absence by an addressed
// read first.
func ListAll[T any, K comparable](ctx context.Context, list func(ctx context.Context, opts ...ListOption) (Page[T], error), key func(T) K, opts ...ListOption) ([]T, error) {
	set, err := resolveList(opts...)
	if err != nil {
		return nil, err
	}
	if set.After != "" {
		return nil, localError(CodeRequestInvalid, "a walk starts at the first page, and a WithAfter continuation would answer only the rest of the list")
	}
	w := &walk[T, K]{key: key, asked: map[Cursor]struct{}{"": {}}, seen: map[K]struct{}{}}
	var after Cursor
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := list(ctx, append(slices.Clip(opts), WithAfter(after))...)
		if err != nil {
			return nil, err
		}
		next, err := w.take(&page)
		if err != nil {
			return nil, err
		}
		if next == "" {
			return w.rows, nil
		}
		after = next
	}
}

// walk is what a [ListAll] walk has read: the continuations it asked, the
// first page's empty one among them, the keys and rows it answered, and the
// total its pages stated.
type walk[T any, K comparable] struct {
	key   func(T) K
	asked map[Cursor]struct{}
	seen  map[K]struct{}
	rows  []T
	// total is copied from the first page that states one: a list may reuse
	// one integer across its pages.
	total    int
	hasTotal bool
}

// take adds one page to the walk and answers the continuation to read next,
// empty where the list is whole.
func (w *walk[T, K]) take(page *Page[T]) (Cursor, error) {
	if err := pageVerdict(page); err != nil {
		return "", err
	}
	for _, row := range page.Items {
		k := w.key(row)
		if _, ok := w.seen[k]; ok {
			return "", listChanged("the walk met one row twice")
		}
		w.seen[k] = struct{}{}
		w.rows = append(w.rows, row)
	}
	if page.Total != nil {
		if w.hasTotal && w.total != *page.Total {
			return "", listChanged("two pages stated different totals")
		}
		w.total, w.hasTotal = *page.Total, true
	}
	if page.Next == "" && page.Partial == nil {
		if w.hasTotal && w.total != len(w.rows) {
			return "", listChanged("the walk's count differs from the stated total")
		}
		return "", nil
	}
	if _, ok := w.asked[page.Next]; ok {
		return "", listIncomplete(codes.KindUpstream, false,
			"a page's continuation did not advance; a client with a larger WithListPages reads further")
	}
	w.asked[page.Next] = struct{}{}
	return page.Next, nil
}

// pageVerdict is the refusal one page's own markers end a walk with, nil for a
// page the walk reads on from.
func pageVerdict[T any](page *Page[T]) error {
	if page.Moved != nil {
		fe := transport.Local(CodeRepoRefStale, "the listed repository moved, so the walk read part of it at each address; re-address the list and walk it again")
		fe.Kind = codes.KindMoved
		var to *Repository
		if page.Moved.To != nil {
			moved := *page.Moved.To
			to = &moved
		}
		return movedError(fe, page.Moved.ForgeID, to)
	}
	if page.Partial == nil || page.Partial.Reason == PartialPaginationCap {
		return nil
	}
	reason := page.Partial.Reason
	message := "a page answered partial: " + reason.String()
	switch reason {
	case PartialReserveHeld:
		fe := transport.Local(CodeReserveHeld, message)
		fe.Kind, fe.Retryable = codes.KindDeferred, transport.Retryable(codes.KindDeferred, 0)
		return errorOf(fe, nil)
	case PartialRateLimited:
		return listIncomplete(codes.KindRateLimited, true, message)
	case PartialSSOWithheld, PartialTokenScoped, PartialProfileHidden:
		return listIncomplete(codes.KindForbidden, false, message)
	case PartialResultWindow:
		return listIncomplete(codes.KindUpstream, false, message)
	case PartialUnknown, PartialBudget, PartialGraphQLPartial, PartialPaginationCap,
		PartialLabelsNotApplied, PartialForbidden:
	}
	return listIncomplete(codes.KindUpstream, true, message)
}

func listIncomplete(kind codes.Kind, retryable bool, message string) error {
	fe := transport.Local(CodeListIncomplete, message)
	fe.Kind, fe.Retryable = kind, retryable
	return errorOf(fe, nil)
}

func listChanged(message string) error {
	fe := transport.Local(CodeListChanged, message)
	fe.Kind, fe.Retryable = codes.KindConflict, true
	return errorOf(fe, nil)
}
