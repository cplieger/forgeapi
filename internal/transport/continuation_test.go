package transport

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// pageSettings resolves one list call's options for these cases.
func pageSettings(t *testing.T, opts ...listOption) *ListSettings {
	t.Helper()
	set, err := resolveList(opts...)
	if err != nil {
		t.Fatalf("Setup: ResolveList(%v) = %v", opts, err)
	}
	return &set
}

// pageRepo is the derived identifier of a repository spelled as a caller wrote
// it, as the root's RepoRef.Encode derives it: the selector folded to lower case.
func pageRepo(selector string) string {
	return "v1." + hex.EncodeToString([]byte(strings.ToLower(selector)))
}

// pageConnection is the connection every call below is made on.
const pageConnection = "https://forge.example/api/v1"

// A continuation names its repository and its owner as the derived repository
// identifier folds them, so the same call spelled in another case resumes it.
func TestPageCall_resumes_a_continuation_of_the_same_call_spelled_in_another_case(t *testing.T) {
	for name, pair := range map[string][2]PageCall{
		"repository": {
			newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListIssues", Scope: pageRepo("Example/Repo")}, pageSettings(t)),
			newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListIssues", Scope: pageRepo("example/repo")}, pageSettings(t)),
		},
		"owner": {
			newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListMyPRs", Scope: pageRepo("")}, pageSettings(t, withOwner("Example-Org"))),
			newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListMyPRs", Scope: pageRepo("")}, pageSettings(t, withOwner("example-org"))),
		},
	} {
		t.Run(name, func(t *testing.T) {
			minted := pair[0].Mint("p", 4)
			got, err := pair[1].Resume(minted, "p", 1)
			if err != nil || !slices.Equal(got, []int{4}) {
				t.Errorf("Resume(%q) = %v, %v, want [4]", minted, got, err)
			}
		})
	}
}

// An owner folds by ASCII case alone, so a homograph owner names another call.
func TestPageCall_resumes_no_continuation_of_an_owner_spelled_outside_ASCII(t *testing.T) {
	for name, owners := range map[string][2]string{
		"dotted capital I": {"g\u0130thub-org", "github-org"},
		"Kelvin sign":      {"\u212Aube-org", "kube-org"},
	} {
		t.Run(name, func(t *testing.T) {
			minted := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListMyPRs", Scope: pageRepo("")}, pageSettings(t, withOwner(owners[0]))).Mint("p", 4)
			if got, err := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListMyPRs", Scope: pageRepo("")}, pageSettings(t, withOwner(owners[1]))).Resume(minted, "p", 1); err == nil {
				t.Errorf("Resume(%q) for owner %q = %v, want a refusal: it was minted for %q", minted, owners[1], got, owners[0])
			}
		})
	}
}

func TestPageCall_refuses_another_bound_naming_the_one_the_walk_began_at(t *testing.T) {
	minted := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListLabels", Scope: pageRepo("example/repo")}, pageSettings(t, withPageBound(7))).Mint("p", 2)
	_, err := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListLabels", Scope: pageRepo("example/repo")}, pageSettings(t, withPageBound(8))).Resume(minted, "p", 1)
	var fe *Failure
	if !errors.As(err, &fe) || fe.Code != codes.CursorInvalid || !strings.Contains(fe.Message.String(), "page bound of 7 and this call's is 8") {
		t.Errorf("Resume(%q) under a bound of 8 = %v, want code %q naming the bound of 7 and the call's 8", minted, err, codes.CursorInvalid)
	}
}

// connectionNamed is the connection a continuation names for one API base as a
// connection resolved it.
func connectionNamed(t *testing.T, base string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("Setup: url.Parse(%q) = %v", base, err)
	}
	return connectionOf(u)
}

// Two spellings of one API base name one connection: the host in capitals, the
// scheme's default port spelled out, a trailing slash.
func TestPageCall_names_one_connection_under_every_spelling_of_its_API_base(t *testing.T) {
	want := connectionNamed(t, "https://forge.example/api/v1")
	for _, spelling := range []string{
		"https://FORGE.example/api/v1",
		"https://forge.example:443/api/v1",
		"https://forge.example/api/v1/",
	} {
		if got := connectionNamed(t, spelling); got != want {
			t.Errorf("connectionOf(%q) = %q, want %q, the connection https://forge.example/api/v1 names", spelling, got, want)
		}
	}
	plain := connectionNamed(t, "http://forge.example/api/v1")
	if got := connectionNamed(t, "http://forge.example:80/api/v1"); got != plain {
		t.Errorf("connectionOf(http://forge.example:80/api/v1) = %q, want %q, the connection http://forge.example/api/v1 names", got, plain)
	}
}

// Another scheme, host, port or root is another connection, so a call on it names
// another call and refuses the continuation the first minted.
func TestPageCall_refuses_a_continuation_minted_on_another_connection(t *testing.T) {
	minted := newPageCall(ProductGitea, connectionNamed(t, "https://forge.example/api/v1"), CallName{Op: "ListLabels", Scope: pageRepo("example/repo")}, pageSettings(t)).Mint("p", 2)
	for _, other := range []string{
		"http://forge.example/api/v1",
		"https://other.example/api/v1",
		"https://forge.example:8443/api/v1",
		"https://forge.example/second/api/v1",
	} {
		call := newPageCall(ProductGitea, connectionNamed(t, other), CallName{Op: "ListLabels", Scope: pageRepo("example/repo")}, pageSettings(t))
		_, err := call.Resume(minted, "p", 1)
		var fe *Failure
		if !errors.As(err, &fe) || fe.Code != codes.CursorInvalid {
			t.Errorf("Resume(%q) on %s = %v, want code %q", minted, other, err, codes.CursorInvalid)
		}
	}
}

// A call names its family beside its connection, so a client of another family built
// for the same API base refuses the continuation, although both spell the repository
// and the page the same way.
func TestPageCall_refuses_a_continuation_another_family_minted_on_its_connection(t *testing.T) {
	minted := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListLabels", Scope: pageRepo("example/repo")}, pageSettings(t)).Mint("p", 2)
	_, err := newPageCall(ProductGitLab, pageConnection, CallName{Op: "ListLabels", Scope: pageRepo("example/repo")}, pageSettings(t)).Resume(minted, "p", 1)
	var fe *Failure
	if !errors.As(err, &fe) || fe.Code != codes.CursorInvalid {
		t.Errorf("Resume(%q) on a %s call = %v, want code %q", minted, ProductGitLab, err, codes.CursorInvalid)
	}
}

// positionMinted is a position continuation the list below mints at a bound of 7.
func positionMinted(t *testing.T) Cursor {
	t.Helper()
	return newPageCall(ProductGitLab, pageConnection, CallName{Op: "ListPRs", Scope: pageRepo("example/repo")}, pageSettings(t, withPageBound(7))).MintPosition("g", "Y3Vyc29y")
}

// A forge's token rides its continuation base64url, after the fields before
// it; one whose continuation would pass the byte cap every resume holds it to
// is the forge's answer refused, carrying that answer's status, never a
// continuation its resume refuses.
func TestMintUpstreamRefusesATokenNoContinuationCanCarry(t *testing.T) {
	call := openTestConn(t, Config{WebBaseURL: "https://forge.example"}).PageCall(CallName{Op: "ListPRs", Scope: pageRepo("example/repo")}, pageSettings(t, withPageBound(7)))
	answer, ex := &Response{Status: http.StatusOK}, REST(http.MethodGet)
	got, err := call.MintUpstream(t.Context(), ex, answer, UpstreamPosition{Prefix: "g", Fields: []string{"7"}, Token: "cursor"})
	if err != nil || got != call.MintPosition("g", "7", "Y3Vyc29y") {
		t.Errorf("MintUpstream(cursor) = (%q, %v), want %q", got, err, call.MintPosition("g", "7", "Y3Vyc29y"))
	}
	room := MaxCursorBytes - len(call.MintPosition("g", "7", ""))
	fits := strings.Repeat("a", room/4*3)
	if got, err := call.MintUpstream(t.Context(), ex, answer, UpstreamPosition{Prefix: "g", Fields: []string{"7"}, Token: fits}); err != nil || len(got) > MaxCursorBytes {
		t.Errorf("MintUpstream of a %d-byte token = (%d bytes, %v), want a continuation within the cap", len(fits), len(got), err)
	}
	over := fits + "aaa"
	got, err = call.MintUpstream(t.Context(), ex, answer, UpstreamPosition{Prefix: "g", Fields: []string{"7"}, Token: over})
	var fe *Failure
	if !errors.As(err, &fe) || fe.Code != codes.AnswerMismatch || fe.Kind != codes.KindUpstream || fe.Retryable || fe.Status != http.StatusOK || got != "" {
		t.Errorf("MintUpstream of a %d-byte token = (%q, %v), want %s, upstream, the answer's status 200, no continuation", len(over), got, err, codes.AnswerMismatch)
	}
}

// GitLab's tree page token for a 512-byte directory and a 255-byte name, the
// usual filesystem limit, each of its bytes JSON-escaped to six, under
// SHA-256 ids (gitaly-src 19.6.3 get_tree_entries.go, encodePageToken), makes
// a continuation of 3,886 bytes, within the cap.
func TestMintUpstreamCarriesTheTokenOfALongPathAndA255ByteName(t *testing.T) {
	call := openTestConn(t, Config{WebBaseURL: "https://forge.example"}).PageCall(CallName{Op: "ListRepos", Scope: pageRepo("example/repo")}, pageSettings(t))
	token, err := json.Marshal(map[string]string{"file_name": strings.Repeat("d", 170) + "/" + strings.Repeat("e", 170) + "/" + strings.Repeat("f", 170) + "/" + strings.Repeat("<", 255), "tree_oid": strings.Repeat("a", 64)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	got, err := call.MintUpstream(t.Context(), REST(http.MethodGet), &Response{Status: http.StatusOK}, UpstreamPosition{Prefix: "t", Fields: []string{strings.Repeat("b", 64)}, Token: base64.StdEncoding.EncodeToString(token)})
	if err != nil || len(got) != 3886 || !ValidCursor(got) {
		t.Errorf("MintUpstream of a GitLab tree token for a 512-byte directory and an escaped 255-byte name = (%d bytes, %v), want a valid continuation of 3,886 bytes", len(got), err)
	}
}

// A position continuation carries no bound, since an upstream position resumes at any
// page size, so the call that minted it resumes it under another bound.
func TestPageCall_resumes_a_position_under_any_bound(t *testing.T) {
	minted := positionMinted(t)
	resumer := newPageCall(ProductGitLab, pageConnection, CallName{Op: "ListPRs", Scope: pageRepo("example/repo")}, pageSettings(t, withPageBound(1)))
	if got, err := resumer.ResumePosition(minted, "g", 1); err != nil || !slices.Equal(got, []string{"Y3Vyc29y"}) {
		t.Errorf("ResumePosition(%q) under a bound of 1 = %v, %v, want [Y3Vyc29y]", minted, got, err)
	}
}

// A page-numbered position past MaxPosition is refused, plain or pinned, so
// that no walk's next position can overflow; MaxPosition itself is read.
func TestPageCall_refuses_a_number_past_the_largest_position(t *testing.T) {
	call := newPageCall(ProductGitLab, pageConnection, CallName{Op: "ListPRs", Scope: pageRepo("example/repo")}, pageSettings(t))
	for _, n := range []int{MaxPosition, MaxPosition + 1} {
		got, err := call.Resume(call.Mint("p", 1, n), "p", 2)
		if n == MaxPosition {
			if err != nil || !slices.Equal(got, []int{1, n}) {
				t.Errorf("Resume at %d = (%v, %v), want the position", n, got, err)
			}
			continue
		}
		var fe *Failure
		if !errors.As(err, &fe) || fe.Code != codes.CursorInvalid {
			t.Errorf("Resume at %d = %v, want code %q", n, err, codes.CursorInvalid)
		}
	}
}

// A position continuation names its call, so the same list on another repository
// refuses it.
func TestPageCall_refuses_a_position_another_call_minted(t *testing.T) {
	minted := positionMinted(t)
	other := newPageCall(ProductGitLab, pageConnection, CallName{Op: "ListPRs", Scope: pageRepo("example/other")}, pageSettings(t, withPageBound(7)))
	_, err := other.ResumePosition(minted, "g", 1)
	var fe *Failure
	if !errors.As(err, &fe) || fe.Code != codes.CursorInvalid {
		t.Errorf("ResumePosition(%q) on another repository = %v, want code %q", minted, err, codes.CursorInvalid)
	}
}

// The labels are counted, so a call's labels cannot spell another call's
// labels and tag prefix.
func TestPageCall_frames_its_labels_apart_from_its_tag_prefix(t *testing.T) {
	labels := func(prefix string, names ...string) *ListSettings {
		return pageSettings(t, func(s *ListSettings) {
			s.Labels, s.LabelsSet = names, true
			s.TagPrefix, s.TagPrefixSet = prefix, prefix != ""
		})
	}
	name := CallName{Op: "ListIssues", Scope: pageRepo("example/repo")}
	minted := newPageCall(ProductGitHub, pageConnection, name, labels("", "a", "tag_prefix", "v1")).Mint("p", 1)
	other := newPageCall(ProductGitHub, pageConnection, name, labels("v1", "a"))
	var fe *Failure
	if _, err := other.Resume(minted, "p", 1); !errors.As(err, &fe) || fe.Code != codes.CursorInvalid {
		t.Errorf("Resume(%q) by the label a and the tag prefix v1 = %v, want code %q: it was minted for the labels a, tag_prefix and v1", minted, err, codes.CursorInvalid)
	}
}

// A position may name a value no 32-bit int holds, such as a run id, and resumes as
// the same 64-bit numbers it was minted with, negatives included.
func TestPageCall_resumes_a_wide_position_as_it_was_minted(t *testing.T) {
	call := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListRuns", Scope: pageRepo("example/repo")}, pageSettings(t))
	want := []int64{38_104_061_176, -1, 0, 1 << 62}
	got, err := call.ResumeWide(call.MintWide("w", want...), "w", len(want))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("ResumeWide(MintWide(%v)) = %v, %v, want the same numbers", want, got, err)
	}
	if _, err := call.ResumeWide(call.MintWide("w", want...), "w", len(want)+1); err == nil {
		t.Errorf("ResumeWide(MintWide(%v)) reading %d numbers = nil error, want the continuation refused", want, len(want)+1)
	}
}

// A continuation names the run state it was minted under, so a walk under
// another state, or under none, cannot resume it.
func TestPageCall_refuses_a_continuation_minted_under_another_run_state(t *testing.T) {
	under := func(state RunState) *ListSettings {
		return pageSettings(t, func(s *ListSettings) { s.RunState, s.RunStateSet = state, true })
	}
	minted := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListWorkflowRuns", Scope: pageRepo("example/repo")}, under(RunQueued)).Mint("p", 2)
	for name, set := range map[string]*ListSettings{"another state": under(RunCompleted), "no state": pageSettings(t)} {
		_, err := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListWorkflowRuns", Scope: pageRepo("example/repo")}, set).Resume(minted, "p", 1)
		var fe *Failure
		if !errors.As(err, &fe) || fe.Code != codes.CursorInvalid {
			t.Errorf("Resume under %s = %v, want code %q", name, err, codes.CursorInvalid)
		}
	}
	if _, err := newPageCall(ProductGitHub, pageConnection, CallName{Op: "ListWorkflowRuns", Scope: pageRepo("example/repo")}, under(RunQueued)).Resume(minted, "p", 1); err != nil {
		t.Errorf("Resume under the minting state = %v, want the position", err)
	}
}
