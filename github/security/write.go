package security

import (
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// target is the route segments of alert id in repo, or the refusal of a
// class or id that names no alert, before any request.
func target(repo forgeapi.RepoRef, class Class, id string) ([]string, error) {
	if class.variant() == "" {
		return nil, seam.Invalid(seam.Say("no alert class named"))
	}
	if n, err := strconv.Atoi(id); err != nil || n < 1 || strconv.Itoa(n) != id {
		return nil, seam.Invalid(seam.Say("the id is not an alert number"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return nil, err
	}
	return append(segments, id), nil
}
