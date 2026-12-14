package forgeapi

import (
	"errors"
	"strings"
	"testing"
)

// graphql-ruby 2.6.10 answers a document naming a field the schema lacks
// with no data and one undefinedField entry per missing name
// (lib/graphql/static_validation/rules/fields_are_defined_on_type_error.rb:15-29);
// any other entry beside them is the document's own failure.
func TestGitLabBaseDocumentsTellASchemaRefusal(t *testing.T) {
	for name, test := range map[string]struct {
		answer string
		code   string
		kind   ErrorKind
	}{
		"every_entry_a_validation_code": {
			answer: `{"errors":[{"message":"Field 'mergeRequests' doesn't exist on type 'Project'","extensions":{"code":"undefinedField","typeName":"Project","fieldName":"mergeRequests"}}]}`,
			code:   CodeSchemaRefused, kind: KindUnsupported,
		},
		"another_entry_beside_it": {
			answer: `{"errors":[{"message":"Field 'mergeRequests' doesn't exist on type 'Project'","extensions":{"code":"undefinedField"}},{"message":"Query has complexity of 300, which exceeds max complexity of 250"}]}`,
			kind:   KindUpstream,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": test.answer})
			_, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != test.code || fe.Kind != test.kind {
				t.Fatalf("ListPRs = %v, want code %q, kind %v", err, test.code, test.kind)
			}
			if test.code != "" && !strings.Contains(fe.Evidence.Detail, "doesn't exist on type 'Project'") {
				t.Errorf("Evidence.Detail = %q, want the entry quoted", fe.Evidence.Detail)
			}
		})
	}
}
