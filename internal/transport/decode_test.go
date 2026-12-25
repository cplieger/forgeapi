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

// TestDecodeRefusesTooManyValues states the bound: a list of 299,999 numbers
// decodes and one more is refused, though its bytes would pass.
func TestDecodeRefusesTooManyValues(t *testing.T) {
	var got []int
	if err := Decode(decodeRow, numberArray(299_999), &got); err != nil || len(got) != 299_999 {
		t.Fatalf("a list of 299,999 = %d numbers, %v, want them all", len(got), err)
	}
	prior := []int{7}
	if err := Decode(decodeRow, numberArray(300_000), &prior); !errors.Is(err, jsonx.ErrTooMany) || len(prior) != 1 {
		t.Errorf("a list of 300,000 = %d numbers, %v, want ErrTooMany and the destination untouched", len(prior), err)
	}
}

// TestDecodeRefusesADocumentReadersDisagreeOn holds a second value, a name
// that stands twice and text that is not Unicode to a refusal: another reader
// of the same bytes could see another document.
func TestDecodeRefusesADocumentReadersDisagreeOn(t *testing.T) {
	for name, body := range map[string]string{
		"a_second_object": `{"name":"a"} {"name":"b"}`, "a_second_list": `[1] [2]`, "a_repeated_name": `{"name":"a","name":"b"}`,
		"an_invalid_byte_in_a_value": "{\"name\":\"secret\xff\"}", "an_invalid_byte_in_a_name": "{\"secret\xff\":\"a\"}",
		"a_lone_surrogate": `{"name":"secret\ud800"}`,
	} {
		t.Run(name, func(t *testing.T) {
			var into any
			if err := Decode(metaRow, []byte(body), &into); err == nil || !limits.DecodeRefused([]byte(body), err) {
				t.Errorf("Decode(%q) = %v, want a refusal a resend meets again", body, err)
			}
		})
	}
	var into struct {
		ID int `json:"id"`
	}
	if err := Decode(decodeRow, []byte(`{"id":1,"ID":2}`), &into); err == nil {
		t.Error("one field in two spellings was read, and one of them lost")
	}
	var kept map[string]int
	if err := Decode(metaRow, []byte(`{"Bug":1,"bug":2}`), &kept); err != nil || len(kept) != 2 {
		t.Errorf("two names of a map = %v, %v, want both", kept, err)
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
