package transport

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/go/core/jsonx"
)

// numberArray renders a JSON array of n numbers. An array is a sequence of
// values (RFC 8259), so the body carries exactly n elements.
func numberArray(n int) []byte {
	var b strings.Builder
	b.Grow(2 + 2*n)
	b.WriteByte('[')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(i % 10))
	}
	b.WriteByte(']')
	return []byte(b.String())
}

// decodeRow is a row dropping a member none of these destinations names, so
// [Decode] runs its dropped-member check and then the bounds.
var decodeRow = &Row{Name: "GET /repos/{id}", Dropped: []string{"secret"}}

// metaRow drops nothing, so a map or an any may take its answer.
var metaRow = &Row{Name: "GET /meta"}

// TestDecodeRefusesABodyOverTheElementBound is the statement the element bound
// makes: 100,000 elements decode and 100,001 are refused, a body inside the byte
// cap included. The figures are literal, so a bound raised past 100,000 fails.
func TestDecodeRefusesABodyOverTheElementBound(t *testing.T) {
	at := numberArray(100_000)
	over := numberArray(100_001)
	if len(over) > maxBodyBytes {
		t.Fatalf("Setup: the fixture is %d bytes, which the body cap of %d would refuse first", len(over), maxBodyBytes)
	}

	var got []int
	if err := Decode(decodeRow, at, &got); err != nil {
		t.Fatalf("a body of 100,000 elements = %v, want nil", err)
	}
	if len(got) != 100_000 {
		t.Fatalf("decoded %d elements, want 100,000", len(got))
	}

	prior := []int{7}
	err := Decode(decodeRow, over, &prior)
	if e, ok := errors.AsType[*jsonx.Error](err); !ok || e.Kind != jsonx.TooManyElements || e.Limit != 100_000 {
		t.Fatalf("a body of 100,001 elements = %v, want the element bound of 100,000", err)
	}
	if !strings.HasPrefix(err.Error(), "decoding response: ") {
		t.Errorf("error = %q, want it wrapped as a decode failure", err)
	}
	if len(prior) != 1 || prior[0] != 7 {
		t.Errorf("the destination = %v, want the untouched [7]", prior)
	}
}

// TestDecodeRefusesTrailingData pins the whole-body rule json.Unmarshal keeps.
// A plain json.Decoder reads the first value and leaves the rest unread, so a
// second value arrived unreported before.
func TestDecodeRefusesTrailingData(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "a_second_object", body: `{"name":"a"} {"name":"b"}`},
		{name: "a_second_value_of_another_kind", body: `{"name":"a"}[]`},
		{name: "a_second_array", body: `[1] [2]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var into any
			err := Decode(&Row{Name: "GET /meta"}, []byte(test.body), &into)
			if !refusedAs(err, jsonx.TrailingData) {
				t.Fatalf("Decode(%q) = %v, want TrailingData", test.body, err)
			}
			if into != nil {
				t.Errorf("the destination = %v, want it untouched", into)
			}
		})
	}
}

// refusedAs reports whether jsonx refused a document as kind.
func refusedAs(err error, kind jsonx.Kind) bool {
	e, ok := errors.AsType[*jsonx.Error](err)
	return ok && e.Kind == kind
}

// A name counts as it is written: a repeat is refused, and another case of a
// field's name is another member, which the field never takes.
func TestDecodeTakesANameAsItIsWritten(t *testing.T) {
	var into struct {
		ID int `json:"id"`
	}
	if err := Decode(decodeRow, []byte(`{"id":1,"id":2}`), &into); !refusedAs(err, jsonx.DuplicateName) || into.ID != 0 {
		t.Errorf("Decode(a repeat) = %v into %+v, want DuplicateName and nothing read", err, into)
	}
	if err := Decode(decodeRow, []byte(`{"id":1,"ID":2}`), &into); err != nil || into.ID != 1 {
		t.Errorf("Decode(another case beside it) = %v into %+v, want the 1 of id", err, into)
	}
	into.ID = 0
	if err := Decode(decodeRow, []byte(`{"ID":2}`), &into); err != nil || into.ID != 0 {
		t.Errorf("Decode(another case alone) = %v into %+v, want nothing read", err, into)
	}
}

// TestDecodeIntoAMapRefusesOnlyAnExactRepeat holds a map destination to its
// own key rule: names a map keeps apart are two members, so only an exact
// repeat is refused.
func TestDecodeIntoAMapRefusesOnlyAnExactRepeat(t *testing.T) {
	var kept map[string]int
	if err := Decode(metaRow, []byte(`{"Bug":1,"bug":2}`), &kept); err != nil {
		t.Fatalf("Decode(two names equal case-folded) = %v, want nil", err)
	}
	if len(kept) != 2 || kept["Bug"] != 1 || kept["bug"] != 2 {
		t.Errorf("the map = %v, want both keys", kept)
	}

	prior := map[string]int{"x": 7}
	err := Decode(metaRow, []byte(`{"bug":1,"bug":2}`), &prior)
	if !refusedAs(err, jsonx.DuplicateName) {
		t.Fatalf("Decode(an exact repeat) = %v, want DuplicateName", err)
	}
	if len(prior) != 1 || prior["x"] != 7 {
		t.Errorf("the destination = %v, want the untouched map", prior)
	}
}

// TestDecodeRefusesTextThatIsNotUnicode pins the text rule: invalid UTF-8 and
// an escaped surrogate with no partner are refused, naming none of the body,
// while a noncharacter is valid Unicode a forge answer may carry.
func TestDecodeRefusesTextThatIsNotUnicode(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "an_invalid_byte_in_a_value", body: "{\"name\":\"secret\xff\"}"},
		{name: "an_invalid_byte_in_a_name", body: "{\"secret\xff\":\"a\"}"},
		{name: "a_lone_high_surrogate", body: `{"name":"secret\ud800"}`},
		{name: "a_lone_low_surrogate", body: `{"name":"secret\udc00"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			into := map[string]string{"x": "y"}
			err := Decode(metaRow, []byte(test.body), &into)
			if !refusedAs(err, jsonx.InvalidUTF8) {
				t.Fatalf("Decode(%q) = %v, want InvalidUTF8", test.body, err)
			}
			if !limits.DecodeRefused([]byte(test.body), err) {
				t.Errorf("limits.DecodeRefused(%v) = false, want true", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("error = %q, want none of the body in it", err)
			}
			if len(into) != 1 || into["x"] != "y" {
				t.Errorf("the destination = %v, want it untouched", into)
			}
		})
	}

	var into struct {
		Name string `json:"name"`
	}
	if err := Decode(metaRow, []byte(`{"name":"a\ufffeb"}`), &into); err != nil {
		t.Fatalf("Decode(a noncharacter) = %v, want nil", err)
	}
	if into.Name != "a\ufffeb" {
		t.Errorf("Name = %q, want the noncharacter kept", into.Name)
	}
}

// TestDecodeRefusedNamesTheDeterministicRefusals holds limits.DecodeRefused to
// jsonx's sentinels over Decode's own outputs on a JSON document: a repeated
// member, data after the value and a bound are refused again on a resend,
// while a body that is not JSON, a text page jsonx reads as a number, or a
// body not the destination's shape, is not a refusal.
func TestDecodeRefusedNamesTheDeterministicRefusals(t *testing.T) {
	type shaped struct {
		A int `json:"a"`
	}
	for _, test := range []struct {
		name string
		body []byte
		into func() any
		want bool
	}{
		{"a_repeated_member", []byte(`{"a":1,"a":2}`), func() any { return new(any) }, true},
		{"data_after_the_value", []byte(`{} x`), func() any { return new(any) }, true},
		{"elements_over_the_bound", numberArray(maxDecodeElements + 1), func() any { return new([]int) }, true},
		{"text_that_is_not_unicode", []byte(`{"a":"\ud800"}`), func() any { return new(any) }, true},
		{"a_body_that_is_not_json", []byte(`not json`), func() any { return new(any) }, false},
		{"a_text_page_opening_with_a_number", []byte("404 page not found\n"), func() any { return new(any) }, false},
		{"a_text_page_not_unicode", []byte("acc\xe8s refus\xe9"), func() any { return new(any) }, false},
		{"a_document_past_whitespace", []byte(" \r\n\t[1] 2"), func() any { return new(any) }, true},
		{"a_member_of_the_wrong_type", []byte(`{"a":"x"}`), func() any { return new(shaped) }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Decode(&Row{Name: "GET /meta"}, test.body, test.into())
			if err == nil {
				t.Fatal("Decode = nil, want an error")
			}
			if got := limits.DecodeRefused(test.body, err); got != test.want {
				t.Errorf("limits.DecodeRefused(%v) = %t, want %t", err, got, test.want)
			}
		})
	}
}
