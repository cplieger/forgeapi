package spec

// The rows of github/apps.

const pkgApps = "github/apps"

// poolIntegrationManifest is the pool GitHub charges a manifest conversion
// to (https://docs.github.com/en/rest/rate-limit/rate-limit#get-rate-limit-status-for-the-authenticated-user).
const poolIntegrationManifest = "integration_manifest"

// droppedRepo is the member of a GitHub repository record that carries a
// credential: a clone token GitHub sends a caller with push access.
var droppedRepo = []string{"temp_clone_token"}

// The manifest conversion's row holds no floor although every GHES edition
// serves it: a floored row reads the instance's version first, under the
// client's credential, which the conversion must never send.
func appsEntries() []Entry {
	list := Requests{Min: 1, Max: 2, Paged: true}
	one := Requests{Min: 1, Max: 2}
	installation := "/app/installations/{installation_id}"
	userRepos := "/user/installations/{installation_id}/repositories"
	paged := read("page", "per_page")
	entry := func(method string, requests Requests, row Row, more string) extensionOp {
		return extensionOp{method, single(method, row.Name+more, requests, &row)}
	}
	inventory := func(row Row) Row {
		row.WholeGrant, row.Dropped = true, droppedRepo
		return row
	}
	membership := func(op extensionOp) extensionOp {
		op.entry.Rows = append(op.entry.Rows, read()("GET /repos/{owner}/{repo}/installation"))
		return op
	}
	installations := paged("GET /user/installations")
	installations.Spans = SpansOwners
	userList := paged("GET " + userRepos)
	userList.Spans, userList.Dropped = SpansOne, droppedRepo
	ops := []extensionOp{
		entry("apps.ReadApp", one, read()("GET /app"), ", under the App's JWT"),
		entry("apps.ListInstallations", list, paged("GET /app/installations"), ", under the App's JWT"),
		entry("apps.ReadInstallation", one, read()("GET "+installation), ", under the App's JWT, a 404 read as an installation gone"),
		entry("apps.DeleteInstallation", one, write("DELETE "+installation), ", under the App's JWT, a 404 read as already deleted"),
		entry("apps.SuspendInstallation", one, write("PUT "+installation+"/suspended"), ", under the App's JWT"),
		entry("apps.UnsuspendInstallation", one, write("DELETE "+installation+"/suspended"), ", under the App's JWT"),
		entry("apps.ListInstallationRepos", list, inventory(paged("GET /installation/repositories")),
			", under an installation token whose source reports the installation's whole grant"),
		membership(entry("apps.ReadInstallationRepo", Requests{Min: 1, Max: 3}, inventory(read()("GET /repositories/{id}")),
			", under an installation token whose source reports the installation's whole grant, a 404 read as a repository gone; "+
				"on a public repository, then GET /repos/{owner}/{repo}/installation, under the App's JWT the source signs with its App key, "+
				"a 404 or another installation's id read as a repository gone")),
		entry("apps.ListUserInstallations", list, installations, ", under an App user token"),
		entry("apps.ListUserInstallationRepos", list, userList, ", under an App user token"),
		entry("apps.AddUserInstallationRepo", one, write("PUT "+userRepos+"/{repository_id}"), ", under an App user token"),
		entry("apps.RemoveUserInstallationRepo", one, write("DELETE "+userRepos+"/{repository_id}"), ", under an App user token"),
		entry("apps.ConvertManifest", one, Row{
			Name: "POST /app-manifests/{code}/conversions", Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialNever,
			Pool: poolIntegrationManifest, Estimate: 1, Points: 5, Redirect: RedirectNone,
			Dropped: []string{"/client_secret", "/webhook_secret"},
		}, ", sending no credential: the code in its path is the credential, sent once"),
	}
	out := make([]Entry, 0, len(ops)*len(Products))
	for i := range ops {
		out = append(out, githubOnly(pkgApps, ops[i].method, &ops[i].entry)...)
	}
	return out
}
