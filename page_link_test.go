package forgeapi

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
)

// The rows hold the reader to RFC 8288 section 3 and RFC 9110 section 5.6:
// a field it reads names the next target or none, and whether an unanchored
// link names first, prev or last; any other field is refused, never read as
// a list's end.
func TestParseNextLinkReadsTheLinkFieldGrammar(t *testing.T) {
	for _, test := range []struct {
		name   string
		lines  []string
		target string
		query  string
		last   string
		linked bool
		paged  bool
		unread bool
	}{
		{name: "no_field"},
		{name: "empty_elements", lines: []string{"", ", ,"}},
		{name: "previous_only", lines: []string{`</x?after=a>; rel="prev"`}, paged: true},
		{name: "first_only", lines: []string{`</x?page=1>; rel="first"`}, paged: true},
		{name: "an_anchored_first", lines: []string{`</x?page=1>; rel=first; anchor="/else"`}},
		{name: "an_unrelated_relation", lines: []string{`</x?page=1>; rel="alternate"`}},
		{name: "a_later_rel_or_an_extension_parameter", lines: []string{`</x?after=a>; rel=prev; x-rel=next; rel=next`}, paged: true},
		{name: "an_extension_relation", lines: []string{`</x?after=a>; rel="urn:example:next"`}},
		{name: "canonical", lines: []string{`<https://x/t?page_token=a>; rel="next", <https://x/t?page_token=z>; rel="last"`}, target: "https://x/t?page_token=a", query: "page_token=a", last: "https://x/t?page_token=z", linked: true, paged: true},
		{name: "two_last_links", lines: []string{`</x?page=5>; rel=last, </x?page=6>; rel=last`}, last: "/x?page=5", paged: true},
		{name: "an_anchored_last_then_another", lines: []string{`</x?page=5>; rel=last; anchor="/else", </x?page=6>; rel=last`}, last: "/x?page=6", paged: true},
		{name: "a_token_relation_and_a_comma_in_the_target", lines: []string{`</x?after=b&label=a,b>; rel=next`}, target: "/x?after=b&label=a,b", query: "after=b&label=a,b", linked: true},
		{name: "a_quoted_pair", lines: []string{`</x?after=b>; rel="ne\xt"`}, target: "/x?after=b", query: "after=b", linked: true},
		{name: "several_lines_and_whitespace", lines: []string{`, </x?after=a>; rel=prev, `, "\t, </x?after=b> \t; \tREL\t = \t\"last Next\" ,"}, target: "/x?after=b", query: "after=b", last: "/x?after=b", linked: true, paged: true},
		{name: "a_decoy_in_a_quoted_value", lines: []string{`</x?after=a>; title="look \", </x?after=wrong>; rel=next"; rel=prev, </x?after=b>; rel=next`}, target: "/x?after=b", query: "after=b", linked: true, paged: true},
		{name: "extension_parameters", lines: []string{`</x?after=b>; title="a, b"; type="text/plain"; flag; rel=next`}, target: "/x?after=b", query: "after=b", linked: true},
		{name: "obs_text_and_a_later_bare_rel", lines: []string{"</x?after=b>; title=\"\xff\"; rel=next; rel"}, target: "/x?after=b", query: "after=b", linked: true},
		{name: "an_anchored_link_of_another_relation", lines: []string{`</x?after=a>; rel=prev; anchor="/else", </x?after=b>; rel=next`}, target: "/x?after=b", query: "after=b", linked: true},
		{name: "encoded_brackets", lines: []string{`</x?after=%3C%3E%C3%A9>; rel=next`}, target: "/x?after=%3C%3E%C3%A9", query: "after=%3C%3E%C3%A9", linked: true},
		{name: "no_query", lines: []string{`</x>; rel=next`}, target: "/x", linked: true},
		{name: "an_empty_reference", lines: []string{`<>; rel=next`}, target: "", linked: true},
		{name: "relations_between_two_spaces", lines: []string{`</x?after=b>; rel="prev  next"`}, target: "/x?after=b", query: "after=b", linked: true, paged: true},
		{name: "an_extension_relation_beside_next", lines: []string{`</x?after=b>; rel="https://example.com/rel/x Next"`}, target: "/x?after=b", query: "after=b", linked: true},
		{name: "an_escape_that_does_not_parse", lines: []string{`</x?after=%zz>; rel=next`}, unread: true},
		{name: "a_malformed_target_on_another_relation", lines: []string{`</x%zz>; rel=prev, </x?after=b>; rel=next`}, unread: true},
		{name: "a_target_on_another_relation_that_does_not_parse", lines: []string{`<https://[::1/x>; rel=prev, </x?after=b>; rel=next`}, unread: true},
		{name: "a_byte_outside_rfc_3986_in_the_target", lines: []string{`</x?after=a|b>; rel=next`}, unread: true},
		{name: "a_relation_name_outside_the_registered_form", lines: []string{`</x?after=b>; rel="next invalid_name"`}, unread: true},
		{name: "a_comma_inside_a_relation", lines: []string{`</x?after=b>; rel="next,prev"`}, unread: true},
		{name: "a_leading_space_in_a_relation_list", lines: []string{`</x?after=b>; rel=" next"`}, unread: true},
		{name: "a_trailing_space_in_a_relation_list", lines: []string{`</x?after=b>; rel="next "`}, unread: true},
		{name: "a_relation_name_led_by_a_digit", lines: []string{`</x?after=b>; rel="2nd next"`}, unread: true},
		{name: "an_extension_relation_outside_rfc_3986", lines: []string{`</x?after=b>; rel="urn:x|y next"`}, unread: true},
		{name: "two_links_with_no_comma", lines: []string{`</x?after=b>; rel=next </y>; rel=prev`}, unread: true},
		{name: "a_malformed_element_after_the_next_link", lines: []string{`</x?after=b&label=a,b>; rel=next, </broken`}, unread: true},
		{name: "an_unclosed_quote", lines: []string{`</x?after=a>; title="open, </x?after=b>; rel="next"`}, unread: true},
		{name: "junk_after_a_relation", lines: []string{`</x?after=b>; rel="next"?junk`}, unread: true},
		{name: "a_bare_first_rel", lines: []string{`</x?after=b>; rel; rel=next`}, unread: true},
		{name: "two_next_links", lines: []string{`</x?after=b>; rel=next`, `</x?after=b>; rel=next`}, unread: true},
		{name: "a_malformed_line_after_the_next_link", lines: []string{`</x?after=b>; rel=next`, `</broken`}, unread: true},
		{name: "an_anchored_next_link", lines: []string{`</x?after=b>; rel=next; anchor="/else"`}, unread: true},
		{name: "no_rel", lines: []string{`</x?after=b>; title=draft`}, unread: true},
		{name: "an_empty_rel", lines: []string{`</x?after=b>; rel=""`}, unread: true},
		{name: "a_tab_between_relations", lines: []string{"</x?after=b>; rel=\"last\tnext\""}, unread: true},
		{name: "an_unquoted_relation_list", lines: []string{`</x?after=b>; rel=last next`}, unread: true},
		{name: "an_empty_value", lines: []string{`</x?after=b>; rel=next; title=`}, unread: true},
		{name: "a_name_outside_the_token_bytes", lines: []string{"</x?after=b>; rel=next; ti\xfftle=x"}, unread: true},
		{name: "a_dangling_escape", lines: []string{`</x?after=b>; rel=next; title="x\`}, unread: true},
		{name: "an_unterminated_quoted_value", lines: []string{`</x?after=b>; rel=next; title="x`}, unread: true},
		{name: "a_control_byte_in_a_quoted_value", lines: []string{"</x?after=b>; rel=next; title=\"x\x01\""}, unread: true},
		{name: "no_target", lines: []string{`rel="next"`}, unread: true},
		{name: "a_query_after_the_relation", lines: []string{`rel="next"?after=a`}, unread: true},
		{name: "an_unbracketed_target", lines: []string{`/x?after=b; rel=next`}, unread: true},
		{name: "an_unclosed_target", lines: []string{`</x?after=b; rel=next`}, unread: true},
		{name: "a_raw_open_bracket_in_the_target", lines: []string{`</x?after=a<b>; rel=next`}, unread: true},
		{name: "a_raw_close_bracket_in_the_target", lines: []string{`</x?after=a>b>; rel=next`}, unread: true},
		{name: "a_space_in_the_target", lines: []string{`</x?after=a b>; rel=next`}, unread: true},
		{name: "a_byte_past_ascii_in_the_target", lines: []string{"</x?after=\xff>; rel=next"}, unread: true},
		{name: "a_target_that_does_not_parse", lines: []string{`<https://[::1/x?after=b>; rel=next`}, unread: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			next, last, paged, err := parseNextLink(http.Header{headerLink: test.lines})
			got, query, lastGot := "", "", ""
			if next != nil {
				got, query = next.String(), next.RawQuery
			}
			if last != nil {
				lastGot = last.String()
			}
			if errors.Is(err, errLinkUnread) != test.unread || (err != nil && !test.unread) || (next != nil) != test.linked || got != test.target || query != test.query || lastGot != test.last || paged != test.paged {
				t.Errorf("parseNextLink(%q) = (%q, query %q, last %q, linked %v, paged %v, %v), want %q, query %q, last %q, linked %v, paged %v, unread %v", test.lines, got, query, lastGot, next != nil, paged, err, test.target, test.query, test.last, test.linked, test.paged, test.unread)
			}
		})
	}
}

func TestLinkTokenIsTheOneValueAWellFormedQueryHolds(t *testing.T) {
	for query, want := range map[string]string{
		"after=b":                "b",
		"after=%3C&label=a":      "<",
		"after=b&after=c":        "",
		"after=":                 "",
		"label=a":                "",
		"after=b&label=%zz":      "",
		"after=b&label=a;b":      "",
		"label=a&after=b&page=2": "b",
	} {
		if got := linkToken(&url.URL{Path: "/x", RawQuery: query}, "after"); got != want {
			t.Errorf("linkToken(%q, after) = %q, want %q", query, got, want)
		}
	}
}
