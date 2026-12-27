package forgeapi

import (
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubRunWindow is the result window GitHub documents for one created filter, which it
// serves through the first whole page reaching it; internal/spec owns the measured edge:
// https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository
const githubRunWindow = 1000

func githubWindowPages(perPage int) int {
	return (githubRunWindow + perPage - 1) / perPage
}

const githubSincePrefix = "w"

const githubSinceFixed = 8

// githubLastSecond is 9999-12-31T23:59:59Z, the last second a created filter's
// four-digit year spells.
const githubLastSecond int64 = 253402300799

// The created filters a run walk pages through. Each value is written into a
// continuation, so the order is part of its encoding.
const (
	githubOpenRange   int64 = iota // the bound onwards
	githubBoundRange               // the bound to upper
	githubSecondRange              // seen alone
)

// githubSinceWalk is where a run walk under a since bound stands: page counts the walk,
// window the pages of its current range. Under a bound range or the open one, ids are
// the runs of seen, the oldest second its last page served, that the range answered;
// under a second's own range, the ones the walk answered before it that the range has
// not served yet. omitted counts the runs of seconds behind the walk that neither it
// nor their own range answered.
type githubSinceWalk struct {
	call    transport.PageCall
	ids     []int64
	kind    int64
	upper   int64
	seen    int64
	since   int64
	page    int
	window  int
	fetched int
	omitted int
}

func githubSinceWalkAt(call transport.PageCall, set *transport.ListSettings) (githubSinceWalk, error) {
	since := set.Since.Unix()
	if set.After == "" {
		return githubSinceWalk{call: call, since: since, page: 1, window: 1}, nil
	}
	if len(set.After) > githubSinceSplitBytes {
		return githubSinceWalk{}, transport.Local(CodeCursorInvalid, "continuation is longer than a run walk's 512-byte budget")
	}
	count := strings.Count(string(set.After), ".") - 1
	if count < githubSinceFixed {
		return githubSinceWalk{}, transport.Local(CodeCursorInvalid, "continuation is not in this list's encoding")
	}
	p, err := call.ResumeWide(set.After, githubSincePrefix, count)
	if err != nil {
		return githubSinceWalk{}, err
	}
	w, ok := githubSinceWalkFrom(call, p, since)
	perPage := min(set.PageBound, githubRestPerPageMax)
	if !ok || !w.ranged() || w.window > githubWindowPages(perPage) || !w.counted(perPage) || !w.roomy(perPage) || !w.held(perPage) {
		return githubSinceWalk{}, transport.Local(CodeCursorInvalid, "continuation's position fields break the run walk's rules under this bound")
	}
	return w, nil
}

func githubSinceWalkFrom(call transport.PageCall, p []int64, since int64) (githubSinceWalk, bool) {
	page, window, upper, fetched, seen, omitted, n := p[0], p[1], p[3], p[4], p[5], p[6], p[7]
	ids, ok := githubIDsFrom(p[githubSinceFixed:])
	if !ok || n != int64(len(ids)) || min(page, window, fetched, omitted) < 0 || max(upper, seen) > githubLastSecond ||
		page > math.MaxInt || window > math.MaxInt || fetched > math.MaxInt || omitted > math.MaxInt {
		return githubSinceWalk{}, false
	}
	return githubSinceWalk{
		call: call, ids: ids, kind: p[2], upper: upper, seen: seen, since: since,
		page: int(page), window: int(window), fetched: int(fetched), omitted: int(omitted),
	}, true
}

func (w *githubSinceWalk) ranged() bool {
	if w.page < 1 || w.window < 1 || w.omitted < 0 || w.omitted > 0 && w.kind == githubOpenRange {
		return false
	}
	switch w.kind {
	case githubOpenRange:
		return w.window == w.page && w.upper == 0 && w.servedSeen(githubLastSecond)
	case githubBoundRange:
		return w.window < w.page && w.upper >= w.since && w.servedSeen(w.upper)
	case githubSecondRange:
		return w.window < w.page && w.upper == 0 && w.seen >= w.since
	}
	return false
}

// servedSeen reports whether seen and the ids beside it are none, or name a second of
// the range from the bound to upper that a page of the range before w's served.
func (w *githubSinceWalk) servedSeen(upper int64) bool {
	if len(w.ids) == 0 || w.window == 1 {
		return w.seen == 0 && len(w.ids) == 0
	}
	return w.seen >= w.since && w.seen <= upper
}

func (w *githubSinceWalk) counted(perPage int) bool {
	before := w.page - 1
	return w.fetched >= len(w.ids) && (w.fetched == 0 || (w.fetched-1)/perPage < before)
}

// roomy reports whether w's page and answer counts leave room for the most the longest
// range fits reserves after the page following w's adds to them.
func (w *githubSinceWalk) roomy(perPage int) bool {
	return w.page < math.MaxInt-githubRunWindow-1 && w.fetched <= math.MaxInt-githubRunWindow-3*perPage
}

// githubIDsFrom is the ascending ids deltas write, each a distance from the one before:
// false where a distance or a sum is not positive.
func githubIDsFrom(deltas []int64) ([]int64, bool) {
	ids := make([]int64, 0, len(deltas))
	var id int64
	for _, delta := range deltas {
		id += delta
		if delta <= 0 || id <= 0 {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

// mint is the continuation resuming the walk where w stands, the ids written as each
// one's distance from the one before, which keeps a busy second's runs short.
func (w *githubSinceWalk) mint() Cursor {
	position := make([]int64, 0, githubSinceFixed+len(w.ids))
	position = append(position, int64(w.page), int64(w.window), w.kind, w.upper, int64(w.fetched), w.seen, int64(w.omitted), int64(len(w.ids)))
	for i, id := range w.ids {
		if i > 0 {
			id -= w.ids[i-1]
		}
		position = append(position, id)
	}
	return Cursor(w.call.MintWide(githubSincePrefix, position...))
}

// githubSinceSplitBytes is the longest continuation a run walk mints: past it, the
// walk reads a busy second on its own range. It is apart from the cursor cap, so
// the walk's listings do not move with that cap.
const githubSinceSplitBytes = 512

// fits reports whether w's continuation stays inside the walk's split budget, and
// so does the longest one a range of seen alone, carrying w's ids, mints: that
// range serves at most one window and starts on the page after w's at the latest.
func (w *githubSinceWalk) fits(perPage int) bool {
	longest := githubSinceWalk{
		call: w.call, ids: w.ids, kind: githubSecondRange, seen: w.seen,
		page: w.page + githubRunWindow + 1, window: githubRunWindow, fetched: w.fetched + githubRunWindow + 2*perPage, omitted: w.omitted,
	}
	return len(w.mint()) <= githubSinceSplitBytes && len(longest.mint()) <= githubSinceSplitBytes
}

// held reports whether every continuation the walk mints from w on stays inside the
// split budget, as it does from each position the walk mints: an open or bound range
// [githubSinceWalk.fits], and a second's own range at the window's last page, the
// furthest its pages of at most perPage runs take it.
func (w *githubSinceWalk) held(perPage int) bool {
	if w.kind != githubSecondRange {
		return w.fits(perPage)
	}
	last, left := *w, githubWindowPages(perPage)-w.window
	last.page += left
	last.window += left
	last.fetched += left * perPage
	return len(last.mint()) <= githubSinceSplitBytes
}

// githubSpan is a created range in whole seconds, lo to hi, from lo on where
// open, or up to hi where below: one value builds a run page's created filter and checks the runs the
// page answers, so the request and the check never differ.
type githubSpan struct {
	lo, hi int64
	open   bool
	below  bool
}

// created is s in the created filter's search syntax, ">=" for an open range,
// "<=" for one below hi and an inclusive range otherwise:
// https://docs.github.com/en/search-github/getting-started-with-searching-on-github/understanding-the-search-syntax#query-for-dates
func (s githubSpan) created() string {
	if s.open {
		return ">=" + time.Unix(s.lo, 0).UTC().Format("2006-01-02T15:04:05") + "+00:00"
	}
	if s.below {
		return "<=" + githubStampOf(s.hi)
	}
	return githubStampOf(s.lo) + ".." + githubStampOf(s.hi)
}

func (s githubSpan) holds(t time.Time) bool {
	return (s.below || t.Unix() >= s.lo) && (s.open || t.Unix() <= s.hi)
}

func (w *githubSinceWalk) span() githubSpan {
	switch w.kind {
	case githubBoundRange:
		return githubSpan{lo: w.since, hi: w.upper}
	case githubSecondRange:
		return githubSpan{lo: w.seen, hi: w.seen}
	}
	return githubSpan{lo: w.since, open: true}
}

func (w *githubSinceWalk) query(set *transport.ListSettings) url.Values {
	return url.Values{
		githubKeyPage:    {strconv.Itoa(w.window)},
		githubKeyPerPage: {strconv.Itoa(set.PageBound)},
		"created":        {w.span().created()},
	}
}

func githubStampOf(second int64) string {
	return time.Unix(second, 0).UTC().Format(time.RFC3339)
}

// unseen answers rows but the runs w carries, each dropped from w's ids once its
// second's own range serves it.
func (w *githubSinceWalk) unseen(rows []githubwire.WorkflowRun) []githubwire.WorkflowRun {
	if w.kind != githubSecondRange || len(w.ids) == 0 {
		return rows
	}
	ids := slices.Clone(w.ids)
	fresh := slices.DeleteFunc(slices.Clone(rows), func(r githubwire.WorkflowRun) bool {
		i, found := slices.BinarySearch(ids, r.ID)
		if found && r.CreatedAt.Unix() == w.seen {
			ids = slices.Delete(ids, i, i+1)
			return true
		}
		return false
	})
	w.ids = ids
	return fresh
}

// step is what the page w stands at does with its rows, given how many rows its range
// has served through it, the total the range states and whether it relates a next
// page: the rows it answers, the walk after it, nil where the walk ends, and
// whether the range ends short of a total no narrower range reaches. Only the window's
// pages are followed: GitHub serves none past them, and a continuation naming one is
// refused.
func (w *githubSinceWalk) step(rows []githubwire.WorkflowRun, served, total int, more bool, perPage int) ([]githubwire.WorkflowRun, *githubSinceWalk, bool) {
	fresh := w.unseen(rows)
	switch {
	case more && w.window < githubWindowPages(perPage):
		return w.advance(fresh, perPage)
	case w.kind == githubSecondRange:
		return w.below(fresh, served, total)
	case served < total:
		return w.narrow(fresh)
	}
	return fresh, nil, false
}

// below ends the second's own range w stands in and goes on below that second. The
// runs of it neither the range nor the walk before it answered count as omitted where
// the range served the whole window, and end the walk short of its total otherwise.
func (w *githubSinceWalk) below(rows []githubwire.WorkflowRun, served, total int) ([]githubwire.WorkflowRun, *githubSinceWalk, bool) {
	if left := total - served - len(w.ids); left > 0 {
		if served < githubRunWindow {
			return nil, nil, true
		}
		w.omitted += min(left, math.MaxInt-w.omitted)
	}
	if w.seen == w.since {
		return rows, nil, false
	}
	return rows, w.boundTo(w.seen-1, len(rows)), false
}

// advance answers rows and goes on to the next page of w's range, unless the
// continuation carrying the ids of the oldest second served so far would not fit:
// that second is then held back for a range of its own.
func (w *githubSinceWalk) advance(rows []githubwire.WorkflowRun, perPage int) ([]githubwire.WorkflowRun, *githubSinceWalk, bool) {
	after := *w
	after.page++
	after.window++
	after.fetched += len(rows)
	if w.kind == githubSecondRange {
		return rows, &after, false
	}
	if len(rows) > 0 {
		oldest := githubOldestSecond(rows)
		after.seen, after.ids = oldest, githubIDsAt(rows, oldest)
		if oldest == w.seen {
			after.ids = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(w.ids), after.ids...))))
		}
	}
	if after.fits(perPage) {
		return rows, &after, false
	}
	return w.alone(rows, after.seen)
}

// narrow is the walk after a page that ends w's range short of its total. The page
// holds back its oldest second, for the range from the bound through it where no
// earlier page of the range served that second and the range does not already end at
// it, and for that second's own range otherwise. A page with no row holds back the
// previous page's oldest second; a range that served no row is short of a total
// nothing explains.
func (w *githubSinceWalk) narrow(rows []githubwire.WorkflowRun) ([]githubwire.WorkflowRun, *githubSinceWalk, bool) {
	if len(rows) == 0 {
		if w.seen == 0 {
			return nil, nil, true
		}
		return w.alone(nil, w.seen)
	}
	oldest := githubOldestSecond(rows)
	if oldest == w.seen || w.kind == githubBoundRange && oldest == w.upper {
		return w.alone(rows, oldest)
	}
	answer := slices.DeleteFunc(slices.Clone(rows), func(r githubwire.WorkflowRun) bool { return r.CreatedAt.Unix() == oldest })
	return answer, w.boundTo(oldest, len(answer)), false
}

func (w *githubSinceWalk) boundTo(upper int64, answered int) *githubSinceWalk {
	return &githubSinceWalk{
		call: w.call, kind: githubBoundRange, upper: upper, since: w.since,
		page: w.page + 1, window: 1, fetched: w.fetched + answered, omitted: w.omitted,
	}
}

// alone answers rows but those of second, which the walk goes on to under that
// second's own range, carrying the ids of it w's range answered.
func (w *githubSinceWalk) alone(rows []githubwire.WorkflowRun, second int64) ([]githubwire.WorkflowRun, *githubSinceWalk, bool) {
	answer := slices.DeleteFunc(slices.Clone(rows), func(r githubwire.WorkflowRun) bool { return r.CreatedAt.Unix() == second })
	next := &githubSinceWalk{
		call: w.call, kind: githubSecondRange, seen: second, since: w.since,
		page: w.page + 1, window: 1, fetched: w.fetched + len(answer), omitted: w.omitted,
	}
	if second == w.seen {
		next.ids = w.ids
	}
	return answer, next, false
}

func githubOldestSecond(rows []githubwire.WorkflowRun) int64 {
	oldest := rows[0].CreatedAt.Unix()
	for i := range rows {
		oldest = min(oldest, rows[i].CreatedAt.Unix())
	}
	return oldest
}

func githubIDsAt(rows []githubwire.WorkflowRun, second int64) []int64 {
	var ids []int64
	for i := range rows {
		if rows[i].CreatedAt.Unix() == second {
			ids = append(ids, rows[i].ID)
		}
	}
	slices.Sort(ids)
	return ids
}
