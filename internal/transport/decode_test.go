package transport

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/jsonx"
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

// TestDecodeRefusesABodyOverTheElementBound is the statement the element bound
// makes: the constant reaches the decode, so a body inside the byte cap is
// still refused for carrying too many elements.
func TestDecodeRefusesABodyOverTheElementBound(t *testing.T) {
	at := numberArray(maxDecodeElements)
	over := numberArray(maxDecodeElements + 1)
	if len(over) > maxBodyBytes {
		t.Fatalf("Setup: the fixture is %d bytes, which the body cap of %d would refuse first", len(over), maxBodyBytes)
	}

	var got []int
	if err := Decode(at, &got); err != nil {
		t.Fatalf("a body of %d elements = %v, want nil", maxDecodeElements, err)
	}
	if len(got) != maxDecodeElements {
		t.Fatalf("decoded %d elements, want %d", len(got), maxDecodeElements)
	}

	prior := []int{7}
	err := Decode(over, &prior)
	if !errors.Is(err, jsonx.ErrLimit) {
		t.Fatalf("a body of %d elements = %v, want the element bound", maxDecodeElements+1, err)
	}
	le, ok := errors.AsType[*jsonx.LimitError](err)
	if !ok || le.Kind != jsonx.KindElements {
		t.Errorf("error = %v, want a *jsonx.LimitError of KindElements", err)
	}
	if le != nil && le.Limit != maxDecodeElements {
		t.Errorf("the bound reported = %d, want the constant %d", le.Limit, maxDecodeElements)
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
			err := Decode([]byte(test.body), &into)
			if !errors.Is(err, jsonx.ErrTrailingData) {
				t.Fatalf("Decode(%q) = %v, want ErrTrailingData", test.body, err)
			}
			if into != nil {
				t.Errorf("the destination = %v, want it untouched", into)
			}
		})
	}
}

// TestDecodeRefusesARepeatedKey pins the refusal a forge response carrying two
// spellings of one field now gets, instead of one field silently filled from
// the second occurrence.
func TestDecodeRefusesARepeatedKey(t *testing.T) {
	var into struct {
		ID int `json:"id"`
	}
	err := Decode([]byte(`{"id":1,"ID":2}`), &into)
	if !errors.Is(err, jsonx.ErrDuplicateKey) {
		t.Fatalf("Decode = %v, want ErrDuplicateKey", err)
	}
	if into.ID != 0 {
		t.Errorf("the destination = %+v, want it untouched", into)
	}
}

// TestDecodeRefusedNamesTheDeterministicRefusals holds DecodeRefused to
// jsonx's sentinels over Decode's own outputs: a repeated member, data after
// the value and a bound are refused again on a resend, while a body that is
// not JSON, or not the destination's shape, is not a refusal.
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
		{"a_body_that_is_not_json", []byte(`not json`), func() any { return new(any) }, false},
		{"a_member_of_the_wrong_type", []byte(`{"a":"x"}`), func() any { return new(shaped) }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Decode(test.body, test.into())
			if err == nil {
				t.Fatal("Decode = nil, want an error")
			}
			if got := DecodeRefused(err); got != test.want {
				t.Errorf("DecodeRefused(%v) = %t, want %t", err, got, test.want)
			}
		})
	}
}
