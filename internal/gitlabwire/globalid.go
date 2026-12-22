package gitlabwire

import (
	"strconv"
	"strings"
)

// GlobalID is the model and the positive id of a GitLab global id,
// "gid://gitlab/<model>/<id>" with the id in decimal as GitLab writes it
// (https://docs.gitlab.com/development/api_graphql_styleguide/#global-ids),
// false for any other string.
func GlobalID(gid string) (model string, id int64, ok bool) {
	rest, found := strings.CutPrefix(gid, "gid://gitlab/")
	model, digits, _ := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(digits, 10, 64)
	if !found || model == "" || err != nil || id <= 0 || strconv.FormatInt(id, 10) != digits {
		return "", 0, false
	}
	return model, id, true
}
