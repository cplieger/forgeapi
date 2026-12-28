package spec

// attestationsEntries is github/attestations' one read, which no GHES
// description lists
// (https://docs.github.com/en/rest/repos/attestations#list-attestations).
// The bundles' own reads go to GitHub's file store, which bills nothing, so
// no row names them.
func attestationsEntries() []Entry {
	row := githubRead("GET /repos/{owner}/{repo}/attestations/{subject_digest}", "", queryPerPage, "after", "predicate_type")
	row.Credential, row.Spans, row.HostedOnly = CredentialOptional, SpansOne, true
	list := single("attestations.List", row.Name+", with the predicate type where the call names one; then, for each bundle the answer names by address alone, one GET of that address on GitHub's file store, without the credential",
		Requests{Min: 1, Max: 2, Paged: true}, &row)
	return githubOnly("github/attestations", "attestations.List", &list)
}
