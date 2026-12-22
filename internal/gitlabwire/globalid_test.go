package gitlabwire

import "testing"

func TestAGlobalIDNamesOneModelAndOnePositiveID(t *testing.T) {
	for _, test := range []struct {
		name, gid, model string
		id               int64
	}{
		{name: "a_project", gid: "gid://gitlab/Project/42", model: "Project", id: 42},
		{name: "a_model_in_a_module", gid: "gid://gitlab/Ci::Pipeline/7", model: "Ci::Pipeline", id: 7},
		{name: "a_nested_module", gid: "gid://gitlab/Namespaces::UserNamespace/9", model: "Namespaces::UserNamespace", id: 9},
		{name: "the_largest_id", gid: "gid://gitlab/Project/9223372036854775807", model: "Project", id: 9223372036854775807},
		{name: "empty", gid: ""},
		{name: "a_bare_number", gid: "42"},
		{name: "a_model_and_id_alone", gid: "Project/5"},
		{name: "no_model", gid: "gid://gitlab/42"},
		{name: "an_empty_model", gid: "gid://gitlab//42"},
		{name: "no_id", gid: "gid://gitlab/Project/"},
		{name: "zero", gid: "gid://gitlab/Project/0"},
		{name: "negative", gid: "gid://gitlab/Project/-3"},
		{name: "past_int64", gid: "gid://gitlab/Project/9223372036854775808"},
		{name: "not_a_number", gid: "gid://gitlab/Project/4x2"},
		{name: "a_sign", gid: "gid://gitlab/Project/+5"},
		{name: "a_leading_zero", gid: "gid://gitlab/Project/007"},
		{name: "a_path_after_the_model", gid: "gid://gitlab/Project/a/5"},
		{name: "another_app", gid: "gid://other/Project/5"},
	} {
		t.Run(test.name, func(t *testing.T) {
			model, id, ok := GlobalID(test.gid)
			if model != test.model || id != test.id || ok != (test.id > 0) {
				t.Errorf("GlobalID(%q) = (%q, %d, %v), want (%q, %d, %v)", test.gid, model, id, ok, test.model, test.id, test.id > 0)
			}
		})
	}
}
