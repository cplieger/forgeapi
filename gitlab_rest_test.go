package forgeapi

import (
	"net/http"
	"testing"
)

// GitLab's offset writer sets X-Next-Page and the link field from one value
// (lib/gitlab/pagination/offset_header_builder.rb): X-Next-Page blank on the
// last page, rel=first always, rel=prev past page 1, rel=last where it
// counted the rows, rel=next where a page follows. The rows hold the reader
// to those answers, and to a refusal for every answer no writer of it sends.
func TestGitLabStatesNextReadsTheOffsetWritersVerdict(t *testing.T) {
	const (
		first = `<https://gitlab.example/api/v4/projects/7/issues?page=1&per_page=20>; rel="first"`
		last  = `<https://gitlab.example/api/v4/projects/7/issues?page=5&per_page=20>; rel="last"`
		last2 = `<https://gitlab.example/api/v4/projects/7/issues?page=2&per_page=20>; rel="last"`
		last3 = `<https://gitlab.example/api/v4/projects/7/issues?page=3&per_page=20>; rel="last"`
		prev  = `<https://gitlab.example/api/v4/projects/7/issues?page=2&per_page=20>; rel="prev"`
		next4 = `<https://gitlab.example/api/v4/projects/7/issues?page=4&per_page=20>; rel="next"`
		next5 = `<https://gitlab.example/api/v4/projects/7/issues?page=5&per_page=20>; rel="next"`
	)
	for _, test := range []struct {
		name     string
		next     []string
		link     []string
		more, ok bool
	}{
		{name: "both_fields_name_the_next_page", next: []string{"4"}, link: []string{prev + ", " + next4 + ", " + first + ", " + last}, more: true, ok: true},
		{name: "a_counted_last_page", next: []string{""}, link: []string{prev + ", " + first + ", " + last3}, ok: true},
		{name: "a_page_past_the_counted_last", next: []string{""}, link: []string{prev + ", " + first + ", " + last2}, ok: true},
		{name: "the_link_alone_ends_at_the_counted_last", link: []string{prev + ", " + first + ", " + last3}, ok: true},
		{name: "an_uncounted_last_page", next: []string{""}, link: []string{prev + ", " + first}, ok: true},
		{name: "the_link_lines_apart", next: []string{"4"}, link: []string{prev, next4, first}, more: true, ok: true},
		{name: "the_header_alone_names_the_next_page", next: []string{"4"}, more: true, ok: true},
		{name: "the_header_alone_blank", next: []string{""}, ok: true},
		{name: "the_header_padded_with_whitespace", next: []string{" \t4 "}, more: true, ok: true},
		{name: "the_link_alone_names_the_next_page", link: []string{next4 + ", " + first}, more: true, ok: true},
		{name: "the_link_alone_names_no_next_page", link: []string{prev + ", " + first}, ok: true},
		{name: "neither_field"},
		{name: "an_empty_link_alone", link: []string{""}},
		{name: "an_unrelated_link_alone", link: []string{`<https://gitlab.example/help>; rel="help"`}},
		{name: "an_anchored_first_link_alone", link: []string{first + `; anchor="/elsewhere"`}},
		{name: "a_blank_header_beside_a_next_link", next: []string{""}, link: []string{next4 + ", " + first}},
		{name: "a_blank_header_beside_a_later_last_page", next: []string{""}, link: []string{prev + ", " + first + ", " + last}},
		{name: "the_link_alone_names_a_later_last_page_and_no_next", link: []string{prev + ", " + first + ", " + last}},
		{name: "the_header_names_a_later_page", next: []string{"5"}, link: []string{first}},
		{name: "the_header_and_the_link_name_two_pages", next: []string{"4"}, link: []string{next5 + ", " + first}},
		{name: "the_header_names_a_page_the_link_ends_at", next: []string{"4"}, link: []string{prev + ", " + first}},
		{name: "the_header_repeated", next: []string{"4", "4"}, link: []string{next4}},
		{name: "the_header_not_a_number", next: []string{"four"}},
		{name: "a_keyset_link", link: []string{`<https://gitlab.example/api/v4/projects/7/repository/tags?cursor=v1.2.0&pagination=keyset>; rel="next", ` + first}},
		{name: "a_link_naming_the_page_twice", link: []string{`<https://gitlab.example/api/v4/projects/7/issues?page=4&page=4>; rel="next"`}},
		{name: "a_link_with_a_page_token", next: []string{"4"}, link: []string{`<https://gitlab.example/api/v4/projects/7/repository/tree?page=4&page_token=abc>; rel="next", ` + first}},
		{name: "a_link_with_a_keyset_cursor", next: []string{"4"}, link: []string{`<https://gitlab.example/api/v4/projects/7/repository/tags?page=4&cursor=v1.2.0>; rel="next", ` + first}},
		{name: "a_link_with_keyset_pagination", next: []string{"4"}, link: []string{`<https://gitlab.example/api/v4/projects/7/issues?page=4&pagination=keyset>; rel="next", ` + first}},
		{name: "zero_padded_numbers", next: []string{"04"}, link: []string{`<https://gitlab.example/api/v4/projects/7/issues?page=004&per_page=20>; rel="next", ` + first}, more: true, ok: true},
		{name: "a_signed_number", next: []string{"+4"}},
		{name: "a_link_field_that_does_not_parse", next: []string{"4"}, link: []string{`<https://gitlab.example/x?page=4; rel="next"`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			header := http.Header{}
			for _, v := range test.next {
				header.Add(gitlabHeaderNextPage, v)
			}
			for _, v := range test.link {
				header.Add(headerLink, v)
			}
			more, ok := gitlabStatesNext(header, 3)
			if more != test.more || ok != test.ok {
				t.Errorf("gitlabStatesNext(%v, 3) = (%v, %v), want (%v, %v)", header, more, ok, test.more, test.ok)
			}
		})
	}
}
