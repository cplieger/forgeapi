# connect

[![Go Reference](https://pkg.go.dev/badge/github.com/cplieger/forgeapi/connect.svg)](https://pkg.go.dev/github.com/cplieger/forgeapi/connect) [![Go version](https://img.shields.io/github/go-mod/go-version/cplieger/forgeapi?filename=connect%2Fgo.mod)](https://github.com/cplieger/forgeapi/blob/main/connect/go.mod)

connect lets a person give your self-hosted app a GitHub App of their own, in a few clicks. It brings the calls for that, to put into the list of calls of an app built on [`api`](https://pkg.go.dev/github.com/cplieger/go/api).

**Early test version: names and behaviour still change with every release.**

Everybody who runs your app gets an App of their own, and its key stays with them. An App that all your users share would let whoever controls it into the repositories of all of them. The work is done by [`appsetup`](https://pkg.go.dev/github.com/cplieger/forgeapi/v3/appsetup); use that alone if your app is not built on `api`.

```sh
go get github.com/cplieger/forgeapi/connect@latest
```

## How it goes

1. Somebody who may change your app's sites begins it: `github_apps.start`, with the account the App is for. An agent can do that too.
2. The answer is a link to a page with one button. The person who may make Apps for that account opens it. It can be somebody else, without an account in your app.
3. GitHub shows its form, filled in. One press makes the App, and GitHub sends the person back to a page of your app.
4. The App waits, with its owner and its permissions, in `github_apps.list`. Nothing uses it yet.
5. `github_apps.accept` hands it to your app to store, or `github_apps.drop` forgets it.
6. The App's owner installs it and chooses the repositories, with the link from the answer. Until then it reaches none.

Step 5 is there because the way back proves nothing about who came. An App of another account than the one asked for is refused before it gets that far.

GitHub can send the person back to an address that only their home network knows, as long as it is `https`. Where even that does not work, `github_apps.by_hand` answers a link to GitHub's form, and `github_apps.bring` takes the App's number and the key file the person made there. It then waits for a yes like any other.

## In your app

```go
calls, err := connect.Calls(connect.Config{
	Setups:  appsetup.New(),
	Needs:   "sites.manage", // a grave permission of yours
	Ask:     a.ask,
	Store:   a.store,
	Address: a.address,         // "https://scout.example" from your settings, or "" while you know none
	Page:    "/settings/sites", // where a person comes back to
	Codes:   []api.Code{SiteTaken},
	Changes: changes, // open pages hear of a new App at once, as github_apps
})
```

`Ask` says what the App is to be. `want` holds the account, a server other than github.com, and wishes in words of your own:

```go
func (a *App) ask(ctx context.Context, want *connect.GitHubAppWant) (appsetup.Ask, error) {
	if want.Server != "" {
		return appsetup.Ask{}, api.Faulty("server", "not_allowed")
	}
	may := map[string]string{"checks": "read", "pull_requests": "read"}
	for i, wish := range want.Wishes {
		if wish != "merge" {
			return appsetup.Ask{}, api.Faulty(fmt.Sprintf("wishes[%d]", i), "not_allowed", "merge")
		}
		may["pull_requests"], may["contents"] = "write", "write"
	}
	return appsetup.Ask{
		Site: forgeapi.Connection{WebBaseURL: "https://github.com"},
		Name: "scout-" + a.name, Homepage: "https://github.com/me/scout", Permissions: may,
	}, nil
}
```

`Store` puts the App into your database, its key sealed, found again by `WebBaseURL` and `OwnerID`. Refuse an account you hold an App of already, in the same transaction that saves; the new one then waits on, and nothing is replaced by accident.

**Take `Address` from your settings, never from the `Host` of a request:** GitHub sends the code for the App's key there. And if you allow a server other than github.com, remember that a key brought by hand is tried on it, so let only somebody with the grave permission name one.

What stays with your app:

- **The page you name in `Page`.** It gets `?github_app=` with `waiting` or the name of a refusal: `github_app_not_open`, `github_app_other_account` or `github_failed`. Show words of your own for these and nothing for any other: anybody can open that address with any word. Show them without a sign-in too, for the person may have no account in your app. As long as your app has no page, leave `Page` empty: a small page of its own then says how it went.
- **After the yes.** `appsetup.Places` says where the App is installed and what is missing, and `appsetup.CheckKey` checks a new key for the same App.
- **An App for any account,** for people who may not make one in their organisation. You offer it with `Config.AnyAccount`. Then anybody can install it and put their texts before your app, so work only with accounts the person named.

What waits is kept in memory for an hour and is gone after a restart. The link, GitHub's way back and the key are never logged by these calls.

## License

Apache-2.0. See [LICENSE](LICENSE).
