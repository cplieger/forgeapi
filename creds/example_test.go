package creds_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// appStore keeps one record in memory. A real app keeps it in its database,
// with the two tokens sealed.
type appStore struct {
	rec  creds.Record
	held bool
	mu   sync.Mutex
}

func (s *appStore) Load(context.Context) (creds.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.held {
		return creds.Record{}, creds.ErrNoRecord
	}
	return s.rec, nil
}

func (s *appStore) Save(_ context.Context, prev, next creds.Record) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.held || !s.rec.Same(&prev) {
		return false, nil // somebody signed in again meanwhile
	}
	s.rec = next
	return true, nil
}

// Example signs a person in with a code, keeps the answered record in the
// app's own store, and opens a client on it.
//
// The examples carry no Output comment, so the toolchain compiles them and
// does not run them: running them would start a sign-in or mint a token at
// github.com.
func Example() {
	ctx := context.Background()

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

	src, err := creds.NewStoredSource(conn, &appStore{rec: rec, held: true})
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
