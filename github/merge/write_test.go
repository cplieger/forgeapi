package merge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/merge"
)

const asyncRoute = "PUT /repos/octo/widgets/pulls/1/merge-async"

// sentCall is one request after the first n: a document's operation name
// and variables, or a REST route with its body.
type sentCall struct {
	vars map[string]any
	body map[string]any
	name string
}

// sentAfter is every request after the first n, without the connection's
// own first reads, GitHub's GET /versions and GHES's GET /meta.
func sentAfter(t *testing.T, f *githubtest.Fake, n int) []sentCall {
	t.Helper()
	var out []sentCall
	for _, r := range f.Requests()[n:] {
		if r.Route == "GET /versions" || r.Route == "GET /meta" {
			continue
		}
		if r.Route != "POST /graphql" {
			c := sentCall{name: r.Route}
			if r.Body != "" {
				if err := json.Unmarshal([]byte(r.Body), &c.body); err != nil {
					t.Fatalf("Setup: a REST body that does not decode: %v", err)
				}
			}
			out = append(out, c)
			continue
		}
		var doc struct {
			Variables     map[string]any `json:"variables"`
			OperationName string         `json:"operationName"`
		}
		if err := json.Unmarshal([]byte(r.Body), &doc); err != nil {
			t.Fatalf("Setup: a document body that does not decode: %v", err)
		}
		out = append(out, sentCall{name: doc.OperationName, vars: doc.Variables})
	}
	return out
}

func names(calls []sentCall) []string {
	out := make([]string, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.name)
	}
	return out
}

// queued is an open pull request 1 on main at queueHead, whose branch a
// merge queue takes.
func queued() *githubtest.PullRequest {
	pr := pull(1)
	pr.MergeQueue = true
	return pr
}

func queueRequest() merge.Request {
	return merge.Request{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main", Queue: true}
}

// The queue row of the write table: merge-async with merge_action
// merge_queue, bypass_rules false and no merge_method, which GitHub takes
// "Only ... for direct merges"
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#merge-a-pull-request-asynchronously).
func TestMergeOntoAQueueAsksGitHubToJoinItAndReadsTheEntry(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, queued())
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	out, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest())
	if err != nil || out.State != merge.OutcomeAccepted || out.Ticket == "" || !out.Attributed {
		t.Fatalf("Merge = (%+v, %v), want accepted with a ticket", out, err)
	}
	sent := sentAfter(t, f, n)
	if got := names(sent); !slices.Equal(got, []string{"QueueAction", asyncRoute}) {
		t.Fatalf("sent %v, want the target read and merge-async", got)
	}
	body := sent[1].body
	if body["merge_action"] != "merge_queue" || body["bypass_rules"] != false || body["sha"] != queueHead {
		t.Errorf("merge-async body = %v, want merge_queue, bypass_rules false and the head", body)
	}
	if _, ok := body["merge_method"]; ok {
		t.Errorf("merge-async body = %v, want no merge_method onto a queue", body)
	}
	if v := sent[0].vars; v["owner"] != "octo" || v["name"] != "widgets" || v["number"] != float64(1) {
		t.Errorf("target read variables = %v, want the repository and the number", v)
	}
	st, err := merge.Status(t.Context(), c, widgetRef, 1, repoID, out.Ticket)
	if err != nil || st.State != merge.OutcomeEnqueued || st.Entry.State != merge.EntryWaiting || st.Entry.Branch != "main" || st.Entry.Position != 1 {
		t.Fatalf("Status = (%+v, %v), want enqueued at position 1 on main", st, err)
	}
	if st.Observed != forgeapi.PRStateOpen || !st.Attributed {
		t.Errorf("Status = observed %v, attributed %v; want open and attributed", st.Observed, st.Attributed)
	}
}

// A queued merge's ticket is read on every call: the result route, then the
// entry, whose absence falls through to the pull request's own state
// ("An enqueued result is final ... and does not mean the pull request has
// merged", the result route's description).
func TestStatusReadsThroughAnEnqueuedResultToThePullRequest(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, queued())
	c := f.Client(t, "ghp_example")
	out, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest())
	if err != nil || out.Ticket == "" {
		t.Fatalf("Merge = (%+v, %v), want a ticket", out, err)
	}
	merged := queued()
	merged.State, merged.MergeRequest, merged.MergeResult = "MERGED", f.Pulls.Get(repoName, 1).MergeRequest, "enqueued"
	f.Pulls.Set(repoName, merged)
	n := len(f.Requests())
	st, err := merge.Status(t.Context(), c, widgetRef, 1, repoID, out.Ticket)
	if err != nil || st.State != merge.OutcomeMerged || st.Attributed || st.Observed != forgeapi.PRStateMerged {
		t.Fatalf("Status = (%+v, %v), want merged, not attributed, observed merged", st, err)
	}
	if got := names(sentAfter(t, f, n)); !slices.Equal(got, []string{"GET /repos/octo/widgets/pulls/1/merge-async/" + merged.MergeRequest, "QueueState"}) {
		t.Errorf("sent %v, want the result route and the state read", got)
	}
}

func TestStatusWithoutATicketObservesThePullRequest(t *testing.T) {
	for name, test := range map[string]struct {
		set   func(*githubtest.PullRequest)
		state merge.OutcomeState
		seen  forgeapi.PRState
	}{
		"merged": {set: func(p *githubtest.PullRequest) { p.State = "MERGED" }, state: merge.OutcomeMerged, seen: forgeapi.PRStateMerged},
		"enqueued": {set: func(p *githubtest.PullRequest) {
			p.QueueEntry = &githubtest.QueueEntry{State: "MERGEABLE", Position: 3, EnqueuedAt: enqueued}
		}, state: merge.OutcomeEnqueued, seen: forgeapi.PRStateOpen},
		"armed":      {set: func(p *githubtest.PullRequest) { p.AutoMerge = true }, state: merge.OutcomeArmed, seen: forgeapi.PRStateOpen},
		"open":       {set: func(*githubtest.PullRequest) {}, state: merge.OutcomeNotQueued, seen: forgeapi.PRStateOpen},
		"closed":     {set: func(p *githubtest.PullRequest) { p.State = "CLOSED" }, state: merge.OutcomeNotQueued, seen: forgeapi.PRStateClosed},
		"closedArmd": {set: func(p *githubtest.PullRequest) { p.State, p.AutoMerge = "CLOSED", true }, state: merge.OutcomeNotQueued, seen: forgeapi.PRStateClosed},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			pr := queued()
			test.set(pr)
			f.Pulls.Add(repoName, pr)
			st, err := merge.Status(t.Context(), f.Client(t, "ghp_example"), widgetRef, 1, repoID, "")
			if err != nil || st.State != test.state || st.Observed != test.seen || st.Attributed {
				t.Fatalf("Status = (%+v, %v), want %v observed %v", st, err, test.state, test.seen)
			}
			if test.state == merge.OutcomeEnqueued && (st.Entry.Position != 3 || st.Entry.State != merge.EntryMergeable) {
				t.Errorf("entry = %+v, want position 3, mergeable", st.Entry)
			}
		})
	}
}

func TestStatusRefusesATicketNotMintedForThisCallBeforeAnyRequest(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, queued())
	other := pull(2)
	other.MergeQueue = true
	f.Pulls.Add(repoName, other)
	c := f.Client(t, "ghp_example")
	out, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest())
	if err != nil || out.Ticket == "" {
		t.Fatalf("Merge = (%+v, %v), want a ticket", out, err)
	}
	for name, run := range map[string]func() error{
		"another_pull":       func() error { _, err := merge.Status(t.Context(), c, widgetRef, 2, repoID, out.Ticket); return err },
		"another_repository": func() error { _, err := merge.Status(t.Context(), c, widgetRef, 1, repoID+1, out.Ticket); return err },
		"not_a_ticket":       func() error { _, err := merge.Status(t.Context(), c, widgetRef, 1, repoID, "mt1.own.1"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			n := len(f.Requests())
			if e := asError(t, run()); e.Code != forgeapi.CodeCursorInvalid {
				t.Errorf("Status = %v, want cursor_invalid", e)
			}
			if sent := len(f.Requests()) - n; sent != 0 {
				t.Errorf("sent %d requests, want none", sent)
			}
		})
	}
}

// What the read finds outranks the write: each refusal is answered after
// the one target read, before any write.
func TestMergeRefusesWhatItsReadFoundBeforeAnyWrite(t *testing.T) {
	for name, test := range map[string]struct {
		set  func(*githubtest.PullRequest)
		req  func(*merge.Request)
		code string
		want merge.OutcomeState
	}{
		"merged":       {set: func(p *githubtest.PullRequest) { p.State = "MERGED" }, want: merge.OutcomeMerged},
		"closed":       {set: func(p *githubtest.PullRequest) { p.State = "CLOSED" }, code: forgeapi.CodeNotMergeable, want: merge.OutcomeRefused},
		"direct":       {set: func(p *githubtest.PullRequest) { p.MergeQueue = false }, code: forgeapi.CodeCapabilityUnsupported, want: merge.OutcomeRefused},
		"stale_head":   {set: func(p *githubtest.PullRequest) { p.HeadSHA = "0000000000000000000000000000000000000001" }, code: forgeapi.CodeStaleHead, want: merge.OutcomeRefused},
		"retargeted":   {set: func(p *githubtest.PullRequest) { p.BaseRef = "release" }, code: forgeapi.CodeMergeTargetChanged, want: merge.OutcomeRefused},
		"queue_off":    {req: func(r *merge.Request) { r.Queue = false }, code: forgeapi.CodeMergePathChanged, want: merge.OutcomeRefused},
		"stack_appear": {req: func(r *merge.Request) { r.Trunk, r.MergesWith, r.MergesWithHeads = "main", []int{7}, []string{"aa"} }, code: forgeapi.CodeMergesWithChanged, want: merge.OutcomeRefused},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			pr := queued()
			if test.set != nil {
				test.set(pr)
			}
			f.Pulls.Add(repoName, pr)
			req := queueRequest()
			if test.req != nil {
				test.req(&req)
			}
			c := f.Client(t, "ghp_example")
			n := len(f.Requests())
			out, err := merge.Merge(t.Context(), c, widgetRef, 1, req)
			if err != nil || out.State != test.want {
				t.Fatalf("Merge = (%+v, %v), want %v", out, err, test.want)
			}
			if test.code != "" && (out.Refusal == nil || out.Refusal.Code != test.code) {
				t.Errorf("refusal = %+v, want %s", out.Refusal, test.code)
			}
			if got := names(sentAfter(t, f, n)); !slices.Equal(got, []string{"QueueAction"}) {
				t.Errorf("sent %v, want the target read alone", got)
			}
		})
	}
}

func TestMergeRefusesABadRequestBeforeAnyRequest(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, queued())
	c := f.Client(t, "ghp_example")
	for name, test := range map[string]struct {
		req  func(*merge.Request)
		code string
	}{
		"no_id":          {req: func(r *merge.Request) { r.RepoForgeID = 0 }, code: forgeapi.CodeRequestInvalid},
		"no_head":        {req: func(r *merge.Request) { r.HeadSHA = "" }, code: forgeapi.CodeRequestInvalid},
		"no_base":        {req: func(r *merge.Request) { r.BaseRef = "" }, code: forgeapi.CodeRequestInvalid},
		"strategy_queue": {req: func(r *merge.Request) { r.Strategy = "squash" }, code: forgeapi.CodeStrategyNotAllowed},
		"intent_queue":   {req: func(r *merge.Request) { r.Intent = forgeapi.IntentSquash }, code: forgeapi.CodeStrategyNotAllowed},
		"bad_strategy":   {req: func(r *merge.Request) { r.Strategy, r.AutoMerge, r.ArmLatestHead = "fast-forward", true, true }, code: forgeapi.CodeStrategyNotAllowed},
		"strict_arm":     {req: func(r *merge.Request) { r.AutoMerge = true }, code: forgeapi.CodeRequestInvalid},
		"self_in_stack":  {req: func(r *merge.Request) { r.Trunk, r.MergesWith, r.MergesWithHeads = "main", []int{1}, []string{"aa"} }, code: forgeapi.CodeRequestInvalid},
		"repeated_below": {req: func(r *merge.Request) {
			r.Trunk, r.MergesWith, r.MergesWithHeads = "main", []int{2, 2}, []string{"aa", "bb"}
		}, code: forgeapi.CodeRequestInvalid},
		"heads_short": {req: func(r *merge.Request) { r.Trunk, r.MergesWith = "main", []int{2} }, code: forgeapi.CodeRequestInvalid},
		"jump_arm":    {req: func(r *merge.Request) { r.Jump, r.AutoMerge, r.ArmLatestHead = true, true, true }, code: forgeapi.CodeRequestInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			req := queueRequest()
			test.req(&req)
			n := len(f.Requests())
			_, err := merge.Merge(t.Context(), c, widgetRef, 1, req)
			if e := asError(t, err); e.Code != test.code {
				t.Errorf("Merge = %v, want %s", err, test.code)
			}
			if sent := len(f.Requests()) - n; sent != 0 {
				t.Errorf("sent %d requests, want none", sent)
			}
		})
	}
}

// enqueuePullRequest's jump "Add[s] the pull request to the front of the
// queue" (EnqueuePullRequestInput, the public schema), and GHES has no
// merge-async, so it enqueues by the mutation.
func TestAnEnqueueByMutationPinsTheHeadAndAddressesTheNode(t *testing.T) {
	for name, test := range map[string]struct {
		product  forgeapi.Product
		jump     bool
		position int
	}{
		"github.com jump": {product: forgeapi.ProductGitHubCom, jump: true, position: 1},
		"GHES":            {product: forgeapi.ProductGHES, position: 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, test.product, false)
			ahead := pull(9)
			ahead.MergeQueue, ahead.QueueEntry = true, &githubtest.QueueEntry{State: "QUEUED", Position: 1, EnqueuedAt: enqueued}
			f.Pulls.Add(repoName, ahead)
			f.Pulls.Add(repoName, queued())
			c := f.Client(t, "ghp_example")
			req := queueRequest()
			req.Jump = test.jump
			n := len(f.Requests())
			out, err := merge.Merge(t.Context(), c, widgetRef, 1, req)
			if err != nil || out.State != merge.OutcomeEnqueued || !out.Attributed || out.Entry.Position != test.position || out.Entry.Jump != test.jump || out.Entry.Branch != "main" {
				t.Fatalf("Merge = (%+v, %v), want enqueued at %d", out, err, test.position)
			}
			sent := sentAfter(t, f, n)
			if got := names(sent); len(got) != 2 || got[1] != "QueueEnqueue" {
				t.Fatalf("sent %v, want the target read then QueueEnqueue", got)
			}
			v := sent[1].vars
			if v["head"] != queueHead || v["jump"] != test.jump || v["id"] == "" || v["owner"] != nil || v["name"] != nil {
				t.Errorf("enqueue variables = %v, want the node id, the head and jump, and no repository", v)
			}
		})
	}
}

// enablePullRequestAutoMerge defaults an omitted method to MERGE and
// ignores it on a queue (EnablePullRequestAutoMergeInput, the public
// schema), so the arm always sends the method the person confirmed.
func TestAnArmSendsTheConfirmedMethodAndReadsItsPayload(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	pr := queued()
	pr.MergeState = "BLOCKED"
	f.Pulls.Add(repoName, pr)
	c := f.Client(t, "ghp_example")
	req := queueRequest()
	req.AutoMerge, req.ArmLatestHead = true, true
	n := len(f.Requests())
	out, err := merge.Merge(t.Context(), c, widgetRef, 1, req)
	if err != nil || out.State != merge.OutcomeArmed || !out.Attributed || out.Entry.State != merge.EntryNone {
		t.Fatalf("Merge = (%+v, %v), want armed", out, err)
	}
	sent := sentAfter(t, f, n)
	if got := names(sent); !slices.Equal(got, []string{"QueueAction", "QueueArm"}) {
		t.Fatalf("sent %v, want the target read and QueueArm", got)
	}
	if v := sent[1].vars; v["method"] != "MERGE" || v["head"] != queueHead || v["stack"] != false || v["owner"] != nil {
		t.Errorf("arm variables = %v, want MERGE, the head, no stack and no repository", v)
	}
	t.Run("ready joins the queue now", func(t *testing.T) {
		g := estate(t, forgeapi.ProductGitHubCom, false)
		ready := queued()
		ready.MergeState = "CLEAN"
		g.Pulls.Add(repoName, ready)
		m := len(g.Requests())
		out, err := merge.Merge(t.Context(), g.Client(t, "ghp_example"), widgetRef, 1, req)
		if err != nil || out.State != merge.OutcomeAccepted {
			t.Fatalf("Merge = (%+v, %v), want accepted", out, err)
		}
		if got := names(sentAfter(t, g, m)); !slices.Equal(got, []string{"QueueAction", asyncRoute}) {
			t.Errorf("sent %v, want merge-async onto the queue", got)
		}
	})
	t.Run("several methods at the default intent", func(t *testing.T) {
		g := githubtest.New(t, forgeapi.ProductGitHubCom)
		g.SetUser(&githubtest.User{ID: 42, Login: "octo-user", Scopes: []string{"repo"}})
		g.AddRepo(&githubtest.Repo{ID: repoID, Owner: owner, Name: "widgets", DefaultBranch: "main", Push: true, MergeCommit: true, SquashMerge: true})
		g.Pulls.Add(repoName, pr)
		out, err := merge.Merge(t.Context(), g.Client(t, "ghp_example"), widgetRef, 1, req)
		if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeStrategyRequired {
			t.Fatalf("Merge = (%+v, %v), want strategy_required", out, err)
		}
	})
}

// A stack whose trunk has no queue merges directly with merge_action
// default and the method, the whole downstack read in one document of 100
// entries and never paged.
func TestAStackedDirectMergeIsPinnedToItsDownstack(t *testing.T) {
	stack := func(t *testing.T) (*githubtest.Fake, *forgeapi.Client) {
		f := estate(t, forgeapi.ProductGitHubCom, false)
		stacked(t, f, repoName, 3, false)
		return f, f.Client(t, "ghp_example")
	}
	f, c := stack(t)
	req := merge.Request{RepoForgeID: repoID, HeadSHA: "head-3", BaseRef: "topic-2", Trunk: "main", MergesWith: []int{1, 2}, MergesWithHeads: []string{"head-1", "head-2"}}
	n := len(f.Requests())
	out, err := merge.Merge(t.Context(), c, widgetRef, 3, req)
	if err != nil || out.State != merge.OutcomeAccepted {
		t.Fatalf("Merge = (%+v, %v), want accepted", out, err)
	}
	sent := sentAfter(t, f, n)
	if got := names(sent); !slices.Equal(got, []string{"QueueAction", "PUT /repos/octo/widgets/pulls/3/merge-async"}) {
		t.Fatalf("sent %v, want the target read and merge-async", got)
	}
	if b := sent[1].body; b["merge_action"] != "default" || b["merge_method"] != "merge" || b["bypass_rules"] != false {
		t.Errorf("merge-async body = %v, want default with merge", b)
	}
	for name, change := range map[string]func(*merge.Request){
		"reordered":   func(r *merge.Request) { r.MergesWith, r.MergesWithHeads = []int{2, 1}, []string{"head-2", "head-1"} },
		"member_head": func(r *merge.Request) { r.MergesWithHeads = []string{"head-1", "head-x"} },
		"trunk":       func(r *merge.Request) { r.Trunk = "release" },
		"shrunk":      func(r *merge.Request) { r.MergesWith, r.MergesWithHeads = []int{2}, []string{"head-2"} },
		"no_stack":    func(r *merge.Request) { r.Trunk, r.MergesWith, r.MergesWithHeads = "", nil, nil },
	} {
		t.Run(name, func(t *testing.T) {
			g, c := stack(t)
			r := req
			change(&r)
			n := len(g.Requests())
			out, err := merge.Merge(t.Context(), c, widgetRef, 3, r)
			if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeMergesWithChanged {
				t.Errorf("Merge = (%+v, %v), want merges_with_changed", out, err)
			}
			if got := names(sentAfter(t, g, n)); !slices.Equal(got, []string{"QueueAction"}) {
				t.Errorf("sent %v, want the target read alone", got)
			}
		})
	}
}

// PullRequestStackEntryConnection.nodes and PullRequestStackEntry
// .pullRequest are nullable (the public schema), and "Values of first and
// last must be within 1-100" (GraphQL limits page): a write never pages.
func TestAWriteThatCannotConfirmTheStackSendsNothing(t *testing.T) {
	t.Run("too deep", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, false)
		stacked(t, f, repoName, 102, false)
		c := f.Client(t, "ghp_example")
		with, heads := make([]int, 0, 101), make([]string, 0, 101)
		for p := 1; p <= 101; p++ {
			with, heads = append(with, p), append(heads, "head-"+strconv.Itoa(p))
		}
		n := len(f.Requests())
		out, err := merge.Merge(t.Context(), c, widgetRef, 102, merge.Request{RepoForgeID: repoID, HeadSHA: "head-102", BaseRef: "topic-101", Trunk: "main", MergesWith: with, MergesWithHeads: heads})
		if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeStackTooDeep || out.Refusal.Kind != forgeapi.KindUnsupported {
			t.Fatalf("Merge = (%+v, %v), want stack_too_deep", out, err)
		}
		if got := names(sentAfter(t, f, n)); !slices.Equal(got, []string{"QueueAction"}) {
			t.Errorf("sent %v, want the one target read and no stack page", got)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, false)
		stacked(t, f, repoName, 3, false)
		f.Merge.HideInStack(repoName, 2)
		c := f.Client(t, "ghp_example")
		n := len(f.Requests())
		out, err := merge.Merge(t.Context(), c, widgetRef, 3, merge.Request{RepoForgeID: repoID, HeadSHA: "head-3", BaseRef: "topic-2", Trunk: "main", MergesWith: []int{1}, MergesWithHeads: []string{"head-1"}})
		if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeStackUnreadable {
			t.Fatalf("Merge = (%+v, %v), want stack_unreadable", out, err)
		}
		if got := names(sentAfter(t, f, n)); !slices.Equal(got, []string{"QueueAction"}) {
			t.Errorf("sent %v, want the target read alone", got)
		}
	})
	// hasNextPage is Boolean! (the public schema), so an answer leaving it
	// out says nothing of later entries; an own entry missing below an
	// entry the page holds lies inside the page; and the nodes list is
	// [PullRequestStackEntry], so a null slot, or one a malformed answer
	// left without its position or repeated, may be the own entry. All are
	// unreadable, never too deep.
	for _, x := range []struct {
		name, info, tail string
		own              int
		held             []int
	}{
		{"own entry missing, no stated continuation", `{"endCursor":"2"}`, "", 3, []int{1, 2}},
		{"own entry missing inside the page", `{"hasNextPage":true,"endCursor":"3"}`, "", 2, []int{1, 3}},
		{"a null slot where the own entry may be", `{"hasNextPage":true,"endCursor":"3"}`, "null", 3, []int{1, 2}},
		{"a null slot below the own entry", `{"hasNextPage":true,"endCursor":"3"}`, "null", 4, []int{1, 2}},
		{"an entry without its position", `{"hasNextPage":true,"endCursor":"3"}`, `{"pullRequest":{"number":3,"state":"OPEN","headRefOid":"head-3","isMergeQueueEnabled":false}}`, 3, []int{1, 2}},
		{"no entry on a page that says more follow", `{"hasNextPage":true,"endCursor":"0"}`, "", 3, nil},
		{"a position held twice", `{"hasNextPage":true,"endCursor":"2"}`, "", 3, []int{1, 1}},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			nodes := stackNodes(x.held)
			if x.tail != "" {
				nodes = append(nodes, x.tail)
			}
			f.AnswerDocument("QueueAction", http.StatusOK, stackAnswer(x.own, x.info, nodes))
			c := f.Client(t, "ghp_example")
			n := len(f.Requests())
			out, err := merge.Merge(t.Context(), c, widgetRef, x.own, stackRequest(x.own, "head-"+strconv.Itoa(x.own)))
			if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeStackUnreadable {
				t.Fatalf("Merge = (%+v, %v), want stack_unreadable", out, err)
			}
			if got := names(sentAfter(t, f, n)); !slices.Equal(got, []string{"QueueAction"}) {
				t.Errorf("sent %v, want the target read alone", got)
			}
		})
	}
}

// An own entry on a page that says more follow lies on the page, so the
// stack below it reads whole and the write goes on to its other checks:
// here the head moved since it was confirmed.
func TestAStackPageThatGoesOnPastTheOwnEntryIsReadWhole(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.AnswerDocument("QueueAction", http.StatusOK, stackAnswer(2, `{"hasNextPage":true,"endCursor":"2"}`, stackNodes([]int{1, 2})))
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	out, err := merge.Merge(t.Context(), c, widgetRef, 2, stackRequest(2, "head-old"))
	if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeStaleHead {
		t.Fatalf("Merge = (%+v, %v), want stale_head", out, err)
	}
	if got := names(sentAfter(t, f, n)); !slices.Equal(got, []string{"QueueAction"}) {
		t.Errorf("sent %v, want the target read alone", got)
	}
}

// stackNodes is a stack page's nodes, one open pull request at each
// position held, numbered as its position.
func stackNodes(held []int) []string {
	nodes := make([]string, 0, len(held)+1)
	for _, p := range held {
		n := strconv.Itoa(p)
		nodes = append(nodes, `{"position":`+n+`,"pullRequest":{"number":`+n+`,"state":"OPEN","headRefOid":"head-`+n+`","isMergeQueueEnabled":false}}`)
	}
	return nodes
}

// stackAnswer is the target read of pull request own, at position own of a
// stack on main, its stack page's pageInfo info and nodes.
func stackAnswer(own int, info string, nodes []string) string {
	o := strconv.Itoa(own)
	return `{"data":{"repository":{"databaseId":` + strconv.Itoa(repoID) + `,"nameWithOwner":"` + repoName + `",` +
		`"mergeCommitAllowed":true,"squashMergeAllowed":false,"rebaseMergeAllowed":false,"pullRequest":{"id":"PR_` + o + `","number":` + o + `,"state":"OPEN",` +
		`"headRefOid":"head-` + o + `","baseRefName":"topic-` + strconv.Itoa(own-1) + `","isMergeQueueEnabled":false,"mergeQueueEntry":null,"autoMergeRequest":null,"mergeStateStatus":"CLEAN",` +
		`"stackEntry":{"position":` + o + `},"stack":{"baseRefName":"main","entries":{"pageInfo":` + info + `,"nodes":[` + strings.Join(nodes, ",") + `]}}}}}}`
}

// stackRequest is a merge of pull request own confirmed at head, with every
// position below it open.
func stackRequest(own int, head string) merge.Request {
	var with []int
	var heads []string
	for p := 1; p < own; p++ {
		with, heads = append(with, p), append(heads, "head-"+strconv.Itoa(p))
	}
	return merge.Request{RepoForgeID: repoID, HeadSHA: head, BaseRef: "topic-" + strconv.Itoa(own-1), Trunk: "main", MergesWith: with, MergesWithHeads: heads}
}

// The total map of merge-async's answers
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#merge-a-pull-request-asynchronously):
// "If another asynchronous merge request is already pending for this pull
// request, a 409 response returns that request's UUID and merge options".
func TestMergeMapsEveryMergeAsyncAnswer(t *testing.T) {
	const uuid = "6f9619ff-8b86-4011-b42d-00cf4fc964ff"
	pending := func(head, action, method string) string {
		m := ""
		if method != "" {
			m = `,"merge_method":"` + method + `"`
		}
		return `{"status":"pending","details":{"message":"A merge request is already pending.","uuid":"` + uuid + `","expected_head_sha":"` + head + `","merge_action":"` + action + `","bypass_rules":false` + m + `}}`
	}
	for name, test := range map[string]struct {
		body   string
		code   string
		state  merge.OutcomeState
		status int
		kind   forgeapi.ErrorKind
		ticket bool
	}{
		"200_merged":       {status: 200, body: `{"status":"merged","details":{"message":"merged"}}`, state: merge.OutcomeMerged},
		"200_enqueued":     {status: 200, body: `{"status":"enqueued","details":{"message":"queued"}}`, state: merge.OutcomeEnqueued},
		"409_adopted":      {status: 409, body: pending(queueHead, "merge_queue", ""), state: merge.OutcomeAccepted, ticket: true},
		"409_other_head":   {status: 409, body: pending("0000000000000000000000000000000000000002", "merge_queue", ""), state: merge.OutcomeRefused, code: forgeapi.CodeMergePending},
		"409_other_action": {status: 409, body: pending(queueHead, "default", "squash"), state: merge.OutcomeRefused, code: forgeapi.CodeMergePending},
		"409_no_uuid":      {status: 409, body: `{"status":"pending","details":{"message":"conflict"}}`, kind: forgeapi.KindUpstream},
		"400":              {status: 400, body: `{"status":"failed","details":{"message":"Pull request is not mergeable"}}`, state: merge.OutcomeRefused, code: forgeapi.CodeNotMergeable},
		"422":              {status: 422, body: `{"message":"Validation Failed"}`, state: merge.OutcomeRefused, code: forgeapi.CodeValidation},
		"500":              {status: 500, body: `{"message":"Server Error"}`, state: merge.OutcomeUnknown, code: forgeapi.CodeOutcomeUnknown},
		"200_other":        {status: 200, body: `{"status":"queued","details":{}}`, state: merge.OutcomeUnknown, code: forgeapi.CodeOutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			f.Pulls.Add(repoName, queued())
			f.Answer(asyncRoute, test.status, nil, test.body)
			c := f.Client(t, "ghp_example")
			out, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest())
			if test.kind != 0 {
				if e := asError(t, err); e.Kind != test.kind {
					t.Fatalf("Merge = %v, want kind %v", err, test.kind)
				}
				return
			}
			if err != nil || out.State != test.state || (out.Ticket != "") != test.ticket {
				t.Fatalf("Merge = (%+v, %v), want %v with ticket %v", out, err, test.state, test.ticket)
			}
			if test.code != "" && (out.Refusal == nil || out.Refusal.Code != test.code) {
				t.Errorf("refusal = %+v, want %s", out.Refusal, test.code)
			}
			if test.ticket && out.Attributed {
				t.Errorf("an adopted ticket answered attributed")
			}
			if f.Sent(asyncRoute) != 1 {
				t.Errorf("sent merge-async %d times, want once", f.Sent(asyncRoute))
			}
		})
	}
}

func TestAMergeOnAReplacedRepositoryWritesNothing(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	f.Pulls.Add(repoName, queued())
	f.Merge.ReplaceAfter(repoName, repoID+1, 0)
	c := f.Client(t, "ghp_example")
	n := len(f.Requests())
	_, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest())
	if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale {
		t.Fatalf("Merge = %v, want moved, repo_ref_stale", err)
	}
	cancel := merge.CancelRequest{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main"}
	for name, run := range map[string]func() error{
		"CancelAutoMerge": func() error { return merge.CancelAutoMerge(t.Context(), c, widgetRef, 1, cancel) },
		"Dequeue":         func() error { return merge.Dequeue(t.Context(), c, widgetRef, 1, cancel) },
		"Status":          func() error { _, err := merge.Status(t.Context(), c, widgetRef, 1, repoID, ""); return err },
	} {
		if e := asError(t, run()); e.Kind != forgeapi.KindMoved {
			t.Errorf("%s = %v, want moved", name, e)
		}
	}
	got := names(sentAfter(t, f, n))
	slices.Sort(got)
	if !slices.Equal(got, []string{"QueueAction", "QueueAction", "QueueAction", "QueueState"}) {
		t.Errorf("sent %v, want the four reads alone", got)
	}
}

// disablePullRequestAutoMerge's includeStack disables "auto-merge for all
// pull requests covered by that request" (DisablePullRequestAutoMergeInput).
func TestCancelAutoMergeCancelsOnlyOnTheRowItWasSetOn(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	stacked(t, f, repoName, 3, false)
	top := f.Pulls.Get(repoName, 3)
	top.AutoMerge = true
	f.Pulls.Set(repoName, &top)
	c := f.Client(t, "ghp_example")
	lower := merge.CancelRequest{RepoForgeID: repoID, HeadSHA: "head-2", BaseRef: "topic-1", Trunk: "main", MergesWith: []int{1}, MergesWithHeads: []string{"head-1"}}
	n := len(f.Requests())
	if e := asError(t, merge.CancelAutoMerge(t.Context(), c, widgetRef, 2, lower)); e.Code != forgeapi.CodeRequestInvalid {
		t.Errorf("CancelAutoMerge(2) = %v, want request_invalid", e)
	}
	own := merge.CancelRequest{RepoForgeID: repoID, HeadSHA: "head-3", BaseRef: "topic-2", Trunk: "main", MergesWith: []int{1, 2}, MergesWithHeads: []string{"head-1", "head-2"}}
	if err := merge.CancelAutoMerge(t.Context(), c, widgetRef, 3, own); err != nil {
		t.Fatalf("CancelAutoMerge(3) = %v, want nil", err)
	}
	sent := sentAfter(t, f, n)
	if got := names(sent); !slices.Equal(got, []string{"QueueAction", "QueueAction", "QueueDisarm"}) {
		t.Fatalf("sent %v, want two target reads and one QueueDisarm", got)
	}
	if v := sent[2].vars; v["stack"] != true || v["owner"] != nil {
		t.Errorf("disarm variables = %v, want includeStack and no repository", v)
	}
	if f.Pulls.Get(repoName, 3).AutoMerge {
		t.Errorf("the auto-merge is still set")
	}
	m := len(f.Requests())
	if err := merge.CancelAutoMerge(t.Context(), c, widgetRef, 3, own); err != nil {
		t.Errorf("CancelAutoMerge with none set = %v, want nil", err)
	}
	if got := names(sentAfter(t, f, m)); !slices.Equal(got, []string{"QueueAction"}) {
		t.Errorf("sent %v, want the read alone", got)
	}
}

func TestCancelAutoMergeRefusesAQueuedOrDirectPullRequest(t *testing.T) {
	cancel := merge.CancelRequest{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main"}
	for name, test := range map[string]struct {
		set  func(*githubtest.PullRequest)
		code string
	}{
		"queued": {set: func(p *githubtest.PullRequest) { p.QueueEntry = &githubtest.QueueEntry{State: "QUEUED", Position: 1} }, code: forgeapi.CodeRequestInvalid},
		"direct": {set: func(p *githubtest.PullRequest) { p.MergeQueue = false }, code: forgeapi.CodeCapabilityUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGitHubCom, false)
			pr := queued()
			pr.AutoMerge = true
			test.set(pr)
			f.Pulls.Add(repoName, pr)
			if e := asError(t, merge.CancelAutoMerge(t.Context(), f.Client(t, "ghp_example"), widgetRef, 1, cancel)); e.Code != test.code {
				t.Errorf("CancelAutoMerge = %v, want %s", e, test.code)
			}
			if n := f.Sent("POST /graphql"); n != 1 {
				t.Errorf("sent %d documents, want the read alone", n)
			}
		})
	}
}

// dequeuePullRequest takes the pull request's node id as id
// (DequeuePullRequestInput, the public schema).
func TestDequeueRemovesTheConfirmedPullRequestFromItsQueue(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom, false)
	pr := queued()
	pr.QueueEntry = &githubtest.QueueEntry{State: "AWAITING_CHECKS", Position: 1, EnqueuedAt: enqueued}
	f.Pulls.Add(repoName, pr)
	c := f.Client(t, "ghp_example")
	cancel := merge.CancelRequest{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main"}
	stale := cancel
	stale.HeadSHA = "0000000000000000000000000000000000000003"
	if e := asError(t, merge.Dequeue(t.Context(), c, widgetRef, 1, stale)); e.Code != forgeapi.CodeStaleHead {
		t.Errorf("Dequeue on another head = %v, want stale_head", e)
	}
	n := len(f.Requests())
	if err := merge.Dequeue(t.Context(), c, widgetRef, 1, cancel); err != nil {
		t.Fatalf("Dequeue = %v, want nil", err)
	}
	sent := sentAfter(t, f, n)
	if got := names(sent); !slices.Equal(got, []string{"QueueAction", "QueueDequeue"}) {
		t.Fatalf("sent %v, want the read and QueueDequeue", got)
	}
	if v := sent[1].vars; v["id"] == "" || v["owner"] != nil {
		t.Errorf("dequeue variables = %v, want the node id alone", v)
	}
	if f.Pulls.Get(repoName, 1).QueueEntry != nil {
		t.Errorf("the pull request is still queued")
	}
	m := len(f.Requests())
	if err := merge.Dequeue(t.Context(), c, widgetRef, 1, cancel); err != nil {
		t.Errorf("Dequeue off the queue = %v, want nil", err)
	}
	if got := names(sentAfter(t, f, m)); !slices.Equal(got, []string{"QueueAction"}) {
		t.Errorf("sent %v, want the read alone", got)
	}
}

// A mutation answered errors and no data took no effect, and one answered
// data beside errors may have (GitHub's GraphQL "Forming calls").
func TestAMutationsErrorsAnswerByWhetherDataCame(t *testing.T) {
	for name, test := range map[string]struct {
		body  string
		code  string
		state merge.OutcomeState
	}{
		"no_data":     {body: `{"errors":[{"type":"UNPROCESSABLE","message":"Merge queue is closed"}]}`, code: forgeapi.CodeNotMergeable, state: merge.OutcomeRefused},
		"data_null":   {body: `{"data":null,"errors":[{"type":"UNPROCESSABLE","message":"Merge queue is closed"}]}`, code: forgeapi.CodeOutcomeUnknown, state: merge.OutcomeUnknown},
		"beside_data": {body: `{"data":{"enqueuePullRequest":{"mergeQueueEntry":null}},"errors":[{"type":"INTERNAL","message":"partial"}]}`, code: forgeapi.CodeOutcomeUnknown, state: merge.OutcomeUnknown},
		"empty_entry": {body: `{"data":{"enqueuePullRequest":{"mergeQueueEntry":null}}}`, code: forgeapi.CodeOutcomeUnknown, state: merge.OutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGHES, false)
			f.Pulls.Add(repoName, queued())
			c := f.Client(t, "ghp_example")
			target, err := merge.ReadTarget(t.Context(), c, widgetRef, 1)
			if err != nil || !target.Queue {
				t.Fatalf("Setup: ReadTarget = (%+v, %v)", target, err)
			}
			f.AnswerDocument("QueueEnqueue", http.StatusOK, test.body)
			out, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest())
			if err != nil || out.State != test.state || out.Refusal == nil || out.Refusal.Code != test.code {
				t.Fatalf("Merge = (%+v, %v), want %v with %s", out, err, test.state, test.code)
			}
		})
	}
}

// The write mark for this package: on GitHub's one
// POST /graphql endpoint the target query is a read and the enqueue a
// write, and the write's answer reads as GraphQL's response format gives
// it (https://spec.graphql.org/October2021/#sec-Response-Format): errors
// and no data mean it never ran, an error typed RATE_LIMITED beside data
// that it may have, and data alone that it did.
func TestTheTargetIsAReadAndTheEnqueueAWriteAnsweringAsSent(t *testing.T) {
	for name, test := range map[string]struct {
		body   string
		result forgeapi.Result
	}{
		"refused":   {body: `{"errors":[{"type":"UNPROCESSABLE","message":"Merge queue is closed"}]}`, result: forgeapi.ResultError},
		"limited":   {body: `{"data":{"enqueuePullRequest":{"mergeQueueEntry":null}},"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for user ID 1."}]}`, result: forgeapi.ResultUnknown},
		"succeeded": {result: forgeapi.ResultOK},
	} {
		t.Run(name, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGHES, false)
			f.Pulls.Add(repoName, queued())
			if test.body != "" {
				f.AnswerDocument("QueueEnqueue", http.StatusOK, test.body)
			}
			var marked []bool
			var results []forgeapi.Result
			c := f.Client(t, "ghp_example", forgeapi.WithAttemptHook(forgeapi.AttemptHook{After: func(_ context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
				if a.Op == "merge.Merge" {
					marked, results = append(marked, a.Write), append(results, ans.Result)
				}
			}}))
			if _, err := merge.Merge(t.Context(), c, widgetRef, 1, queueRequest()); err != nil {
				t.Fatalf("Merge = %v, want an outcome", err)
			}
			if len(marked) != 2 || marked[0] || !marked[1] || results[1] != test.result {
				t.Errorf("attempts marked %v answering %v, want the target unmarked and the enqueue marked, answering %v", marked, results, test.result)
			}
		})
	}
}
