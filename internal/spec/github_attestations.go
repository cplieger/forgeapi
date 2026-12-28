package spec

// attestationsEntries is github/attestations' one read, which no GHES
// description lists
// (https://docs.github.com/en/rest/repos/attestations#list-attestations).
// The bundles' own reads go to GitHub's file store, which bills nothing, so
// no row names them.
func attestationsEntries() []Entry {
	row := githubRead("GET /repos/{owner}/{repo}/attestations/{subject_digest}", "", queryPerPage, "after", "predicate_type")
	row.Credential, row.Spans, row.HostedOnly = CredentialOptional, SpansOne, true
	repo := githubRead("GET /repos/{owner}/{repo}", "")
	repo.Credential, repo.Dropped = CredentialOptional, droppedRepo
	list := single("attestations.List", row.Name+", with the predicate type where the call names one; on its 404, then GET /repos/{owner}/{repo}, which tells a repository with no attestation from a missing one; then, for each bundle the answer names by address alone, one GET of that address on GitHub's file store, without the credential and not counted here",
		Requests{Min: 1, Max: 3, Paged: true}, &row)
	list.Rows = append(list.Rows, repo)
	return githubOnly("github/attestations", "attestations.List", &list)
}
