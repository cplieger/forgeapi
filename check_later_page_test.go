package forgeapi

import (
	"errors"
	"strings"
	"testing"
)

func TestTheCheckWalksJudgeALaterPageBeforeTheyReadItsCommitAsLost(t *testing.T) {
	tree := strings.Replace(githubRollupPage, `"object":{"__typename":"Commit"`, `"object":{"__typename":"Tree"`, 1)
	nulled, _, _ := strings.Cut(githubRollupPage, `"object":{"__typename":"Commit"`)
	nulled += `"object":null}}}`
	unnamed := strings.Replace(nulled, `"nameWithOwner":"example/example"`, `"nameWithOwner":""`, 1)
	replaced := strings.Replace(nulled, `"databaseId":7`, `"databaseId":8`, 1)
	for _, walk := range githubCheckWalks(t) {
		for _, test := range []struct {
			name, page string
			code       string
		}{
			{name: "a_null_commit_beside_an_error", page: githubWithErrors(nulled, githubDocErr("INTERNAL", ""))},
			{name: "another_object_beside_an_error", page: githubWithErrors(tree, githubDocErr("INTERNAL", "")), code: CodeAnswerMismatch},
			{name: "a_null_commit_in_a_repository_without_its_name", page: githubWithErrors(unnamed, githubDocErr("INTERNAL", "")), code: CodeValidation},
			{name: "a_null_commit_in_another_repository", page: githubWithErrors(replaced, githubDocErr("INTERNAL", "")), code: CodeAnswerMismatch},
		} {
			t.Run(walk.name+"/"+test.name, func(t *testing.T) {
				first := withPageInfo(t, walk.first, pageInfoAfterC1)
				h := githubNewHarness(t, nil)
				sent := githubChecksPager(t, h, func(n int) string {
					if n == 1 {
						return first
					}
					return test.page
				})
				got, err := walk.read(h.client)
				var fe *Error
				switch {
				case test.code != "":
					if !errors.As(err, &fe) || fe.Code != test.code || len(sent()) != 2 {
						t.Fatalf("a second page with %s = %v after %d page(s), want code %q", test.name, err, len(sent()), test.code)
					}
				case err != nil:
					t.Fatalf("a second page with %s = %v, want no error", test.name, err)
				case got.partial == nil || got.partial.Reason != PartialGraphQLPartial || got.state != CheckUnknown || got.total != 0 || (got.contexts != -1 && got.contexts != 1):
					t.Errorf("a second page whose commit an error nulled = %+v, want graphql_partial, no verdict, no count, the first page's one context kept", got)
				}
			})
		}
	}
}
