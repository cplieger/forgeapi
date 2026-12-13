package forgeapi_test

import (
	"reflect"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func TestResolveList_answers_the_first_page_without_options(t *testing.T) {
	got, err := forgeapi.ResolveList()
	if err != nil {
		t.Fatalf("resolveList() = %v, want the defaults", err)
	}
	want := transport.ListSettings{PageBound: 100}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("resolveList() = %+v, want %+v", got, want)
	}
}

func TestResolveList_applies_the_last_of_repeated_options(t *testing.T) {
	got, err := forgeapi.ResolveList(
		forgeapi.WithPageBound(5),
		forgeapi.WithAfter("first"),
		forgeapi.WithPageBound(7),
		forgeapi.WithAfter("second"),
	)
	if err != nil {
		t.Fatalf("resolveList(...) = %v, want the settings", err)
	}
	if got.PageBound != 7 || got.After != "second" {
		t.Errorf("resolveList(...) = page bound %d after %q, want 7 and %q", got.PageBound, got.After, "second")
	}
}

func TestResolveList_refuses_an_option_it_cannot_send(t *testing.T) {
	for _, test := range []struct {
		name string
		code string
		opt  forgeapi.ListOption
	}{
		{name: "zero_page_bound", opt: forgeapi.WithPageBound(0), code: forgeapi.CodePageBoundInvalid},
		{name: "negative_page_bound", opt: forgeapi.WithPageBound(-1), code: forgeapi.CodePageBoundInvalid},
		{name: "empty_owner", opt: forgeapi.WithOwner(""), code: forgeapi.CodeListOwnerInvalid},
		{name: "malformed_cursor", opt: forgeapi.WithAfter("a/b"), code: forgeapi.CodeCursorInvalid},
		{name: "unknown_run_state", opt: forgeapi.WithRunState(forgeapi.RunUnknown), code: forgeapi.CodeRequestInvalid},
		{name: "run_state_past_completed", opt: forgeapi.WithRunState(forgeapi.RunCompleted + 1), code: forgeapi.CodeRequestInvalid},
		{name: "negative_run_state", opt: forgeapi.WithRunState(-1), code: forgeapi.CodeRequestInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := forgeapi.ResolveList(test.opt)
			if problem := localRefusal(err, test.code); problem != nil {
				t.Errorf("resolveList(%s): %v", test.name, problem)
			}
		})
	}
}

func TestResolveList_records_each_run_state_a_run_list_takes(t *testing.T) {
	for _, state := range []forgeapi.RunState{forgeapi.RunQueued, forgeapi.RunInProgress, forgeapi.RunWaiting, forgeapi.RunCompleted} {
		t.Run(state.String(), func(t *testing.T) {
			got, err := forgeapi.ResolveList(forgeapi.WithRunState(state))
			if err != nil {
				t.Fatalf("resolveList(WithRunState(%v)) = %v, want the settings", state, err)
			}
			if !got.RunStateSet || int(got.RunState) != int(state) {
				t.Errorf("resolveList(WithRunState(%v)) = state %d set %v, want %d set", state, got.RunState, got.RunStateSet, state)
			}
		})
	}
}
