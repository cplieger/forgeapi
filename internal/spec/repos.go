package spec

// The repository and account fields each product's record carries, added to
// the Whoami, ReadRepo and ListRepos entries.

// The repository and account reads' methods.
const (
	methodWhoami    = "Client.Whoami"
	methodReadRepo  = "Client.ReadRepo"
	methodListRepos = "Client.ListRepos"
)

// withRepoFields is table with each Whoami, ReadRepo and ListRepos entry's
// departures for the repository and account fields its product does not
// send.
func withRepoFields(table []Entry) []Entry {
	for i := range table {
		e := &table[i]
		switch e.Method {
		case methodWhoami:
			e.Departures = append(e.Departures, accountFields(e.Product)...)
		case methodReadRepo:
			e.Departures = append(e.Departures, repoFields(e.Product, "", false)...)
		case methodListRepos:
			e.Departures = append(e.Departures, repoFields(e.Product, "Items[].", true)...)
		}
	}
	return table
}

// accountFields is the departure of each account field product p does not
// send.
func accountFields(p Product) []Departure {
	switch p {
	case Gitea:
		return []Departure{{Field: "Kind, before 28", Kind: CannotSupply, Says: "AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type"}}
	case Forgejo:
		return []Departure{{Field: "Kind", Kind: CannotSupply, Says: "AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one"}}
	case GitHub, GitLab:
	}
	return nil
}

// repoFields is the departure of each repository field product p does not
// send, prefixed with prefix, on a list where list is set.
func repoFields(p Product, prefix string, list bool) []Departure {
	var out []Departure
	none := func(field, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: CannotSupply, Says: says})
	}
	switch p {
	case GitHub:
		none("ArchivedAt", "zero: the REST repository record carries no archive time; the owner-scoped list's document reads archivedAt")
		none("Empty", "false: the REST repository record carries no emptiness; the owner-scoped list's document reads isEmpty")
		if list {
			none("Parent", "zero without WithOwner: the list's rows are the repository schema, which carries no parent; ReadRepo and the owner-scoped list's document read it")
		}
	case GitLab:
		none("PushedAt", "zero: the project entities carry no push time; last_activity_at is UpdatedAt")
		none("ArchivedAt", "zero: the project entities carry archived and no archive time (lib/api/entities/project.rb:49)")
		none("IsTemplate", "false: a GitLab project carries no template flag")
	case Gitea, Forgejo:
		none("PushedAt", "zero: the repository record carries no push time (modules/structs/repo.go)")
	}
	return out
}

// gitlabProjectSpelling is the departure of a GitLab project's reference,
// which carries its namespace path.
var gitlabProjectSpelling = Departure{Field: fieldRef, Kind: DiffersInSpelling, Says: "namespace path selector"}
