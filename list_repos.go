package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// errRepoRowIncomplete is a repository list row answering no positive id, or
// an owner with no positive id or no login: a row a caller can neither re-find
// by [ByForgeID] nor attribute.
var errRepoRowIncomplete = errors.New("a repository row carries no positive id or no addressable owner")

// repoRowOK reports whether a listed repository carries its own key and its
// owner's.
func repoRowOK(r *Repository) bool { return r.ForgeID > 0 && ownerRowOK(&r.Owner) }

// visible reports whether r passes the visibility filter set names, for a
// forge whose route takes none.
func visible(set *transport.ListSettings, r *Repository) bool {
	return !set.VisibilitySet || r.Visibility == Visibility(set.Visibility)
}

// visibleRows is items with every row [visible] refuses dropped.
func visibleRows(set *transport.ListSettings, items []Repository) []Repository {
	return slices.DeleteFunc(items, func(r Repository) bool { return !visible(set, &r) })
}

// statedTotal is the row count a list answer's header field states, nil
// where the field is absent, and false where it holds no count.
func statedTotal(header http.Header, field string) (*int, bool) {
	raw := header.Get(field)
	if raw == "" {
		return nil, true
	}
	total, err := strconv.Atoi(raw)
	if err != nil || total < 0 {
		return nil, false
	}
	return &total, true
}
