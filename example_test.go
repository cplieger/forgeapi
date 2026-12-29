package forgeapi_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// Example lists the repositories a personal access token reaches and reads
// the first back by its reference. It is the whole shape of a call against
// this library: open a connection's client and close it when done, call the
// operation and branch on the error's code.
//
// The example carries no Output comment, so the toolchain compiles it and does not
// run it. What it is here to prove is that the published surface holds together at
// the call site, which no prose can state and a build can.
func Example() {
	ctx := context.Background()

	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret("a-personal-access-token"))
	if err != nil {
		fmt.Println(err)
		return
	}
	conn.Credential = src
	client, err := forgeapi.Open(ctx, conn)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer client.Close()

	repos, err := client.ListRepos(ctx, forgeapi.WithPageBound(1))
	var ferr *forgeapi.Error
	switch {
	case errors.As(err, &ferr):
		// Branch on the code, never on the message, which is upstream's own text.
		fmt.Printf("%s answered %s\n", ferr.Op, ferr.Code)
		return
	case err != nil:
		fmt.Println(err)
		return
	}

	if len(repos.Items) == 0 {
		return
	}

	repo, err := client.ReadRepo(ctx, forgeapi.ByRef(repos.Items[0].Ref))
	switch {
	case errors.As(err, &ferr) && ferr.Code == forgeapi.CodeRepoOrPRNotVisible:
		fmt.Println("the repository is gone or out of the token's sight")
		return
	case err != nil:
		fmt.Println(err)
		return
	}
	fmt.Println(repo.Ref.Selector, repo.ForgeID, repo.Owner.Login)
}

// ExampleRepoAt mints the reference to a project a configuration names by its
// path, with no request. Its ID is the one the forge's answer carries for the
// same path, whatever its ASCII case.
func ExampleRepoAt() {
	ref, err := forgeapi.RepoAt(forgeapi.FamilyGitLab, "Group/Sub/Project")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(ref.Selector, ref.ID)
	// Output: Group/Sub/Project v1.67726f75702f7375622f70726f6a656374
}

// ExampleParseRemote keys two spellings of one repository alike; only the https
// remote has a web origin.
func ExampleParseRemote() {
	for _, raw := range []string{"git@GitLab.com:group/sub/app.git", "https://gitlab.com:8443/group/sub/app"} {
		r, ok := forgeapi.ParseRemote(raw)
		fmt.Printf("%v %s owner=%s name=%s web=%q\n", ok, r.Key(), r.Owner(), r.Name(), r.WebOrigin)
	}
	// Output:
	// true gitlab.com/group/sub/app owner=group/sub name=app web=""
	// true gitlab.com/group/sub/app owner=group/sub name=app web="https://gitlab.com:8443"
}
