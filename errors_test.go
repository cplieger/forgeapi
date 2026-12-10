package forgeapi_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func TestError_Error_renders_only_the_parts_present(t *testing.T) {
	for _, test := range []struct {
		name string
		want string
		err  forgeapi.Error
	}{
		{
			name: "local_refusal",
			err:  forgeapi.Error{Code: forgeapi.CodeRefInvalid, Message: "value is empty"},
			want: "ref_invalid: value is empty",
		},
		{
			name: "upstream_answer",
			err:  forgeapi.Error{Op: "MergePR", Code: forgeapi.CodeNotMergeable, Status: 405, Message: "not mergeable"},
			want: "MergePR: not_mergeable (status 405): not mergeable",
		},
		{
			name: "a_failure_without_a_code",
			err:  forgeapi.Error{Op: "ListPRs", Message: "the instance refused"},
			want: "ListPRs: the instance refused",
		},
		{
			name: "throttle_without_a_code_or_message",
			err:  forgeapi.Error{Op: "ListPRs", Status: 429},
			want: "ListPRs (status 429)",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.err.Error(); got != test.want {
				t.Errorf("(%+v).Error() = %q, want %q", test.err, got, test.want)
			}
		})
	}
}

func TestEveryErrorKindSpellsItsName(t *testing.T) {
	for kind, want := range map[forgeapi.ErrorKind]string{
		forgeapi.KindUnknown: "unknown", forgeapi.KindUnauthorized: "unauthorized", forgeapi.KindForbidden: "forbidden",
		forgeapi.KindNotFound: "not_found", forgeapi.KindNotMergeable: "not_mergeable", forgeapi.KindConflict: "conflict",
		forgeapi.KindRateLimited: "rate_limited", forgeapi.KindDeferred: "deferred", forgeapi.KindTransient: "transient",
		forgeapi.KindUpstream: "upstream", forgeapi.KindMoved: "moved", forgeapi.KindUnsupported: "unsupported",
		forgeapi.KindUnsupported + 1: "unknown", -1: "unknown",
	} {
		if got := kind.String(); got != want {
			t.Errorf("ErrorKind(%d).String() = %q, want %q", int(kind), got, want)
		}
	}
}

// TestAnEncodedErrorCarriesNoneOfItsRefusal holds that JSON encodes no part of
// Error.Refusal, a hook's or a source's own error, while errors.Is reaches it.
func TestAnEncodedErrorCarriesNoneOfItsRefusal(t *testing.T) {
	refusal := errors.New("quota service at https://user:hook-secret@quota.example refused")
	err := &forgeapi.Error{Op: "Whoami", Code: forgeapi.CodeAttemptRefused, Refusal: refusal}
	encoded, mErr := json.Marshal(err)
	if mErr != nil {
		t.Fatalf("json.Marshal = %v", mErr)
	}
	if strings.Contains(string(encoded), "hook-secret") || strings.Contains(string(encoded), "Refusal") {
		t.Errorf("json.Marshal = %s, want no Refusal", encoded)
	}
	if !errors.Is(err, refusal) {
		t.Error("errors.Is(err, refusal) = false, want the refusal still reached")
	}
}
