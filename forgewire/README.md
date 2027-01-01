# forgewire

[![Go Reference](https://pkg.go.dev/badge/github.com/cplieger/forgeapi/forgewire.svg)](https://pkg.go.dev/github.com/cplieger/forgeapi/forgewire) [![Go version](https://img.shields.io/github/go-mod/go-version/cplieger/forgeapi?filename=forgewire%2Fgo.mod)](https://github.com/cplieger/forgeapi/blob/dev/forgewire/go.mod)

forgewire is the server half of connecting a forge account in your Go app: it detects the forge, runs a device sign-in, checks what a credential can do, and saves, removes or moves a connection, as seven [httpwire](https://pkg.go.dev/github.com/cplieger/go/httpwire) rows over forgeapi. Your app keeps the connections in its own store.

It is its own module beside forgeapi, so an app that does not serve these rows never builds httpwire. It is in development: its `forgewire/v1.0.0-dev.N` tags change without notice until its first stable tag. It is licensed under Apache-2.0.

## Why use it

forgewire is built for apps on GitHub, GitLab, Gitea and Forgejo whose owner connects a forge account from a settings screen.

- A save stores exactly the credential that was checked. The check answers a sealed `test_ticket` naming the caller, the key, the destination and the credential, and a save under another token, a changed destination, or a credential someone else saved since answers `409 connection_changed` with nothing sent to the forge or written.
- The credential and your own data of the connection go into your store in one transaction of yours, so they never disagree. While you save, no refresh of the token runs, so what you save is the last token the forge gave.
- A saved secret never goes to a destination nobody approved. A draft that keeps a saved token, App key, client key, proxy password or gateway header and names another destination is refused before anything is sent, until the person approves it as the person action `secret_retarget`.
- A save sent again after its answer was lost answers the same version. A removal sent again answers success with `revoked` false, since forgewire keeps nothing about the first attempt's revoke.
- A remove names the version the person confirmed, so it never removes a connection saved after the screen was read, and it asks the forge to end a token that a sign-in brought, where the forge can do that. A token that a person made stays, unless the removal asks for its end.
- A connection keeps its account. A token or App of another account is refused, with both names, so a wrong paste never swaps an account under the data your app holds for it. An app where a sign-in replaces whoever was signed in says so with `Draft.OtherAccount`.
- The check answers the account, every grant verdict with its evidence, the owners the account reaches, and whether that list is whole.

## Install

```sh
go get github.com/cplieger/forgeapi/forgewire@latest
```

## Usage

Build a `Connector` over your app's [custody](https://github.com/cplieger/forgeapi/blob/dev/docs/credentials.md#the-custody), then list its rows in your table through one `AdapterUse`:

```go
c, err := forgewire.New(forgewire.Config{
    Custody:       custody, // your app's one creds.Custody
    Authorize:     mayChangeConnections,
    ClientOptions: []forgeapi.Option{forgeapi.WithLogger(logger)},
})
if err != nil {
    return err
}
adapter, err := forgewire.Adapter(c, forgewire.Rows[ConnectionWire]{
    Access: read, Change: change,
    Caller: callerOf, // who sends the request, from your guard's principal
    Draft:  draftOf,  // your connection type to a forgewire.Draft
    Save:   save,     // your save: the credential's row and your own data
    Remove: remove,   // your removal of both
    MayRetarget: ownerAlone, // who may send a saved secret to a new address
    Grant:  oauthApp, // the OAuth application a device sign-in asks for; nil for none
})
if err != nil {
    return err
}
table.Adapters = append(table.Adapters, httpwire.AdapterUse{Adapter: adapter, Mount: []string{
    forgewire.RowDetect, forgewire.RowTest, forgewire.RowConnect, forgewire.RowDelete,
    forgewire.RowDeviceBegin, forgewire.RowDeviceRead, forgewire.RowDeviceCancel,
}})
```

`ConnectionWire` is your own wire type for a connection: its address and what your app keeps beside the token. `Draft` turns it into a `forgewire.Draft` and fills in every secret the draft keeps from the saved connection. Register forgewire's enums (`Support`, `TokenKind`, `EvidenceSource`, `OwnerKind`, `Family`, `Product`, `DeviceStatus`) with `wiregen.StringEnum`.

`Save` and `Remove` are one transaction of your store each:

```go
func save(ctx context.Context, s *forgewire.Saving, c *ConnectionWire) error {
    return db.Save(ctx, func(ctx context.Context, tx *Tx) error {
        // A save sent again after it landed has nothing left to do.
        if s.Stored == nil {
            if same, err := connectionEquals(ctx, tx, s.Key, c); same || err != nil {
                return err
            }
        }
        // The row's binding must still be s.Expected, 0 for no row.
        if err := expectBinding(ctx, tx, s.Key, s.Expected); err != nil {
            return err // wraps forgewire.ErrConnectionChanged
        }
        if s.Stored != nil { // nil where the credential stays as it is
            if err := writeCredential(ctx, tx, s.Key, *s.Stored); err != nil {
                return err
            }
        }
        // s.Connection has every kept secret filled in; seal what is secret.
        return writeConnection(ctx, tx, s.Key, s.Connection, c.Name)
    })
}
```

Answer an error that wraps `forgewire.ErrNothingSaved` where you know that nothing was saved, and an `*httpwire.Error` for a refusal of your own, such as a name that is taken. List its code in `Rows.SaveCodes`. Any other error answers `outcome_unknown`, and the same request sent again finds out. [The rows](docs/rows.md#your-save-and-your-removal) covers both functions.

`Authorize` answers whether a principal may save or remove connections. Return an error wrapping `forgewire.ErrNotAuthorized` to refuse one: the rows answer it `connection_forbidden` (403), and any other error `internal_error`.

An app that saves connections through its own settings screen skips `forge.delete` in `AdapterUse.Skip` and calls `Connector.Remove` with the version `Connector.Version` answered.

## API

- `New` builds a `Connector` from a `Config`, and `Adapter` answers its rows for a table.
- `Connector.Detect`, `Check`, `Save` and `Remove` are the rows' work in Go; `StartDevice`, `ReadDevice` and `CancelDevice` run a device sign-in.
- `Connector.Close` ends every device sign-in and waits for its poller to return; every later call answers `ErrClosed`.
- `Connector.Version` answers a saved connection's `Version`, whose text form `forge.delete` takes back.
- `Checked.Result` answers a check as its wire record, `TestResult`.

The full reference is on [pkg.go.dev](https://pkg.go.dev/github.com/cplieger/forgeapi/forgewire).

## Scope limits

- A remove asks the forge to end a token that a sign-in brought. A token that a person made stays, since other programs may use it, unless the removal asks for its end with `end_token`.
- A remove can end only a token that can end itself with what forgewire holds: a GitLab device sign-in, a static GitLab token, and a static Gitea token on Gitea 1.27.0 or later. `revoked` is false for every other credential, and the person ends it in the forge's settings:
  - a GitHub personal access token, fine-grained or classic;
  - a GitHub OAuth token from a device sign-in, since GitHub's revoke takes the OAuth application's client secret;
  - a GitHub App, whose key a person deletes on the App's page;
  - a Forgejo token, which Forgejo deletes only under the account's password, and a token on Gitea before 1.27.0.
- A failed revoke is not tried again. The removal stands, `revoked` is false, and one Warn line names the family, the code and a diagnostic id.
- An OAuth issuer's `error_description` and `error_uri` are dropped: no answer or log line carries an issuer's free text.
- A check ticket opens for 15 minutes and only in the process that sealed it, so a restart asks the person to check again.
- A GitLab token's last-used addresses are personal data. The check answers them to the account's own caller. A check that you log as a value of its own has a placeholder in their place. Inside another value a JSON log shows them, so log the check itself.

## Documentation

- [The rows](docs/rows.md) covers each row, its codes, the version a remove takes, a retarget and a device sign-in, for anyone wiring forgewire into an app or writing its client.
- [Upgrading](docs/migrating.md) lists what each breaking change of forgewire asks a consumer to change.

## Contributing

Issues and pull requests are welcome. The [shared contributing rules](https://github.com/cplieger/.github/blob/main/CONTRIBUTING.md) apply.

## Disclaimer

This project is built with care and follows security best practices, but it is intended for personal / self-hosted use. No guarantees of fitness for production environments. Use at your own risk.

This project was built with AI assistance. The human maintainer defines architecture, supervises implementation, and makes all final decisions.

## License

Apache-2.0. See [LICENSE](LICENSE).
