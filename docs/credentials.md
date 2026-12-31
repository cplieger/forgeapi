# Credentials

This page covers how a client gets its token: the `CredentialSource` interface, the static source in the root package, the `creds` package's stored credentials, device sign-in and GitHub App sources, and the `gitcred` git credential helper. Read it before you connect a client to an account.

## The interface

A `Connection` carries its credential in `Connection.Credential`, a `CredentialSource`:

- `Token(ctx)` answers the token to send. The client calls it for each request whose route needs a credential and holds the source to the rules of [what the client holds a source to](#what-the-client-holds-a-source-to). It must be safe for concurrent use.
- `Kind()` answers the `CredKind`: `CredKindStatic` for a token that never rotates, `CredKindRotatingOAuth` for an OAuth grant with an expiry and a refresh token, `CredKindAppInstallation` for a GitHub App installation token, `CredKindAppJWT` for a GitHub App's own JWT.
- `State()` answers the `CredState`, so you can show a connection that needs reconnecting before a request fails.

A connection with no credential sets `Anonymous: true` instead. `Open` refuses a connection that sets neither, or both, with `CodeConnectionInvalid`. [Connecting to a forge](connecting.md#the-connection) covers what an anonymous connection may call.

A source may also have any of three optional methods, which the client finds by type assertion:

- `Discard(token string) (retry bool)`, the `Discarder` interface. The client calls it when the instance answers 401 to a request that carried `token`. While it answers true, the client sends the request again within the operation's deadline: a read after 1 second and then 2 seconds, three sends at most, and a write whose operation permits it once, after 1 second. Every other write is sent once and answers the 401.
- `Destination() Destination`, the `BoundSource` interface. `Open` compares it with the connection's own destination before any request and refuses a difference with `CodeConnectionInvalid`, so a source built for one instance is never sent to another. A type that wraps a source forwards `Destination`, or `Open` has nothing to compare.
- `Acquire(ctx) (Acquisition, error)`, the `Acquirer` interface. The client asks an `Acquirer` through `Acquire` alone, never through `Token`. Only the `creds` sources answer an `Acquisition` the client reads: a token with the `SourceFacts` of the identity it authenticates. Any other `Acquisition`, nil included, is no token and answers `CodeReconnectRequired` with nothing sent, so code outside `creds` can pass a `creds` source's acquisition through whole but never pair its own token with that source's facts.

A source of kind `CredKindAppInstallation` or `CredKindAppJWT` needs `Family: FamilyGitHub` and HTTPS on both bases, whatever `WithPlaintextHTTP` says, and goes only to GitHub's API root for the web base.

## The static source

`forgeapi.NewStaticSource(conn, token, opts...)` builds the source of one token that never changes, for the connection and options the client will be opened with. The token is a `masked.Secret` from [`github.com/cplieger/go/core/masked`](https://pkg.go.dev/github.com/cplieger/go/core/masked), built with `masked.NewSecret(token)`.

- It refuses a zero token, and a `conn` that already sets `Credential` or `Anonymous`, with `CodeConnectionInvalid` and nothing sent. It refuses what `DestinationOf` refuses for the connection.
- Its kind is `CredKindStatic` and its state `CredValid`. It has no `Discard`, so a 401 answers after one send.
- It is a `BoundSource`: a client opened on another web base, API base or containment than the one it was built for is refused.
- It prints, logs and encodes as its kind and web base, never its token.
- The client sends its token as `Authorization: Bearer`.

[example_test.go](../example_test.go) builds one and opens a client on it.

## The destination

`forgeapi.DestinationOf(conn, opts...)` answers the `Destination` a connection's requests go to: the canonical web base, the API base, and a digest of what reaches them, the CA bundle, the client certificate and key, the proxy and its login, each connection header, and the private-address and plaintext options. `Credential` is not part of it. A source of your own that holds a token for one instance builds its destination this way when it is created and answers it from `Destination`.

The API base is explicit where the connection names `APIBaseURL`, pins `Family` or names a known instance, and derived otherwise. A derived destination never equals an explicit one, so build the source from the same connection the client is opened with. `Destination.Digest` is keyed per process, so two destinations compare equal only inside one process. `creds.DigestDestination(conn, opts...)` answers the form a stored record keeps, which compares across processes.

## What the client holds a source to

- **One identity.** A client keeps the first non-empty token its source answers. A later call answering another token fails with `CodeReconnectRequired` and `KindUnauthorized`, and the client sends nothing more with that source: open a new client to take the new token. A `creds` source is the exception: it vouches the identity each token authenticates, so the client sends every token of the identity its first acquisition vouched, and ends at another identity with `CodeReconnectRequired`. An acquisition for another destination than the connection's ends the client with `CodeConnectionInvalid`. This keeps one client on one account, so its read cache and rate-limit figures never mix two credentials.
- **No empty token.** A source answering an empty token with no error fails with `CodeReconnectRequired`, nothing sent, so an authenticated call never goes out as an anonymous one.
- **No raw source error.** A source's own failure answers with `Error.Source` true, the operation not sent. A plain error answers `CodeSourceFailed`, retryable, with the library's fixed text "the credential source failed". A `*forgeapi.Error` keeps its kind, a code `Codes()` lists, its `Status` where it is an HTTP status, its retry facts and its rate-limit figures, with the fixed text "the credential source refused". Either way the source's error is kept behind `Error.Refusal` for `errors.Is` only, and it prints, logs and encodes as the fixed text, because its own text can hold a secret the library never saw. A forge's refusal of the token is the only `KindUnauthorized` with `Source` false. A failure a `creds` source answers has `Source` true. Its `Status` is the status of the forge's answer to the source's own request, such as GitHub's 422 to an App token mint or the issuer's 400 to an OAuth refresh. The error carries that answer's rate-limit figures too. `Status` is 0 where no answer came: a network failure, a refusal that sent no request, and a source's own hold before any refusal. A call inside the hold of a refusal the source gave answers that refusal again whole, its `Status` and figures included. Its `RetryAfter` is the time the hold has left, zero once a reinstall ended the source. Those figures are the held answer's, as they stood when it came, so pace requests from `Client.BudgetState`, not from a repeated error.
- **The caller's context.** A source answering the operation's own context error after that context ended returns it unchanged, as every operation does.
- **A write after its preflight.** A write that read its target first is not sent while the source's `State` answers `CredRefreshing` or `CredReconnectRequired`, so a refresh never sits between the read and the write: it answers `CodeSourceFailed` with nothing sent.

## The GitHub API version

A GitHub connection reads `GET /versions` once before its first REST request and pins `X-GitHub-Api-Version` where the instance serves the version the library uses. That read carries the connection's credential like any other.

## Stored credentials

Your app keeps its connections' credentials in its own store, beside its other data. forgeapi keeps none. It needs two functions from you, the `creds.Keeper` interface. With them it renews each token in time, one renewal at a time.

### What you store

Each connection has one row under a key of yours, with two values:

- `Binding`, a random number in clear. It names one secret at one address. Draw a new one with `creds.NewBinding()` for each new secret and each new address, and never otherwise. It fits a signed 64-bit integer column.
- `Text`, the credential as a `masked.Secret`. `rec.Stored()` writes it and `stored.Record()` reads it back. **It holds the tokens in clear, so seal it before you save it, and leave it out of your backups.**

A device sign-in answers a record that is ready to store. For a pasted token, build one from the connection and options its source is opened with:

```go
dest, err := forgeapi.DestinationOf(conn, opts...)
if err != nil {
    return err
}
digest, err := creds.DigestDestination(conn, opts...)
if err != nil {
    return err
}
rec := creds.Record{
    Family: conn.Family, WebBaseURL: dest.Web(), Destination: digest,
    Kind: forgeapi.CredKindStatic, Token: token, Binding: creds.NewBinding(),
    Account: account, // the login Whoami answered; git needs it on Gitea and Forgejo
}
stored, err := rec.Stored()
```

Seal the text for its own row, for example with [`github.com/cplieger/go/core/sealed`](https://pkg.go.dev/github.com/cplieger/go/core/sealed) under a purpose that names the key and the binding. A connection's other secrets, such as header values, a client key or a proxy password, are yours to seal too.

### The two functions

- `Load(ctx, key)` answers the row, or false where there is none. A row whose text is missing or does not open is still a row: answer it with its `Binding` and a zero `Text`. The connection then asks the person to sign in again. A read that failed is an error, never false.
- `Update(ctx, key, next)` replaces the text where the row still has `next.Binding`, and returns once the save survives a power cut. It answers false where the row is gone or has another binding. A save that failed, or whose end is unknown, is an error.

Over an SQL table they are two statements:

```sql
SELECT binding, text FROM credentials WHERE key = ?;
UPDATE credentials SET text = ? WHERE key = ? AND binding = ?;
```

An app with no database can keep the rows in one private file. [example_keeper_test.go](../creds/example_keeper_test.go) shows such a keeper, which holds a lock on its folder and never writes over a file it cannot read.

Test your keeper with `credstest.TestKeeper(t, open)` from `creds/credstest`. It runs every case a test can see against the store you ship, a look for tokens in clear included. That `Update` returns only once the save survives a power cut is yours to make sure. `credstest.Memory` is a keeper in memory for your other tests.

### The custody

`creds.NewCustody(keeper, opts...)` builds the one object that renews your credentials. Build one for your app and use it for the life of the process. Two over the same rows could send one refresh token twice, and GitLab then ends the sign-in. So open your store as its only program.

- `Source(conn, key, binding, opts...)` answers the source of one connection, described [below](#stored-sources).
- `Load(ctx, key)` answers the row as an `Entry`. Its `Unopenable` is true for a row whose text does not read as a credential.
- `Hold(ctx, key)` waits for a renewal in flight and keeps the next one from beginning until you call `release`. Hold a key from your read of its row until your save or removal returned. Then the credential you read is the last one the forge gave. A good token is handed out during a hold. A token that is due waits, for 3 seconds as long as it has not expired, so never ask for it while you hold its key.
- `Shutdown(ctx)` refuses new renewals, waits for those in flight, and saves what is still unsaved. Call it when your app ends, before you close your store. It answers an error where a new pair is still unsaved, and calling it again tries again. The custody stays shut.

Never call the custody or a source inside a transaction of your own store: a renewal in flight waits for that store. If your store closes and opens again while your app runs, do not shut the custody down. Keep it and let your two functions use the open store.

`creds.WithLogger` and `creds.WithCounters` receive the custody's events. `Counters.RefreshOutcome` counts each renewal's end. Every counter and log line runs once the call that reported it released its locks.

## Stored sources

`custody.Source(conn, key, binding, opts...)` builds the source of the credential saved at `key` under `binding`, for the connection and options the client is opened with. Before any token, it refuses a row whose `Binding`, destination, `WebBaseURL` or `Family` is not its own with `CodeReconnectRequired`. So a new `Binding` needs a new source. A connection with no credential yet has a source under binding 0, which asks for a sign-in. A connection whose API base, CA, client certificate, proxy or options changed is checked and saved again before its source hands out a token.

A rotating credential is renewed once it is due, 5 minutes before its expiry. The source first saves the row as it stands. Where that fails, nothing is sent, so a disk that is full already costs no sign-in. Then it sends the renewal and saves the new pair. A caller whose context ends leaves at once, and the renewal goes on without it. If a forge takes longer than 3 seconds, every caller gets the old token as long as that has not expired, and the renewal goes on too. GitHub ends the old token as soon as it answers a renewal, so a request with it can fail with 401 in that moment. That is no end of the sign-in: only `CodeReconnectRequired` is. Try again. Where your store cannot take the new pair, the custody keeps it in memory and saves it before anything else happens with that connection.

Only the issuer ends a sign-in. An outage, a throttle or an unreadable answer keeps the stored pair. `Token` then answers the old token while it has not expired, and after that the renewal's own error. A call at least 30 seconds later asks the issuer again. A longer wait the issuer stated is kept. If a process stopped after the issuer replaced the pair and before the save, the new pair is lost. The issuer then refuses the next renewal, and the connection asks for a new sign-in.

- `StoredToken(ctx)` answers the saved token without renewing it.
- `Committed()` answers a source that serves the saved token with the same identity, for a client that must never renew on its own.
- `Current(ctx)` answers the record whose token `Token` answers, renewed where it is due, without its refresh token.

### A stored credential's standing

`rec.Standing(now)` answers where a record you loaded sits, from the record alone, without building a source. It answers `CredValid`, `CredRefreshDue` once the token is inside its refresh lead and a refresh can be sent, including after the token expired, or `CredReconnectRequired` with the `EndReason` that ended the record:

- `EndExpired`: the token expired and nothing can refresh it.
- `EndCannotRefresh`: the record is of a kind nothing serves, or a rotating record states no expiry.
- `EndGrantLapsed`: the record is due and its refresh token is past its own expiry.
- `EndSpent`: the issuer replaced the pair with one the store cannot hold.
- `EndRefused`: the issuer refused a refresh.

The reason is `EndNone` for the other two states. A stored GitHub App's key is valid until a person revokes it at GitHub, because GitHub gives these keys no expiry. A record never answers `CredRefreshing`: only a source's `State` knows that a refresh is being sent.

## Device sign-in

`creds.StartDeviceGrant(ctx, conn, family, req, opts...)` starts an OAuth device grant (RFC 8628) on GitHub or GitLab for your OAuth application's `ClientID` and scopes. `creds.DeviceScopes(family)` answers the scopes for a token that can do everything this library does with repositories. It refuses Gitea, a web base that is not `https` whatever the options allow (`CodePlaintextRefused`), and a verification page other than the family's own under the web base (`CodeGrantUnsupported`). The grant shows `UserCode()`, `VerificationURI()`, `VerificationURIComplete()` (GitLab's page with the code filled in, empty on GitHub), `Interval()` and `Expires()`, all read-only: the grant's timing is its own.

`Poll(ctx)` waits for the next allowed instant, never closer than the interval to another poll, then sends one. It answers false while approval is pending, the record and true once, then `CodeGrantConsumed`; `CodeGrantExpired` at the expiry, and `CodeGrantDenied` on a denial or after `Close`. The record carries the start's destination and a new `Binding`, ready for `rec.Stored()`. Every failure has `Source` true. Its `Status` is the status the issuer answered the poll, such as GitHub's 200 or GitLab's 400 for a denial.

`Status` is 0 where the failure reports no answer. That is a poll the network lost or that was refused before it was sent, by the attempt hook for example, and `CodeGrantConsumed` after the record. So is `Close` or the codes' expiry while the grant is pending. A `Poll` after the grant ended answers that end again, with its `Status` and figures, also after `Close` or the expiry.

`creds.RevokeRecord(ctx, conn, rec, opts...)` ends a record's credential at its forge where the credential can end itself:

- A GitLab device sign-in's grant, at GitLab (RFC 7009) by client id, which GitLab accepts from a public application.
- A static GitLab token, by `DELETE /personal_access_tokens/self`, which any token may send.
- A static Gitea token, by `DELETE /api/v1/token`, which any token may send from Gitea 1.27.0.

A credential that no longer authenticates answers nil. It refuses every other record with `CodeGrantUnsupported`, sending nothing: a GitHub token or device sign-in (GitHub's revoke route takes the OAuth application's client secret, so the person revokes it in GitHub's settings) and a GitHub App's key. Forgejo, which deletes a token only under the account's password, and a Gitea release before 1.27.0 answer that they have no such route, and the revoke answers `CodeGrantUnsupported` with that answer's status. Every revoke is sent only to the destination the record was saved for. A revoke that was sent and whose answer was lost answers `CodeUnreachable`, retryable, because revoking again is safe; where the call's context ended it, `errors.Is` finds the context's error. A failure of a request `RevokeRecord` sent has `Source` true, the status of the forge's answer to that request and that answer's rate-limit figures, and `Status` 0 where no answer came. Removing the record from the store is yours.

## GitHub App sources

`creds.ParseAppKeyPEM(issuer, pem)` or `creds.NewAppKey(issuer, signer)` holds an App's private key of 2048 to 4096 bits, the issuer being its numeric App id or its client id. `(*AppKey).JWT(ctx)` answers a fresh JWT as a `masked.Secret`. An `AppKey` prints and logs as the fixed text `creds.AppKey{[redacted]}`, naming neither its key nor its issuer.

`creds.NewAppSource(conn, key, cfg, opts...)` is the source of one installation for its life. `cfg.Installation` names it by id (`InstallationByID`), by account (`InstallationOfUser`, `InstallationOfOrg`, `InstallationOfRepo`), by GitHub Enterprise Cloud enterprise (`InstallationOfEnterprise`, refused on GitHub Enterprise Server and beside any grant but `FullGrant`), or as the only one (`OnlyInstallation`). `cfg.Grant` is `FullGrant()` or an `AppGrant` of permissions over at most 500 repositories named by `Repositories` and `RepositoryIDs` together.

- It mints on first use and again within the refresh lead before expiry, one call minting while the others wait. A mint that may have reached GitHub is not sent again in its call: a 5xx or a lost answer is `KindTransient`, retryable on your next call.
- A refusal only a person repairs, such as a 401, 404 or 422, holds 5 minutes, doubling to an hour; a rate limit holds its stated wait. Every call inside a hold answers it with nothing sent.
- `Mint(ctx)` mints a token to hand to another process and leaves the cached one. Its `InstallationToken` carries the grant GitHub answered: `Permissions`, `RepositorySelection`, `Repositories`, `SingleFile`, `SingleFilePaths` and `HasMultipleSingleFiles`.
- `Revoke(ctx)` ends the cached token at GitHub and drops it, so the next call mints afresh.
- `Resolve(ctx)` answers the installation's id. After a 404, a source that looked its installation up and finds another one there, a reinstall, ends with `CodeCredentialChanged` on every call: build a new source.

`creds.NewAppJWTSource(conn, key, opts...)` is the App's own JWT as a source, signed afresh for each request, for the routes an App calls as itself. A client on it answers the App from `Whoami`: its id, its short name as `Login`, and `AccountKindApp`. The other calls such a client serves are those of `github/apps`: an App has no user record, so GitHub refuses it `GrantCaps` and `ListOwners`.

### A stored App

An App can be a row in your own store, like any other credential. Then one saved key serves every installation of the App, and it never leaves your store for longer than one signature.

1. Build the record with `creds.NewAppRecord(conn, app, opts...)`. `app` holds the private key file, the App's id, its short name and its client id. `conn` pins `Family: forgeapi.FamilyGitHub` and sets neither `Credential` nor `Anonymous`. Save `rec.Stored()` as [What you store](#what-you-store) says, and go on only once your store confirms the save. **If GitHub just made the App from your form, save the record before you do anything else:** `apps.ConvertManifest` answers the four values, and GitHub shows that key only once. So check the connection with `forgeapi.DestinationOf(conn, opts...)` before you exchange the code. That call is anonymous, but the record needs a connection of its own without `Anonymous`. GitHub also answers a client secret and a webhook secret, which forgeapi drops. Set a new webhook secret on the App's page if you need one.
2. Call `custody.AppKey(ctx, conn, key, binding, opts...)` with the key you saved the row under and its binding, `rec.Binding`. It answers an `AppKey` for `NewAppJWTSource` and `NewAppSource`.
3. Open a client as the App itself and list its installations.
4. Build one `NewAppSource` for each installation you use, and open a client on it.

```go
appKey, err := custody.AppKey(ctx, conn, "github-app", rec.Binding, opts...)
if err != nil {
    return err
}
own := conn
if own.Credential, err = creds.NewAppJWTSource(conn, appKey, opts...); err != nil {
    return err
}
app, err := forgeapi.Open(ctx, own, opts...)
if err != nil {
    return err
}
defer app.Close()
installations, err := apps.ListInstallations(ctx, app)
```

Every signature reads the row again. An App source also reads it before it hands out a token. So once you remove the row, or save a new key or address under a new `Binding`, every source built on it answers `CodeReconnectRequired` at its next call. A read of your store that fails is `CodeStoreFailed`, and nothing is handed out. `Revoke` alone still works without the row, so you can end an App's last token after you removed the App.

Removing the row ends nothing at GitHub. To end the key itself, delete it on the App's page there.

## The git credential helper

`gitcred.New(sources, opts...)` answers git's [credential helper protocol](https://git-scm.com/docs/gitcredentials) from your app's connections, so a git operation against a connected forge authenticates with that connection's token. `sources` is a function of yours that answers the `*creds.StoredSource` of every connection, one with no usable credential included. **Never leave a connection out:** a wider connection's token would go to its address. Answer an error if you cannot build one.

The helper runs inside your app, because only your app may renew a token. Git starts a program for each request. Let that program pass git's operation argument and its input to your running app, for example over a socket that only the same user can open, and hand the answer back to git. Your app calls `Serve(ctx, action, in, out, diag)` for it. Give `ctx` a short time limit, since git waits. At its end the request is declined, and a renewal that was sent goes on. Registering the program in git's configuration is yours too.

- A `get` answers the access token of the connection that owns the remote's scheme, host, port and path, never its refresh token, with `password_expiry_utc` where the token expires. A token that is due is renewed first. The longest base path owns a remote, and two connections with equal bases decline it as ambiguous. The owner is found before any credential is read, so another connection's token never stands in for one that cannot be used.
- A connection saved under a path (`https://host/gitlab`) needs git to send the path, which it does under `credential.useHttpPath` for that origin. Save an internationalized host in its punycode form, such as `https://xn--bcher-kva.example`.
- The helper refuses, before it asks for your connections, a remote whose attributes are not plain: a host outside letters, digits, `-`, `.` and `_` or a bracketed address, or a path segment that is empty, `.`, `..` or holds `\`, `%` or a control byte.
- A decline for a remote a connection owns writes `quit=1`, so git asks no later helper for that remote's credential. Connections that cannot be read write `quit=1` for every remote, since no owner can be decided.
- Set `Helper.PassOn` to let git go on to its next helper, or ask the person, where the connection needs a new sign-in or names no account. Every other decline keeps its `quit=1`. Another helper may hold another account for the same address, so say so where your app offers it.
- `Counters.HelperDecline` counts each decline by reason: `unowned_origin`, `input_invalid`, `path_required`, `ambiguous_owner`, `reconnect_required`, `unavailable`, `no_account` or `store_unreadable`. `unavailable` is a token that could not be renewed or read just now.
- `erase` and `store` write nothing, so a connection stays after git reports a failed authentication. `Counters.HelperErase` counts an erase for a remote a connection owns.

## What the library leaves out

- An issuer's `error_description` and `error_uri` are free text the library neither keeps nor renders ([RFC 6749 §5.2](https://www.rfc-editor.org/rfc/rfc6749#section-5.2) defines both as optional human-readable text), so only the library's own words and the documented error member names reach a caller or a log.
- A GitHub token, a GitHub device sign-in, a Forgejo token and a token of a Gitea release before 1.27.0 are not revoked by the library, as [Device sign-in](#device-sign-in) says.
- The OAuth authorization-code grant has no source here. To use it, implement `CredentialSource` yourself.
