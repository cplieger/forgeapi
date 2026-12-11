package creds

import (
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// maxGrantRepositories is the most repositories GitHub's token endpoint takes
// in one request, by name and by id together:
// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
const maxGrantRepositories = 500

// AppGrant is what an installation token may do: the named permissions,
// optionally over named repositories, or the installation's full grant
// through [FullGrant]. The zero value grants nothing and is refused.
type AppGrant struct {
	// Permissions maps a permission name to its level, "read", "write" or
	// "admin", such as "metadata": "read".
	Permissions map[string]string
	// Repositories are repository names under the installation's account.
	Repositories []string
	// RepositoryIDs are repository ids, each at least 1. Repositories and
	// RepositoryIDs together name at most 500; both empty means every
	// repository the installation can reach.
	RepositoryIDs []int64
	full          bool
}

// FullGrant asks for everything the installation holds, by name, so a
// forgotten field can never ask for it.
func FullGrant() AppGrant { return AppGrant{full: true} }

// checked answers a deep copy of g, refusing with
// [forgeapi.CodeAppGrantInvalid] a grant an App source does not send. Names
// are held to GitHub's form so no refusal needs to quote one.
func (g *AppGrant) checked() (AppGrant, error) {
	if g.full {
		if len(g.Permissions) > 0 || len(g.Repositories) > 0 || len(g.RepositoryIDs) > 0 {
			return AppGrant{}, grantInvalid("the full App grant has permissions or repositories filled in")
		}
		return FullGrant(), nil
	}
	if err := checkPermissions(g.Permissions); err != nil {
		return AppGrant{}, err
	}
	if err := checkRepositories(g.Repositories, g.RepositoryIDs); err != nil {
		return AppGrant{}, err
	}
	return AppGrant{
		Permissions: maps.Clone(g.Permissions), Repositories: slices.Clone(g.Repositories),
		RepositoryIDs: slices.Clone(g.RepositoryIDs),
	}, nil
}

func checkPermissions(perms map[string]string) error {
	if len(perms) == 0 {
		return grantInvalid("the App grant names no permission: name the permissions the source needs, or use FullGrant")
	}
	for name, level := range perms {
		if !permissionName(name) {
			return grantInvalid("an App grant permission name is not lowercase letters, digits and underscores")
		}
		switch level {
		case "read", "write", "admin":
		default:
			return grantInvalid("an App grant permission level is not read, write or admin")
		}
	}
	return nil
}

func checkRepositories(names []string, ids []int64) error {
	if len(names)+len(ids) > maxGrantRepositories {
		return grantInvalid("the App grant names more than 500 repositories by name and id")
	}
	for _, repo := range names {
		if !segment(repo) {
			return grantInvalid("an App grant repository is not one repository name")
		}
	}
	for _, id := range ids {
		if id < 1 {
			return grantInvalid("an App grant repository id is not positive")
		}
	}
	return nil
}

// tokenRequest is a narrowed grant as GitHub's token endpoint takes it.
type tokenRequest struct {
	Permissions   map[string]string `json:"permissions"`
	Repositories  []string          `json:"repositories,omitempty"`
	RepositoryIDs []int64           `json:"repository_ids,omitempty"`
}

// body is what the token request carries: nothing for the full grant, so
// GitHub grants the installation's own permissions over its own repositories.
func (g *AppGrant) body() any {
	if g.full {
		return nil
	}
	return tokenRequest{Permissions: g.Permissions, Repositories: g.Repositories, RepositoryIDs: g.RepositoryIDs}
}

// permissionName reports whether name has the form of GitHub's permission
// names.
func permissionName(name string) bool {
	return name != "" && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

// segment reports whether name is one path segment a request may carry: the
// library's path-value form, with no separator.
func segment(name string) bool {
	return !strings.Contains(name, "/") && forgeapi.ValidateRef(name) == nil
}

func grantInvalid(message string) error {
	return link.ErrorOf(transport.Local(forgeapi.CodeAppGrantInvalid, message))
}
