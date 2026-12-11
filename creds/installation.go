package creds

import (
	"github.com/cplieger/forgeapi/v3"
)

// selector is which way an [Installation] names its installation.
type selector int

const (
	// The zero Installation names nothing and is refused.
	_ selector = iota
	selectByID
	selectUser
	selectOrg
	selectRepo
	selectOnly
	selectEnterprise
)

// Installation names the one GitHub App installation an App source mints
// for, in the way its consumer knows it. Build one with [InstallationByID],
// [InstallationOfUser], [InstallationOfOrg], [InstallationOfRepo],
// [InstallationOfEnterprise] or [OnlyInstallation]; the zero value names
// nothing and is refused.
type Installation struct {
	name string
	id   int64
	by   selector
}

// InstallationByID names the installation by its ID, so no lookup is sent.
func InstallationByID(id int64) Installation { return Installation{id: id, by: selectByID} }

// InstallationOfUser names the App's installation on the user account login,
// looked up at GET /users/{login}/installation.
func InstallationOfUser(login string) Installation {
	return Installation{name: login, by: selectUser}
}

// InstallationOfOrg names the App's installation on the organization login,
// looked up at GET /orgs/{login}/installation.
func InstallationOfOrg(login string) Installation {
	return Installation{name: login, by: selectOrg}
}

// InstallationOfRepo names the App's installation that reaches the repository
// fullName, spelled owner/repo as GitHub spells it, looked up at
// GET /repos/{owner}/{repo}/installation.
func InstallationOfRepo(fullName string) Installation {
	return Installation{name: fullName, by: selectRepo}
}

// InstallationOfEnterprise names the App's installation on the GitHub
// Enterprise Cloud enterprise slug, looked up at
// GET /enterprises/{enterprise}/installation. GitHub Enterprise Server
// documents no such route, and an enterprise installation's token cannot be
// narrowed, so its source takes only [FullGrant].
func InstallationOfEnterprise(slug string) Installation {
	return Installation{name: slug, by: selectEnterprise}
}

// OnlyInstallation names the App's one installation, looked up at
// GET /app/installations, which must list exactly one.
func OnlyInstallation() Installation { return Installation{by: selectOnly} }

// check refuses with [forgeapi.CodeAppGrantInvalid] a selector that names no
// installation, without quoting it.
func (in *Installation) check() error {
	switch in.by {
	case selectByID:
		if in.id <= 0 {
			return grantInvalid("the installation ID is not positive")
		}
	case selectUser, selectOrg:
		if !segment(in.name) {
			return grantInvalid("the installation's account login is not one account name")
		}
	case selectEnterprise:
		if !segment(in.name) {
			return grantInvalid("the installation's enterprise is not one enterprise slug")
		}
	case selectRepo:
		if forgeapi.ValidateSelector(forgeapi.FamilyGitHub, in.name) != nil {
			return grantInvalid("the installation's repository is not a GitHub owner and name")
		}
	case selectOnly:
	default:
		return grantInvalid("the installation selector is the zero Installation")
	}
	return nil
}
