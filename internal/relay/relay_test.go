package relay

import (
	"encoding/json"
	"testing"
)

// Expected values come from the Relay cursor connections specification's
// PageInfo (hasNextPage: Boolean!, endCursor: String) as GitHub's GraphQL
// schema and graphql-ruby's GraphQL::Types::Relay::PageInfo, which GitLab's
// connections answer, declare it: a
// connection goes on only after a cursor, and a cursor already asked after
// reads the same page again.
func TestNextReadsTheConnectionsOwnVerdict(t *testing.T) {
	for _, test := range []struct {
		name, info string
		sent       []string
		next       string
		ok         bool
	}{
		{name: "the_end", info: `{"hasNextPage":false,"endCursor":null}`, ok: true},
		{name: "the_end_beside_a_cursor", info: `{"hasNextPage":false,"endCursor":"c2"}`, ok: true},
		{name: "a_page_after", info: `{"hasNextPage":true,"endCursor":"c2"}`, sent: []string{"c1"}, next: "c2", ok: true},
		{name: "a_first_page_with_a_page_after", info: `{"hasNextPage":true,"endCursor":"c1"}`, next: "c1", ok: true},
		{name: "no_has_next_page", info: `{"endCursor":"c2"}`},
		{name: "a_null_has_next_page", info: `{"hasNextPage":null,"endCursor":"c2"}`},
		{name: "no_page_info_fields", info: `{}`},
		{name: "more_with_a_null_cursor", info: `{"hasNextPage":true,"endCursor":null}`},
		{name: "more_with_no_cursor", info: `{"hasNextPage":true}`},
		{name: "more_with_an_empty_cursor", info: `{"hasNextPage":true,"endCursor":""}`},
		{name: "more_after_the_cursor_sent", info: `{"hasNextPage":true,"endCursor":"c1"}`, sent: []string{"c1"}},
		{name: "more_after_an_earlier_cursor", info: `{"hasNextPage":true,"endCursor":"c1"}`, sent: []string{"c1", "c2"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var p PageInfo
			if err := json.Unmarshal([]byte(test.info), &p); err != nil {
				t.Fatalf("Setup: decoding %s: %v", test.info, err)
			}
			if next, ok := p.Next(test.sent...); next != test.next || ok != test.ok {
				t.Errorf("Next(%q) of %s = %q, %t, want %q, %t", test.sent, test.info, next, ok, test.next, test.ok)
			}
		})
	}
}

func TestEndsOnlyOnAnObservedFalse(t *testing.T) {
	for info, want := range map[string]bool{
		`{"hasNextPage":false}`:                  true,
		`{"hasNextPage":false,"endCursor":"c1"}`: true,
		`{"hasNextPage":true,"endCursor":"c1"}`:  false,
		`{"hasNextPage":null}`:                   false,
		`{}`:                                     false,
		`{"hasNextPage":true,"endCursor":null}`:  false,
	} {
		var p PageInfo
		if err := json.Unmarshal([]byte(info), &p); err != nil {
			t.Fatalf("Setup: decoding %s: %v", info, err)
		}
		if got := p.Ends(); got != want {
			t.Errorf("Ends() of %s = %t, want %t", info, got, want)
		}
	}
}

func TestContinuesOnlyOnAnObservedTrue(t *testing.T) {
	for info, want := range map[string]bool{
		`{"hasNextPage":true,"endCursor":"c1"}`:  true,
		`{"hasNextPage":true,"endCursor":null}`:  true,
		`{"hasNextPage":false,"endCursor":"c1"}`: false,
		`{"hasNextPage":null}`:                   false,
		`{}`:                                     false,
	} {
		var p PageInfo
		if err := json.Unmarshal([]byte(info), &p); err != nil {
			t.Fatalf("Setup: decoding %s: %v", info, err)
		}
		if got := p.Continues(); got != want {
			t.Errorf("Continues() of %s = %t, want %t", info, got, want)
		}
	}
}
