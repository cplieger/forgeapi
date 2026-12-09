package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
)

type (
	droppedLeaf struct {
		Secret string `json:"secret"`
	}
	droppedHidden struct {
		secret string //nolint:unused // the field the walk must not count
	}
	droppedSkipped struct {
		Secret string `json:"-"`
	}
	droppedRenamed struct {
		Secret string `json:"secret_type"`
	}
	droppedUntagged struct {
		Secret string
	}
	droppedLongS struct {
		Member string `json:"ſecret"`
	}
	droppedEmbedded struct {
		droppedLeaf
	}
	droppedEmbeddedPointer struct {
		*droppedLeaf
	}
	droppedArray struct {
		Hooks [2]struct {
			Config droppedLeaf `json:"config"`
		} `json:"hooks"`
	}
	droppedNestedMap struct {
		Config map[string]string `json:"config"`
	}
	droppedNestedAny struct {
		Config any `json:"config"`
	}
	droppedNestedError struct {
		Config error `json:"config"`
	}
	droppedRaw struct {
		Config json.RawMessage `json:"config"`
	}
	droppedTimes struct {
		Updated time.Time  `json:"updated_at"`
		Pushed  *time.Time `json:"pushed_at"`
	}
	droppedCycle struct {
		Parent *droppedCycle `json:"parent"`
		Name   string        `json:"name"`
	}
	droppedCycleLeak struct {
		Parent *droppedCycleLeak `json:"parent"`
		Secret string            `json:"secret"`
	}
)

// droppedReader reads every member its value carries by its own code.
type droppedReader struct{ raw []byte }

func (r *droppedReader) UnmarshalJSON(b []byte) error {
	r.raw = append(r.raw[:0], b...)
	return nil
}

func TestARequestWhoseAnswerTypeCanReadADroppedMemberIsRefusedBeforeSending(t *testing.T) {
	for _, test := range []struct {
		name    string
		into    any
		dropped []string
		refused bool
	}{
		{name: "a_named_member", into: new(droppedLeaf), dropped: []string{"secret"}, refused: true},
		{name: "a_member_differing_in_case", into: new(droppedLeaf), dropped: []string{"Secret"}, refused: true},
		{name: "an_untagged_field_name", into: new(droppedUntagged), dropped: []string{"secret"}, refused: true},
		{name: "a_name_folding_to_it", into: new(droppedLongS), dropped: []string{"secret"}, refused: true},
		{name: "an_embedded_struct", into: new(droppedEmbedded), dropped: []string{"secret"}, refused: true},
		{name: "an_embedded_pointer", into: new(droppedEmbeddedPointer), dropped: []string{"secret"}, refused: true},
		{name: "behind_a_slice_and_a_pointer", into: new([]*droppedLeaf), dropped: []string{"secret"}, refused: true},
		{name: "in_an_array", into: new(droppedArray), dropped: []string{"secret"}, refused: true},
		{name: "a_map", into: new(map[string]any), dropped: []string{"secret"}, refused: true},
		{name: "an_any", into: new(any), dropped: []string{"secret"}, refused: true},
		{name: "a_nested_map", into: new(droppedNestedMap), dropped: []string{"secret"}, refused: true},
		{name: "a_nested_any", into: new(droppedNestedAny), dropped: []string{"secret"}, refused: true},
		{name: "a_nested_interface", into: new(droppedNestedError), dropped: []string{"secret"}, refused: true},
		{name: "a_raw_message", into: new(droppedRaw), dropped: []string{"secret"}, refused: true},
		{name: "an_unmarshaler", into: new(droppedReader), dropped: []string{"secret"}, refused: true},
		{name: "a_cycle_reaching_it", into: new(droppedCycleLeak), dropped: []string{"secret"}, refused: true},
		{name: "a_second_dropped_name", into: new(droppedLeaf), dropped: []string{"temp_clone_token", "secret"}, refused: true},
		{name: "an_unexported_field", into: new(droppedHidden), dropped: []string{"secret"}},
		{name: "a_field_json_skips", into: new(droppedSkipped), dropped: []string{"secret"}},
		{name: "a_tag_renaming_the_field", into: new(droppedRenamed), dropped: []string{"secret"}},
		{name: "times", into: new(droppedTimes), dropped: []string{"secret"}},
		{name: "a_cycle_naming_none", into: new(droppedCycle), dropped: []string{"secret"}},
		{name: "a_row_dropping_another_name", into: new(droppedLeaf), dropped: []string{"runners_token"}},
		{name: "a_map_on_a_row_dropping_none", into: new(map[string]any)},
		{name: "no_answer_type", dropped: []string{"secret"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sent.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(srv.Close)
			var befores atomic.Int32
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withAttemptHook(AttemptHook{
				Before: func(context.Context, Attempt) error { befores.Add(1); return nil },
			}))
			_, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{
				Op: "ReadRepo", Method: http.MethodGet, Path: "/repos/1", Exchange: ExchangeRead, Replay: ReplayRead,
				Row: Row{Name: "GET /repos/{id}", Dropped: test.dropped}, Into: test.into,
			})
			if !test.refused {
				if err != nil || sent.Load() != 1 {
					t.Errorf("the request = %v after %d send(s), want it sent once", err, sent.Load())
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.RequestInvalid || fe.Kind != codes.KindUnknown || fe.Status != 0 || fe.Retryable {
				t.Fatalf("the request = %v, want %q, kind unknown, status 0, not retryable", err, codes.RequestInvalid)
			}
			if fe.DiagID == "" {
				t.Error("the refusal carries no diagnostic id")
			}
			if sent.Load() != 0 || befores.Load() != 0 {
				t.Errorf("the instance saw %d request(s) and Before ran %d time(s), want 0 and 0", sent.Load(), befores.Load())
			}
		})
	}
}

// TestADroppedMemberVerdictIsTheRowsOnATypeAlreadyWalked holds the per-type
// walk to the names it found, never to the first row's verdict: one type is
// sent on a row dropping a name it lacks and refused on one dropping a name it
// has, in either order.
func TestADroppedMemberVerdictIsTheRowsOnATypeAlreadyWalked(t *testing.T) {
	type firstWalked struct {
		Secret string `json:"secret"`
	}
	type secondWalked struct {
		Secret string `json:"secret"`
	}
	for _, test := range []struct {
		name  string
		into  func() any
		order [2][]string
	}{
		{name: "admitted_first", into: func() any { return new(firstWalked) }, order: [2][]string{{"runners_token"}, {"secret"}}},
		{name: "refused_first", into: func() any { return new(secondWalked) }, order: [2][]string{{"secret"}, {"runners_token"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(srv.Close)
			c := openTestConn(t, Config{WebBaseURL: srv.URL})
			for _, dropped := range test.order {
				_, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{
					Op: "ReadRepo", Method: http.MethodGet, Path: "/repos/1", Exchange: ExchangeRead, Replay: ReplayRead,
					Row: Row{Name: "GET /repos/{id}", Dropped: dropped}, Into: test.into(),
				})
				var fe *Failure
				refused := asError(err, &fe) && fe.Code == codes.RequestInvalid
				if want := dropped[0] == "secret"; refused != want || (!want && err != nil) {
					t.Errorf("%s on a row dropping %v = %v, want refused %t", reflect.TypeOf(test.into()), dropped, err, want)
				}
			}
		})
	}
}

// TestADecodeOutsideTheRequestRefusesADestinationThatCanReadADroppedMember
// holds the decode a caller makes itself to its row's dropped members, as
// [Conn.Do] holds [Request.Into]: nothing is built into the destination and the
// refusal quotes nothing the body carries.
func TestADecodeOutsideTheRequestRefusesADestinationThatCanReadADroppedMember(t *testing.T) {
	const planted = "planted-dropped-value"
	body := []byte(`{"temp_clone_token":"` + planted + `","secret":"` + planted + `","name":"a"}`)
	type caseVariant struct {
		Member string `json:"Temp_Clone_Token"`
	}
	for _, test := range []struct {
		name    string
		dropped []string
		into    any
		zero    any
	}{
		{name: "a_case_variant_name", dropped: []string{"temp_clone_token"}, into: new(caseVariant), zero: new(caseVariant)},
		{name: "an_embedded_member", dropped: []string{"secret"}, into: new(droppedEmbedded), zero: new(droppedEmbedded)},
		{name: "a_map", dropped: []string{"secret"}, into: new(map[string]string), zero: new(map[string]string)},
		{name: "an_any", dropped: []string{"temp_clone_token"}, into: new(any), zero: new(any)},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Decode(&Row{Name: "GET /repos/{id}", Dropped: test.dropped}, body, test.into)
			if _, ok := errors.AsType[*readsDroppedError](err); !ok {
				t.Fatalf("Decode into %T = %v, want the dropped-member refusal", test.into, err)
			}
			if strings.Contains(err.Error(), planted) {
				t.Errorf("the refusal = %q, want no text of the body", err)
			}
			if !reflect.DeepEqual(test.into, test.zero) {
				t.Errorf("the destination = %v, want it untouched", reflect.ValueOf(test.into).Elem())
			}
		})
	}
	t.Run("a_row_dropping_none", func(t *testing.T) {
		var got map[string]string
		if err := Decode(&Row{Name: "GET /meta"}, body, &got); err != nil {
			t.Fatalf("Decode = %v, want nil", err)
		}
		if got["name"] != "a" {
			t.Errorf("the destination = %v, want name a", got)
		}
	})
}

// TestAFailDecodeOfADroppedMemberRefusalIsTheRequestRefusal reports the
// refusal as [Conn.Do] reports its own: request_invalid, status 0, kind
// unknown, never the answer's validation failure.
func TestAFailDecodeOfADroppedMemberRefusalIsTheRequestRefusal(t *testing.T) {
	var buf bytes.Buffer
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withLogger(recordingLogger(&buf)))
	cause := Decode(&Row{Name: "GET /repos/{id}", Dropped: []string{"secret"}}, []byte(`{"secret":"x"}`), new(any))
	resp := &Response{Status: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"secret":"x"}`)}
	fe := c.FailDecode(Call(t.Context(), "ReadRepo"), "ReadRepo", REST(http.MethodGet), resp, cause)
	if fe.Code != codes.RequestInvalid || fe.Kind != codes.KindUnknown || fe.Status != 0 || fe.Retryable || fe.DiagID == "" {
		t.Errorf("FailDecode = code %q, kind %v, status %d, retryable %t, diag %q, want request_invalid, unknown, 0, false and a diag id",
			fe.Code, fe.Kind, fe.Status, fe.Retryable, fe.DiagID)
	}
	if want := "the request's answer type *interface {} can read any member, and its row drops secret"; fe.Message.String() != want {
		t.Errorf("the message = %q, want %q", fe.Message, want)
	}
	line := onlyRecord(t, &buf)
	if line["code"] != codes.RequestInvalid {
		t.Errorf("the record = code %v, want %s", line["code"], codes.RequestInvalid)
	}
}
