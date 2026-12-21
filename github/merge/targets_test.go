package merge_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/merge"
)

const (
	repoName  = "octo/widgets"
	newName   = "octo/gadgets"
	repoID    = 4242
	queueHead = "5a1c9e0b7d3f2468ace0bdf13579bdf02468ace1"
)

var (
	owner     = forgeapi.Owner{ForgeID: 9, Login: "octo", Kind: forgeapi.OwnerOrg}
	enqueued  = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	widgetRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: repoName, DisplayPath: repoName}
)

// estate is a fake of product p holding repoName, and newName where moved
// is set, both under id repoID, with the token's user.
func estate(t *testing.T, p forgeapi.Product, moved bool) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, p)
	f.SetUser(&githubtest.User{ID: 42, Login: "octo-user", Scopes: []string{"repo"}})
	names := []string{"widgets"}
	if moved {
		names = append(names, "gadgets")
	}
	for _, name := range names {
		f.AddRepo(&githubtest.Repo{ID: repoID, Owner: owner, Name: name, DefaultBranch: "main", Push: true, MergeCommit: true})
	}
	return f
}

// pull is an open pull request number n on main at queueHead.
func pull(n int) *githubtest.PullRequest {
	return &githubtest.PullRequest{Number: n, State: "OPEN", HeadSHA: queueHead, BaseRef: "main", HeadRef: "topic-" + strconv.Itoa(n), Title: "Change " + strconv.Itoa(n)}
}

// documents is the operation name of each document f answered after the
// first n requests.
func documents(t *testing.T, f *githubtest.Fake, n int) []string {
	t.Helper()
	var out []string
	for _, r := range f.Requests()[n:] {
		if r.Route != "POST /graphql" {
			continue
		}
		var body struct {
			OperationName string `json:"operationName"`
		}
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
			t.Fatalf("Setup: a document body that does not decode: %v", err)
		}
		out = append(out, body.OperationName)
	}
	return out
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("err = %v, want a *forgeapi.Error", err)
	}
	return e
}

// The entry's members are GitHub's MergeQueueEntry fields
// (https://docs.github.com/en/graphql/reference/objects#mergequeueentry).
func TestListTargetsAnswersEachNamedPullRequestInOrder(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	estimate := 600
	queued := pull(1)
	queued.MergeQueue = true
	queued.QueueEntry = &githubtest.QueueEntry{
		EnqueuedAt: enqueued, State: "QUEUED", Position: 2, Enqueuer: "merge-bot", EnqueuerType: "Bot",
		HeadCommit: "a1b2", BaseCommit: "c3d4", Estimate: &estimate, Jump: true, Solo: true,
	}
	merged := pull(2)
	merged.State = "MERGED"
	f.Pulls.Add(repoName, queued)
	f.Pulls.Add(repoName, merged)
	f.Pulls.Add(repoName, pull(3))
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{3, 1, 2, 99})
	if err != nil {
		t.Fatalf("ListTargets = %v, want the rows", err)
	}
	if got := documents(t, f, n); !slices.Equal(got, []string{"QueueTargets"}) {
		t.Errorf("sent %v, want one QueueTargets document", got)
	}
	numbers := []int{}
	for _, row := range page.Items {
		numbers = append(numbers, row.PR)
	}
	if !slices.Equal(numbers, []int{3, 1, 2}) || page.Moved != nil || page.Next != "" || page.RepoForgeID != repoID {
		t.Fatalf("ListTargets = rows %v, moved %v, next %q, id %d; want 3, 1, 2 with no move, no continuation, id %d", numbers, page.Moved, page.Next, page.RepoForgeID, repoID)
	}
	open, q, done := page.Items[0], page.Items[1], page.Items[2]
	if open.State != forgeapi.PRStateOpen || open.HeadSHA != queueHead || open.BaseRef != "main" || open.Queue || open.Stack != nil ||
		open.Entry.State != merge.EntryNone || open.Entry.Position != merge.PositionUnknown || open.Entry.EstimatedTimeToMerge != merge.DurationUnknown {
		t.Errorf("row 3 = %+v, want open on main with no entry, no queue and no stack", open)
	}
	want := merge.Entry{
		EnqueuedAt: enqueued, Branch: "main", Enqueuer: "merge-bot", EnqueuerKind: forgeapi.AccountKindBot, HeadCommit: "a1b2", BaseCommit: "c3d4",
		State: merge.EntryWaiting, Position: 2, EstimatedTimeToMerge: 10 * time.Minute, Jump: true, Solo: true,
	}
	if !q.Queue || q.Entry != want {
		t.Errorf("row 1 = queue %v, entry %+v; want queued with %+v", q.Queue, q.Entry, want)
	}
	if done.State != forgeapi.PRStateMerged || done.Entry.State != merge.EntryNone {
		t.Errorf("row 2 = %v with entry %v, want merged with none", done.State, done.Entry.State)
	}
}

// GitHub's MergeQueueEntryState members
// (https://docs.github.com/en/graphql/reference/enums#mergequeueentrystate).
func TestEveryEntryStateMapsToItsMember(t *testing.T) {
	for raw, want := range map[string]merge.EntryState{
		"QUEUED": merge.EntryWaiting, "AWAITING_CHECKS": merge.EntryChecking, "MERGEABLE": merge.EntryMergeable,
		"UNMERGEABLE": merge.EntryUnmergeable, "LOCKED": merge.EntryLocked, "PARKED": merge.EntryUnknown,
	} {
		t.Run(raw, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			pr := pull(1)
			pr.MergeQueue, pr.QueueEntry = true, &githubtest.QueueEntry{EnqueuedAt: enqueued, State: raw, Position: 1, Enqueuer: "octo-user"}
			f.Pulls.Add(repoName, pr)
			page, err := merge.ListTargets(t.Context(), f.Client(t, "ghp_example"), widgetRef, repoID, []int{1})
			if err != nil || len(page.Items) != 1 || page.Items[0].Entry.State != want {
				t.Fatalf("ListTargets = (%+v, %v), want entry state %v", page.Items, err, want)
			}
			if e := page.Items[0].Entry; e.EnqueuerKind != forgeapi.AccountKindUser || e.EstimatedTimeToMerge != merge.DurationUnknown || e.HeadCommit != "" {
				t.Errorf("entry = %+v, want a user enqueuer and no estimate or commits", e)
			}
		})
	}
}

func TestListTargetsSendsOneDocumentPer25PullRequests(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	prs := make([]int, 0, 51)
	for n := 1; n <= 51; n++ {
		f.Pulls.Add(repoName, pull(n))
		prs = append(prs, n)
	}
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, prs)
	if err != nil || len(page.Items) != 51 || page.Items[50].PR != 51 {
		t.Fatalf("ListTargets = (%d rows, %v), want 51", len(page.Items), err)
	}
	if got := documents(t, f, n); len(got) != 3 {
		t.Errorf("sent %v, want three QueueTargets documents", got)
	}
}

func TestListTargetsRefusesABadInputBeforeAnyRequest(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	c := f.Client(t, "ghp_example")
	for name, test := range map[string]struct {
		prs []int
		id  int64
	}{
		"zero_id":         {id: 0, prs: []int{1}},
		"zero_number":     {id: repoID, prs: []int{0}},
		"negative_number": {id: repoID, prs: []int{-3}},
		"repeated_number": {id: repoID, prs: []int{4, 4}},
	} {
		t.Run(name, func(t *testing.T) {
			n := len(f.Requests())
			_, err := merge.ListTargets(t.Context(), c, widgetRef, test.id, test.prs)
			if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("ListTargets = %v, want request_invalid", err)
			}
			if sent := len(f.Requests()) - n; sent != 0 {
				t.Errorf("sent %d requests, want none", sent)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		n := len(f.Requests())
		page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, nil)
		if err != nil || page.Items == nil || len(page.Items) != 0 {
			t.Errorf("ListTargets(nil) = (%+v, %v), want an empty page", page, err)
		}
		if sent := len(f.Requests()) - n; sent != 0 {
			t.Errorf("sent %d requests, want none", sent)
		}
	})
}

// A null alias with an error other than NOT_FOUND is not evidence the pull
// request is gone, so the call fails with no rows.
func TestListTargetsFailsOnAnyOtherAliasError(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, pull(1))
	f.Pulls.Add(repoName, pull(2))
	f.Merge.FailAlias(repoName, 2, "FORBIDDEN", "Resource not accessible by integration")
	page, err := merge.ListTargets(t.Context(), f.Client(t, "ghp_example"), widgetRef, repoID, []int{1, 2})
	if e := asError(t, err); e.Kind != forgeapi.KindForbidden || len(page.Items) != 0 {
		t.Errorf("ListTargets = (%d rows, %v), want forbidden with no rows", len(page.Items), err)
	}
}

// A rename keeps the repository's id: the page answers Moved and its later
// documents address the new home. Another id at the address, or yet
// another repository on a later document, fails the call.
func TestListTargetsComparesTheRepositoryOnEveryDocument(t *testing.T) {
	prs := make([]int, 0, 26)
	for n := 1; n <= 26; n++ {
		prs = append(prs, n)
	}
	seed := func(f *githubtest.Fake, names ...string) {
		for _, name := range names {
			for _, n := range prs {
				f.Pulls.Add(name, pull(n))
			}
		}
	}
	t.Run("renamed_before_the_call", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, true)
		seed(f, newName)
		f.Merge.MoveAfter(repoName, newName, 0)
		page, err := merge.ListTargets(t.Context(), f.Client(t, "ghp_example"), widgetRef, repoID, prs)
		if err != nil || len(page.Items) != 26 || page.Moved == nil || page.Moved.ForgeID != repoID || page.Moved.To == nil || page.Moved.To.Ref.Selector != newName {
			t.Fatalf("ListTargets = (%d rows, moved %+v, %v), want 26 rows moved to %s", len(page.Items), page.Moved, err, newName)
		}
	})
	t.Run("case_only", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, false)
		seed(f, repoName)
		f.Merge.MoveAfter("Octo/Widgets", repoName, 0)
		ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "Octo/Widgets", DisplayPath: "Octo/Widgets"}
		page, err := merge.ListTargets(t.Context(), f.Client(t, "ghp_example"), ref, repoID, prs[:1])
		if err != nil || len(page.Items) != 1 || page.Moved != nil {
			t.Errorf("ListTargets = (%d rows, moved %+v, %v), want the row and no move", len(page.Items), page.Moved, err)
		}
	})
	for name, test := range map[string]func(f *githubtest.Fake){
		"replaced_before_the_call":      func(f *githubtest.Fake) { f.Merge.ReplaceAfter(repoName, 777, 0) },
		"replaced_between_documents":    func(f *githubtest.Fake) { f.Merge.ReplaceAfter(repoName, 777, 1) },
		"renamed_again_between_the_two": func(f *githubtest.Fake) { f.Merge.MoveAfter(repoName, newName, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, true)
			seed(f, repoName, newName)
			test(f)
			page, err := merge.ListTargets(t.Context(), f.Client(t, "ghp_example"), widgetRef, repoID, prs)
			e := asError(t, err)
			if e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale || len(page.Items) != 0 {
				t.Errorf("ListTargets = (%d rows, %v), want moved, repo_ref_stale and no rows", len(page.Items), err)
			}
		})
	}
	t.Run("replacement_names_the_stored_id", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, false)
		seed(f, repoName)
		f.Merge.ReplaceAfter(repoName, 777, 0)
		_, err := merge.ListTargets(t.Context(), f.Client(t, "ghp_example"), widgetRef, repoID, prs[:1])
		if e := asError(t, err); e.Moved == nil || e.Moved.ForgeID != repoID || e.Moved.To != nil {
			t.Errorf("ListTargets = %v, want the stored id and no new home", err)
		}
	})
}

// stacked adds a stack of size open pull requests 1 to size on main, the
// bottom's base branch queued where queue is set, and answers the fake.
func stacked(t *testing.T, f *githubtest.Fake, repo string, size int, queue bool) {
	t.Helper()
	for p := 1; p <= size; p++ {
		pr := pull(p)
		pr.Stack, pr.StackPosition, pr.HeadSHA = 1, p, "head-"+strconv.Itoa(p)
		if p > 1 {
			pr.BaseRef = "topic-" + strconv.Itoa(p-1)
		}
		pr.MergeQueue = p == 1 && queue
		f.Pulls.Add(repo, pr)
	}
}

// A stack whose first 10 entries leave out a pull request below the target
// is read again whole, so the row carries every pull request below the
// target, bottom first, and the bottom one's queue.
func TestAStackOfElevenIsReadWhole(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	stacked(t, f, repoName, 11, true)
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{11})
	if err != nil || len(page.Items) != 1 || page.Items[0].Stack == nil {
		t.Fatalf("ListTargets = (%+v, %v), want one stacked row", page.Items, err)
	}
	if got := documents(t, f, n); !slices.Equal(got, []string{"QueueTargets", "QueueStackPage"}) {
		t.Errorf("sent %v, want the targets document and one stack page", got)
	}
	row := page.Items[0]
	s := row.Stack
	wantNumbers, wantHeads := []int{}, []string{}
	for p := 1; p <= 10; p++ {
		wantNumbers, wantHeads = append(wantNumbers, p), append(wantHeads, "head-"+strconv.Itoa(p))
	}
	if !s.Readable || s.Trunk != "main" || !slices.Equal(s.MergesWith, wantNumbers) || !slices.Equal(s.Heads, wantHeads) || s.Armed {
		t.Errorf("stack = %+v, want readable on main with 1 to 10 below and no arm", s)
	}
	if !row.Queue || row.BaseRef != "topic-10" {
		t.Errorf("row = queue %v, base %q; want the trunk's queue and its own base", row.Queue, row.BaseRef)
	}
}

// stackRead is a QueueStackPage answer on main placing the target at
// position own, members[i] at position i+1 with head "head-" and its
// number, the bottom one queued; a nil members answers no stack.
func stackRead(own int, members []int) string {
	stack := `"stackEntry":null,"stack":null`
	if members != nil {
		nodes := make([]string, 0, len(members))
		for i, n := range members {
			nodes = append(nodes, `{"position":`+strconv.Itoa(i+1)+`,"pullRequest":{"number":`+strconv.Itoa(n)+`,"state":"OPEN","headRefOid":"head-`+strconv.Itoa(n)+`","isMergeQueueEnabled":`+strconv.FormatBool(i == 0)+`}}`)
		}
		stack = `"stackEntry":{"position":` + strconv.Itoa(own) + `},"stack":{"baseRefName":"main","entries":{"nodes":[` + strings.Join(nodes, ",") + `]}}`
	}
	return `{"data":{"repository":{"databaseId":` + strconv.Itoa(repoID) + `,"nameWithOwner":"` + repoName + `","pullRequest":{` + stack + `}}}}`
}

// The stack read again is one read at one moment: its own entry, trunk
// and members are used alone, never joined to the first document's 10, so
// a member replaced between the two documents with every position and the
// stack's length kept is the second read's, and a pull request gone from
// its stack by then leaves the first read's members for display only.
func TestAStackReadAgainIsReadAtOneMoment(t *testing.T) {
	for _, test := range []struct {
		name     string
		members  []int
		want     []int
		readable bool
	}{
		{"a_member_replaced", []int{1, 2, 30, 4, 5, 6, 7, 8, 9, 10, 11}, []int{1, 2, 30, 4, 5, 6, 7, 8, 9, 10}, true},
		{"no_longer_stacked", nil, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			stacked(t, f, repoName, 11, true)
			f.AnswerDocument("QueueStackPage", http.StatusOK, stackRead(11, test.members))
			c := f.Client(t, "ghp_example")
			n := len(f.Requests())
			page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{11})
			if err != nil || len(page.Items) != 1 || page.Items[0].Stack == nil {
				t.Fatalf("ListTargets = (%+v, %v), want one stacked row", page.Items, err)
			}
			wantHeads := make([]string, 0, len(test.want))
			for _, m := range test.want {
				wantHeads = append(wantHeads, "head-"+strconv.Itoa(m))
			}
			if s := page.Items[0].Stack; s.Readable != test.readable || s.Trunk != "main" || !slices.Equal(s.MergesWith, test.want) || !slices.Equal(s.Heads, wantHeads) {
				t.Errorf("stack = %+v, want readable %v on main with %v below", s, test.readable, test.want)
			}
			if got := documents(t, f, n); !slices.Equal(got, []string{"QueueTargets", "QueueStackPage"}) {
				t.Errorf("sent %v, want the targets document and one stack read", got)
			}
			for _, r := range f.Requests()[n:] {
				if strings.Contains(r.Body, `"QueueStackPage"`) && (strings.Contains(r.Body, `"cursor"`) || !strings.Contains(r.Body, `"number":11`)) {
					t.Errorf("stack read sent %s, want pull request 11 and no cursor", r.Body)
				}
			}
		})
	}
}

// A stack whose first 10 entries show every pull request below the target
// is read from that document alone, though the stack goes on past them.
func TestAStackWhoseFirstEntriesHoldWhatIsBelowIsReadOnce(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	stacked(t, f, repoName, 11, true)
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{5})
	if err != nil || len(page.Items) != 1 || page.Items[0].Stack == nil {
		t.Fatalf("ListTargets = (%+v, %v), want one stacked row", page.Items, err)
	}
	if s := page.Items[0].Stack; !s.Readable || !slices.Equal(s.MergesWith, []int{1, 2, 3, 4}) {
		t.Errorf("stack = %+v, want readable with 1 to 4 below", s)
	}
	if got := documents(t, f, n); !slices.Equal(got, []string{"QueueTargets"}) {
		t.Errorf("sent %v, want the targets document alone", got)
	}
}

// One read again holds a stack's first 100 entries, so a target past them
// is display only, as a write's target read refuses it.
func TestAStackWhoseOwnEntryLiesPastTheFirst100IsDisplayOnly(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	stacked(t, f, repoName, 102, false)
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	target, err := merge.ReadTarget(t.Context(), c, widgetRef, 102)
	if err != nil || target.Stack == nil {
		t.Fatalf("ReadTarget = (%+v, %v), want a stacked target", target, err)
	}
	if s := target.Stack; s.Readable || len(s.MergesWith) != 100 {
		t.Errorf("stack = readable %v with %d below, want display only with the 100 read", s.Readable, len(s.MergesWith))
	}
	if got := documents(t, f, n); !slices.Equal(got, []string{"QueueTarget", "QueueStackPage"}) {
		t.Errorf("sent %v, want the target document and one stack read", got)
	}
}

func TestAStackWithAnUnreadMemberIsDisplayOnly(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	stacked(t, f, repoName, 3, false)
	f.Merge.HideInStack(repoName, 2)
	target, err := merge.ReadTarget(t.Context(), f.Client(t, "ghp_example"), widgetRef, 3)
	if err != nil || target.Stack == nil {
		t.Fatalf("ReadTarget = (%+v, %v), want a stacked target", target, err)
	}
	if s := target.Stack; s.Readable || !slices.Equal(s.MergesWith, []int{1}) || !slices.Equal(s.Heads, []string{"head-1"}) {
		t.Errorf("stack = %+v, want display-only with only #1 read", s)
	}
}

// autoMergeRequest(includeStack: true) answers the request covering the
// pull request, set on one above it
// (https://docs.github.com/en/graphql/reference/objects#pullrequest).
func TestAStackArmSetAboveNamesItsPullRequest(t *testing.T) {
	for name, armed := range map[string]int{"none": 0, "above": 3, "own": 2} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			for p := 1; p <= 3; p++ {
				pr := pull(p)
				pr.Stack, pr.StackPosition, pr.HeadSHA, pr.AutoMerge = 1, p, "head-"+strconv.Itoa(p), p == armed
				f.Pulls.Add(repoName, pr)
			}
			target, err := merge.ReadTarget(t.Context(), f.Client(t, "ghp_example"), widgetRef, 2)
			if err != nil || target.Stack == nil {
				t.Fatalf("ReadTarget = (%+v, %v), want a stacked target", target, err)
			}
			if s := target.Stack; s.Armed != (armed != 0) || s.ArmedBy != armed {
				t.Errorf("stack = armed %v by %d, want armed by %d", s.Armed, s.ArmedBy, armed)
			}
		})
	}
}

// A repository renamed before the call answers a list with its move and
// the whole stack, and refuses a single read.
func TestARenamedRepositoryWithAStackOfEleven(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, true)
	stacked(t, f, newName, 11, false)
	f.Merge.MoveAfter(repoName, newName, 0)
	c := f.Client(t, "ghp_example")
	page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{11})
	if err != nil || page.Moved == nil || len(page.Items) != 1 || page.Items[0].Stack == nil || len(page.Items[0].Stack.MergesWith) != 10 || !page.Items[0].Stack.Readable {
		t.Fatalf("ListTargets = (%+v, %v), want the move and the whole stack", page, err)
	}
	_, err = merge.ReadTarget(t.Context(), c, widgetRef, 11)
	if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale || e.Moved == nil || e.Moved.To == nil || e.Moved.To.Ref.Selector != newName {
		t.Errorf("ReadTarget = %v, want moved to %s", err, newName)
	}
}

func TestReadTargetAnswers(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, pull(5))
	c := f.Client(t, "ghp_example")
	t.Run("open", func(t *testing.T) {
		target, err := merge.ReadTarget(t.Context(), c, widgetRef, 5)
		if err != nil || target.PR != 5 || target.State != forgeapi.PRStateOpen || target.HeadSHA != queueHead || target.Entry.State != merge.EntryNone {
			t.Errorf("ReadTarget = (%+v, %v), want #5 open with no entry", target, err)
		}
	})
	t.Run("no_such_number", func(t *testing.T) {
		_, err := merge.ReadTarget(t.Context(), c, widgetRef, 99)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeRepoOrPRNotVisible {
			t.Errorf("ReadTarget = %v, want not found, repo_or_pr_not_visible", err)
		}
	})
	t.Run("not_positive", func(t *testing.T) {
		n := len(f.Requests())
		_, err := merge.ReadTarget(t.Context(), c, widgetRef, 0)
		if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || len(f.Requests()) != n {
			t.Errorf("ReadTarget = %v, want request_invalid with nothing sent", err)
		}
	})
	t.Run("case_only", func(t *testing.T) {
		f.Merge.MoveAfter("Octo/Widgets", repoName, 0)
		ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "Octo/Widgets", DisplayPath: "Octo/Widgets"}
		if _, err := merge.ReadTarget(t.Context(), c, ref, 5); err != nil {
			t.Errorf("ReadTarget = %v, want the target: a name differing in case alone is no move", err)
		}
	})
}

// The configuration's members are GitHub's MergeQueueConfiguration fields,
// its times in minutes
// (https://docs.github.com/en/graphql/reference/objects#mergequeueconfiguration).
func TestReadQueueAnswersTheBranchQueue(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	next := 900
	f.Merge.SetQueue(repoName, "main", &githubtest.Queue{NextEstimate: &next, Config: &githubtest.QueueConfig{
		MergeMethod: "SQUASH", MergingStrategy: "HEADGREEN", CheckResponseTimeout: 60, MinimumEntriesToMergeWaitTime: 5,
		MaximumEntriesToBuild: 5, MaximumEntriesToMerge: 3, MinimumEntriesToMerge: 1,
	}})
	c := f.Client(t, "ghp_example")
	for _, branch := range []string{"main", ""} {
		q, ok, err := merge.ReadQueue(t.Context(), c, widgetRef, branch)
		want := merge.QueueConfig{
			MergeMethod: "squash", MergingStrategy: merge.MergingHeadGreen, CheckResponseTimeout: time.Hour, MinimumEntriesToMergeWaitTime: 5 * time.Minute,
			MaximumEntriesToBuild: 5, MaximumEntriesToMerge: 3, MinimumEntriesToMerge: 1,
		}
		if err != nil || !ok || q.Config == nil || *q.Config != want || q.NextEntryEstimatedTimeToMerge != 15*time.Minute || q.URL == "" {
			t.Errorf("ReadQueue(%q) = (%+v, %v, %v), want %+v and a 15 minute estimate", branch, q, ok, err, want)
		}
	}
	if q, ok, err := merge.ReadQueue(t.Context(), c, widgetRef, "release"); err != nil || ok || q.Config != nil {
		t.Errorf("ReadQueue(release) = (%+v, %v, %v), want no queue", q, ok, err)
	}
	f.Merge.SetQueue(repoName, "odd", &githubtest.Queue{Config: &githubtest.QueueConfig{MergeMethod: "FAST_FORWARD", MergingStrategy: "BESTGREEN"}})
	if q, ok, err := merge.ReadQueue(t.Context(), c, widgetRef, "odd"); err != nil || !ok || q.Config == nil || q.Config.MergeMethod != "" || q.Config.MergingStrategy != merge.MergingUnknown {
		t.Errorf("ReadQueue(odd) = (%+v, %v, %v), want no method and MergingUnknown for members outside GitHub's enums", q.Config, ok, err)
	}
	f.Merge.SetQueue(repoName, "bare", &githubtest.Queue{})
	if q, ok, err := merge.ReadQueue(t.Context(), c, widgetRef, "bare"); err != nil || !ok || q.Config != nil || q.NextEntryEstimatedTimeToMerge != merge.DurationUnknown {
		t.Errorf("ReadQueue(bare) = (%+v, %v, %v), want a queue with no configuration or estimate", q, ok, err)
	}
}

// GHES defines the merge queue from 3.19 and no stack
// (https://docs.github.com/public/ghes-3.19/schema.docs-enterprise.graphql).
func TestGHESReadsTheQueueFrom319WithoutAStack(t *testing.T) {
	t.Run("3.20", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGHES, false)
		pr := pull(4)
		pr.MergeQueue, pr.Stack, pr.StackPosition = true, 1, 1
		pr.QueueEntry = &githubtest.QueueEntry{EnqueuedAt: enqueued, State: "AWAITING_CHECKS", Position: 1, Enqueuer: "octo-user"}
		f.Pulls.Add(repoName, pr)
		c := f.Client(t, "ghp_example")
		n := len(f.Requests())
		page, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{4})
		if err != nil || len(page.Items) != 1 || page.Items[0].Stack != nil || page.Items[0].Entry.State != merge.EntryChecking {
			t.Fatalf("ListTargets = (%+v, %v), want the entry and no stack", page.Items, err)
		}
		if got := documents(t, f, n); !slices.Equal(got, []string{"QueueTargetsEnterprise"}) {
			t.Errorf("sent %v, want the Enterprise document alone", got)
		}
		if s, _ := merge.Offered(c, merge.FeatureQueue); s != forgeapi.SupportYes {
			t.Errorf("Offered(queue) = %v, want yes", s)
		}
		if s, _ := merge.Offered(c, merge.FeatureStack); s != forgeapi.SupportNo {
			t.Errorf("Offered(stack) = %v, want no", s)
		}
	})
	t.Run("3.18", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGHES, false)
		f.SetInstalledVersion("3.18.4")
		c := f.Client(t, "ghp_example")
		if s, ev := merge.Offered(c, merge.FeatureQueue); s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata {
			t.Errorf("Offered before the version read = (%v, %+v), want unknown", s, ev)
		}
		n := len(f.Requests())
		for name, run := range map[string]func() error{
			"ListTargets": func() error { _, err := merge.ListTargets(t.Context(), c, widgetRef, repoID, []int{1}); return err },
			"ReadTarget":  func() error { _, err := merge.ReadTarget(t.Context(), c, widgetRef, 1); return err },
			"ReadQueue":   func() error { _, _, err := merge.ReadQueue(t.Context(), c, widgetRef, ""); return err },
		} {
			e := asError(t, run())
			if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != "3.19" {
				t.Errorf("%s = (%v, %q, floor %q), want unsupported below 3.19", name, e.Kind, e.Code, e.Evidence.Floor)
			}
		}
		if got := documents(t, f, n); len(got) != 0 {
			t.Errorf("sent %v, want no document", got)
		}
		if s, _ := merge.Offered(c, merge.FeatureQueue); s != forgeapi.SupportNo {
			t.Errorf("Offered(queue) after the read = %v, want no", s)
		}
	})
}

func TestGitHubComOffersTheQueueAndTheStack(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	c := f.Client(t, "ghp_example")
	for _, feature := range []merge.Feature{merge.FeatureQueue, merge.FeatureStack} {
		if s, _ := merge.Offered(c, feature); s != forgeapi.SupportYes {
			t.Errorf("Offered(%d) = %v, want yes", feature, s)
		}
	}
	for _, feature := range []merge.Feature{merge.FeatureUnknown, merge.FeatureStack + 1} {
		if s, ev := merge.Offered(c, feature); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
			t.Errorf("Offered(%d) = (%v, %+v), want unknown, no feature named", feature, s, ev)
		}
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("Offered sent %d requests, want none", n)
	}
}
