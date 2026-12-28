package forgeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pagedList is a list answering its pages in turn, one per call, recording the
// continuation each call was handed.
type pagedList struct {
	pages []Page[int]
	errs  []error
	after []Cursor
}

func (l *pagedList) list(ctx context.Context, opts ...ListOption) (Page[int], error) {
	set, err := resolveList(opts...)
	if err != nil {
		return Page[int]{}, err
	}
	l.after = append(l.after, Cursor(set.After))
	n := len(l.after) - 1
	if n < len(l.errs) && l.errs[n] != nil {
		return Page[int]{}, l.errs[n]
	}
	if n >= len(l.pages) {
		return Page[int]{}, errors.New("the walk asked for a page past the last")
	}
	return l.pages[n], nil
}

func identity(v int) int { return v }

// walkRefused fails unless err is a *Error with the code, kind and retryability
// given and Anonymous false, the walk's own, and rows is nil.
func walkRefused(t *testing.T, rows []int, err error, code string, kind ErrorKind, retryable bool) *Error {
	t.Helper()
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Code != code || fe.Kind != kind || fe.Retryable != retryable || fe.Anonymous {
		t.Fatalf("ListAll = %v, want %q, kind %v, retryable %v, Anonymous false", err, code, kind, retryable)
	}
	if rows != nil {
		t.Errorf("ListAll answered rows %v beside its error, want none", rows)
	}
	return fe
}

func TestListAllRefusesAStartingContinuation(t *testing.T) {
	l := &pagedList{}
	rows, err := ListAll(t.Context(), l.list, identity, WithAfter("p:2"))
	walkRefused(t, rows, err, CodeRequestInvalid, KindUnknown, false)
	if len(l.after) != 0 {
		t.Errorf("the list was called %d times, want none", len(l.after))
	}
}

func TestListAllFollowsACappedPageToTheEnd(t *testing.T) {
	l := &pagedList{pages: []Page[int]{
		{Items: []int{1, 2}, Next: "c2", Partial: &Partial{Reason: PartialPaginationCap, Fetched: 2, OmittedAtLeast: 1}},
		{Items: nil, Next: "c3"},
		{Items: []int{3}},
	}}
	rows, err := ListAll(t.Context(), l.list, identity, WithPageBound(2))
	if err != nil || !slices.Equal(rows, []int{1, 2, 3}) {
		t.Fatalf("ListAll = %v, %v, want [1 2 3]", rows, err)
	}
	if want := []Cursor{"", "c2", "c3"}; !slices.Equal(l.after, want) {
		t.Errorf("the walk asked %q, want %q", l.after, want)
	}
}

func TestListAllEndsWhereTheContinuationDoesNotAdvance(t *testing.T) {
	cases := map[string][]Page[int]{
		"the second page names the first page's continuation again": {
			{Items: []int{1}, Next: "c2"}, {Items: []int{2}, Next: "c2"},
		},
		"a page names the first page's empty continuation": {
			{Items: []int{1}, Next: "c2"}, {Items: []int{2}, Next: "", Partial: &Partial{Reason: PartialPaginationCap}},
		},
	}
	for name, pages := range cases {
		t.Run(name, func(t *testing.T) {
			rows, err := ListAll(t.Context(), (&pagedList{pages: pages}).list, identity)
			walkRefused(t, rows, err, CodeListIncomplete, KindUpstream, false)
		})
	}
}

func TestListAllEndsOnAPagePartialForAnotherReason(t *testing.T) {
	cases := []struct {
		reason    PartialReason
		kind      ErrorKind
		retryable bool
	}{
		{PartialResultWindow, KindUpstream, false},
		{PartialRateLimited, KindRateLimited, true},
		{PartialSSOWithheld, KindForbidden, false},
		{PartialTokenScoped, KindForbidden, false},
		{PartialBudget, KindUpstream, true},
		{PartialGraphQLPartial, KindUpstream, true},
	}
	for _, tc := range cases {
		t.Run(tc.reason.String(), func(t *testing.T) {
			l := &pagedList{pages: []Page[int]{
				{Items: []int{1}, Next: "c2"},
				{Items: []int{2}, Next: "c3", Partial: &Partial{Reason: tc.reason, Fetched: 1}},
			}}
			rows, err := ListAll(t.Context(), l.list, identity)
			fe := walkRefused(t, rows, err, CodeListIncomplete, tc.kind, tc.retryable)
			if !strings.Contains(fe.Message, tc.reason.String()) {
				t.Errorf("Message = %q, want the reason's wire spelling %q", fe.Message, tc.reason.String())
			}
		})
	}
}

func TestListAllAnswersARowHoldAsTheHeldCallsError(t *testing.T) {
	l := &pagedList{pages: []Page[int]{
		{Items: []int{1}, Next: "c2"},
		{Items: []int{2}, Next: "c3", Partial: &Partial{Reason: PartialReserveHeld, Fetched: 1, Pool: "core"}},
	}}
	rows, err := ListAll(t.Context(), l.list, identity)
	fe := walkRefused(t, rows, err, CodeReserveHeld, heldCallKind(t), true)
	if fe.Status != 0 || fe.Pool != "" || fe.Secondary || !fe.Reset.IsZero() || fe.RetryAfter != 0 {
		t.Errorf("ListAll over a held row = status %d, pool %q, secondary %t, reset %v, retry after %v, want 0, no pool, false and no hold's end: the page's Pool is no text this library quoted, and a row hold states no hold's end", fe.Status, fe.Pool, fe.Secondary, fe.Reset, fe.RetryAfter)
	}
}

// heldCallKind is the Kind a whole call the reserve holds answers, read from
// such a call so the row hold is checked against it rather than a literal.
func heldCallKind(t *testing.T) ErrorKind {
	t.Helper()
	h := githubNewHarness(t, map[string]string{"GET /api/v3/user/repos": "[]", "GET /api/v3/versions": githubServedVersions}, WithMutationReserve(50))
	h.instance.answerHeader("X-RateLimit-Remaining", "10")
	h.instance.answerHeader("X-RateLimit-Limit", "5000")
	h.instance.answerHeader("X-RateLimit-Resource", "core")
	_, err := h.client.ListRepos(t.Context())
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Code != CodeReserveHeld {
		t.Fatalf("Setup: ListRepos at the reserve = %v, want %q", err, CodeReserveHeld)
	}
	return fe.Kind
}

func TestListAllEndsOnAMovedPage(t *testing.T) {
	home := Repository{ForgeID: 9, Ref: RepoRef{Selector: "new/home"}}
	l := &pagedList{pages: []Page[int]{
		{Items: []int{1}, Next: "c2"},
		{Items: []int{2}, Moved: &Move{ForgeID: 9, To: &home}},
	}}
	rows, err := ListAll(t.Context(), l.list, identity)
	fe := walkRefused(t, rows, err, CodeRepoRefStale, KindMoved, false)
	if fe.Moved == nil || fe.Moved.ForgeID != 9 || fe.Moved.To == nil || fe.Moved.To.Ref != home.Ref {
		t.Fatalf("Error.Moved = %+v, want the page's move", fe.Moved)
	}
	if fe.Moved.To == &home {
		t.Error("Error.Moved.To is the page's own Repository, want a copy")
	}
}

func TestListAllAnswersAChangedList(t *testing.T) {
	cases := map[string][]Page[int]{
		"an equal-total walk meets one key twice": {
			{Items: []int{1, 2}, Next: "c2", Total: new(3)}, {Items: []int{2}, Total: new(3)},
		},
		"two pages state different totals": {
			{Items: []int{1}, Next: "c2", Total: new(3)}, {Items: []int{2}, Total: new(2)},
		},
		"the walk's count differs from the stated total": {
			{Items: []int{1}, Next: "c2", Total: new(3)}, {Items: []int{2}, Total: new(3)},
		},
	}
	for name, pages := range cases {
		t.Run(name, func(t *testing.T) {
			rows, err := ListAll(t.Context(), (&pagedList{pages: pages}).list, identity)
			walkRefused(t, rows, err, CodeListChanged, KindConflict, true)
		})
	}
	t.Run("one total integer reused across pages", func(t *testing.T) {
		total := new(3)
		calls := 0
		list := func(_ context.Context, _ ...ListOption) (Page[int], error) {
			calls++
			if calls == 1 {
				return Page[int]{Items: []int{1}, Next: "c2", Total: total}, nil
			}
			*total = 2
			return Page[int]{Items: []int{2}, Total: total}, nil
		}
		rows, err := ListAll(t.Context(), list, identity)
		walkRefused(t, rows, err, CodeListChanged, KindConflict, true)
	})
	rows, err := ListAll(t.Context(), (&pagedList{pages: []Page[int]{
		{Items: []int{1}, Next: "c2", Total: new(2)}, {Items: []int{2}, Total: new(2)},
	}}).list, identity)
	if err != nil || !slices.Equal(rows, []int{1, 2}) {
		t.Errorf("ListAll over a walk matching its total = %v, %v, want [1 2]", rows, err)
	}
}

func TestListAllAnswersAPagesErrorAndAnEndedContext(t *testing.T) {
	refusal := localError(CodeValidation, "refused")
	l := &pagedList{pages: []Page[int]{{Items: []int{1}, Next: "c2"}}, errs: []error{nil, refusal}}
	rows, err := ListAll(t.Context(), l.list, identity)
	if !errors.Is(err, refusal) || rows != nil {
		t.Errorf("ListAll over a refused page = %v, %v, want the page's error and no rows", rows, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	list := func(_ context.Context, _ ...ListOption) (Page[int], error) {
		calls++
		cancel()
		return Page[int]{Items: []int{calls}, Next: Cursor("c" + strconv.Itoa(calls+1))}, nil
	}
	rows, err = ListAll(ctx, list, identity)
	if !errors.Is(err, context.Canceled) || rows != nil || calls != 1 {
		t.Errorf("ListAll with its context cancelled between pages = %v, %v after %d pages, want context.Canceled, no rows, 1 page", rows, err, calls)
	}
}

func TestListAllUnderNoPageBudgetSendsNothing(t *testing.T) {
	arms := map[string][]ListOption{
		"the REST list":      nil,
		"the owner document": {WithOwner("example")},
	}
	for name, opts := range arms {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{}, WithListPages(0))
			rows, err := ListAll(t.Context(), h.client.ListRepos, func(r Repository) int64 { return r.ForgeID }, opts...)
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Code != CodeListIncomplete || rows != nil {
				t.Errorf("ListAll under WithListPages(0) = %v, %v, want %q and no rows", rows, err, CodeListIncomplete)
			}
			if n := h.instance.count(); n != 0 {
				t.Errorf("the instance received %d requests, want none: %q", n, h.instance.arrived())
			}
		})
	}
}

// giteaPagedServer is a Gitea answering each route's pages by the page query,
// counting X-Total-Count where total is set, and a page past the last as [];
// the organization its rows' owner names answers as itself.
func giteaPagedServer(t *testing.T, pages map[string][]string, total int) *giteaInstance {
	t.Helper()
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		in.mu.Lock()
		in.requests = append(in.requests, key)
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.queries[key] = r.URL.Query()
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if total > 0 {
			w.Header().Set("X-Total-Count", strconv.Itoa(total))
		}
		page, err := strconv.Atoi(r.URL.Query().Get(giteaKeyPage))
		body := "[]"
		switch {
		case key == giteaOrgRoute:
			body = giteaOrgBody
		case err == nil && page >= 1 && page <= len(pages[key]):
			body = pages[key][page-1]
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Setup: writing %s: %v", key, err)
		}
	}))
	t.Cleanup(in.server.Close)
	return in
}

func giteaRepoNamed(name string, id int) string {
	return `{"id":` + strconv.Itoa(id) + `,"full_name":"example/` + name + `","name":"` + name + `","owner":{"id":7,"login":"example"},` +
		`"html_url":"https://forge.example/example/` + name + `","default_branch":"main"}`
}

func TestListAllFollowsAPageWithNoVisibleRows(t *testing.T) {
	route := "GET /api/v1/users/example/repos"
	in := giteaPagedServer(t, map[string][]string{route: {"[]", "[" + giteaRepoNamed("match", 4) + "]"}}, 2)
	h := giteaNewHarnessOver(t, in, time.Now)
	rows, err := ListAll(t.Context(), h.client.ListRepos, func(r Repository) int64 { return r.ForgeID }, WithOwner("example"), WithPageBound(1))
	if err != nil || len(rows) != 1 || rows[0].ForgeID != 4 {
		t.Fatalf("ListAll over a first page holding no visible row = %+v, %v, want the match on the second", rows, err)
	}
	if got := in.arrived(); !slices.Equal(got, []string{route, route, giteaOrgRoute}) {
		t.Errorf("the instance received %q, want two pages and the second's owner read", got)
	}
}

func TestACursorRoundTripsThroughJSONToAnotherClient(t *testing.T) {
	route := giteaUserReposRoute
	in := giteaPagedServer(t, map[string][]string{route: {"[" + giteaRepoNamed("one", 1) + "]", "[" + giteaRepoNamed("two", 2) + "]"}}, 0)
	first, err := giteaNewHarnessOver(t, in, time.Now).client.ListRepos(t.Context(), WithPageBound(1))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRepos page one = Next %q, %v, want a continuation", first.Next, err)
	}
	stored, err := json.Marshal(struct{ Next Cursor }{first.Next})
	if err != nil {
		t.Fatalf("Setup: marshalling the continuation: %v", err)
	}
	var restored struct{ Next Cursor }
	if err := json.Unmarshal(stored, &restored); err != nil || restored.Next != first.Next {
		t.Fatalf("the continuation unmarshalled as %q, %v, want %q", restored.Next, err, first.Next)
	}

	second := giteaNewHarnessOver(t, in, time.Now)
	before := len(in.arrived())
	page, err := second.client.ListRepos(t.Context(), WithPageBound(1), WithAfter(restored.Next))
	if err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != 2 {
		t.Fatalf("ListRepos(WithAfter) on another client = %+v, %v, want page two", page.Items, err)
	}
	if got := in.arrived()[before:]; !slices.Equal(got, []string{route, giteaOrgRoute}) {
		t.Errorf("page two sent %q, want the page and its row's owner read", got)
	}

	before = len(in.arrived())
	_, err = second.client.ListRepos(t.Context(), WithPageBound(1), WithOwner("other"), WithAfter(restored.Next))
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCursorInvalid {
		t.Errorf("ListRepos for another owner with the continuation = %v, want %q", err, CodeCursorInvalid)
	}
	if n := len(in.arrived()) - before; n != 0 {
		t.Errorf("the refused continuation sent %d requests, want none", n)
	}
}

// switchingSource answers token-a until switched, then token-b.
type switchingSource struct{ switched atomic.Bool }

func (s *switchingSource) Token(context.Context) (string, error) {
	if s.switched.Load() {
		return "token-b", nil
	}
	return "token-a", nil
}
func (*switchingSource) Kind() CredKind   { return CredKindStatic }
func (*switchingSource) State() CredState { return CredValid }

func TestListAllEndsWhereTheSourceChangesItsTokenBetweenPages(t *testing.T) {
	route := giteaUserReposRoute
	in := giteaPagedServer(t, map[string][]string{route: {"[" + giteaRepoNamed("one", 1) + "]", "[" + giteaRepoNamed("two", 2) + "]"}}, 0)
	src := &switchingSource{}
	client, err := giteaOpen(&Connection{WebBaseURL: in.server.URL, Credential: src}, time.Now, in.own,
		WithWireTransport(in.server.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true))
	if err != nil {
		t.Fatalf("Setup: giteaOpen: %v", err)
	}
	client.maxItems, client.settingsAt = giteaTestMaxItems, client.clock()
	var once sync.Once
	list := func(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
		page, err := (&Client{d: client}).ListRepos(ctx, opts...)
		once.Do(func() { src.switched.Store(true) })
		return page, err
	}
	rows, err := ListAll(t.Context(), list, func(r Repository) int64 { return r.ForgeID }, WithPageBound(1))
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeReconnectRequired || rows != nil {
		t.Fatalf("ListAll after the source changed its token = %v, %v, want %q and no rows", rows, err, CodeReconnectRequired)
	}
	if got := in.arrived(); !slices.Equal(got, []string{route, giteaOrgRoute}) {
		t.Errorf("the instance received %q, want page one and its row's owner read alone", got)
	}
}

func TestAListTheReserveHoldsWholeAnswersReserveHeld(t *testing.T) {
	if got := heldCallKind(t); got != KindDeferred {
		t.Errorf("a held call's kind = %v, want %v", got, KindDeferred)
	}
}
