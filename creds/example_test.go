package creds_test

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/sealed/v2"
)

// Example signs a person in with GitHub's device grant, saves the answered
// record in a file store sealed under the app's key file, and opens a client
// on the stored source.
//
// The examples carry no Output comment, so the toolchain compiles them and
// does not run them: running them would start a sign-in or mint a token at
// github.com.
func Example() {
	ctx := context.Background()

	keys, err := sealed.OpenKeyFile(ctx, "/var/lib/example/keys/sealing.key")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer keys.Close() // after the store, which seals with its Sealer
	if keys.Sealer().KeyIDs().Current == "" {
		// Only a new install creates a key: a record sealed under a key the
		// file lost opens under no other, so that file is restored instead.
		if err := keys.Create(ctx); err != nil {
			fmt.Println(err)
			return
		}
	}
	store, err := creds.OpenFileStore("/var/lib/example/credentials", creds.WithSealer(keys.Sealer()))
	if err != nil {
		fmt.Println(err)
		return
	}
	defer store.Close()

	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	grant, err := creds.StartDeviceGrant(ctx, conn, forgeapi.FamilyGitHub, creds.GrantRequest{ClientID: "Iv1.your-oauth-app"})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer grant.Close()
	fmt.Printf("enter %s at %s\n", grant.UserCode(), grant.VerificationURI())

	var rec creds.Record
	for {
		answered, ok, err := grant.Poll(ctx)
		var ferr *forgeapi.Error
		switch {
		case errors.As(err, &ferr) && (ferr.Code == forgeapi.CodeGrantDenied || ferr.Code == forgeapi.CodeGrantExpired):
			fmt.Println("the sign-in ended:", ferr.Code)
			return
		case err != nil:
			// A throttle or a failed poll leaves the grant open; a caller
			// may poll again or end it here.
			fmt.Println(err)
			return
		}
		if ok {
			rec = answered
			break
		}
	}

	const key = "github"
	entry, err := store.Load(key)
	if err != nil {
		fmt.Println(err)
		return
	}
	saved, ok, err := store.Create(key, entry.AbsentAt, rec)
	switch {
	case err != nil:
		fmt.Println(err)
		return
	case !ok:
		fmt.Println("the key changed; check again")
		return
	}

	src, err := creds.NewStoredSource(conn, store, key, saved.Binding)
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
	account, err := client.Whoami(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println("signed in as", account.Login)
}

// ExampleAppSource opens a client as a GitHub App installation that reaches
// one repository, then mints a token for a process that reads its token once.
func ExampleAppSource() {
	ctx := context.Background()

	pemBytes, err := os.ReadFile("/var/lib/example/app-private-key.pem")
	if err != nil {
		fmt.Println(err)
		return
	}
	key, err := creds.ParseAppKeyPEM("Iv23.your-app-client-id", pemBytes)
	if err != nil {
		fmt.Println(err)
		return
	}
	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	src, err := creds.NewAppSource(conn, key, creds.AppSourceConfig{
		Installation: creds.InstallationOfRepo("your-org/your-repo"),
		Grant:        creds.AppGrant{Repositories: []string{"your-repo"}, Permissions: map[string]string{"contents": "read"}},
	})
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

	repos, err := client.ListRepos(ctx, forgeapi.WithOwner("your-org"))
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, repo := range repos.Items {
		fmt.Println(repo.Ref.DisplayPath)
	}

	tok, err := src.Mint(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println("a token until", tok.Expiry)
}
