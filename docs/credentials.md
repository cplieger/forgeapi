# Credentials

This page covers how a client gets its token: the `CredentialSource` interface, the static source in the root package, the `creds` package's sources for a sign-in that renews itself and for a GitHub App, and the `gitcred` git credential helper. Read it before you connect a client to an account.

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

## A sign-in that renews itself

A person's sign-in at GitHub or GitLab ends after a few hours and is renewed with a second token, which works once. `creds.NewStoredSource(conn, keep, opts...)` serves such a sign-in and renews it in time. Your app keeps it, in its own store, behind two functions, the `creds.Keep` interface:

- `Load(ctx)` answers the `creds.Record`, or `creds.ErrNoRecord`.
- `Save(ctx, prev, next)` puts `next` in the place of `prev` and returns once it is safe on the disk. It answers false and changes nothing where the record kept now is not `prev` by `Record.Same`: somebody signed in again meanwhile.

Store every field of the record, `Token`, `RefreshToken` and `Destination.Reveal()` sealed. `creds.ParseDestinationDigest` reads the last one back. [The package's example](../creds/example_test.go) shows both functions.

- **One renewal at a time.** Ten callers at once cause one request, and all ten get the new token.
- **Stored before it is used.** If your `Save` fails after the site has renewed the sign-in, nobody gets the new token: `Token` answers `CodeStoreFailed` and logs a warning, and every later call tries to save it first. It is lost if the program ends before that, since the old one no longer works.
- **A lost answer ends nothing.** The next call asks again. Only a clear refusal by the site ends the sign-in: `Token` then answers `CodeReconnectRequired`, and the record is saved with `Refused` set.
- **A new sign-in needs a new source.** When the record was replaced from outside, the old source answers `CodeCredentialChanged`.
- **Only to where it was saved for.** A record whose `Family`, `WebBaseURL` or `Destination` is not the connection's is refused before anything is sent. So a changed address, proxy or certificate never gets the old token.

A pasted token that never changes needs none of this: use [the static source](#the-static-source).

`rec.Standing(now)` says from the record alone where it stands: `CredValid`, `CredRefreshDue`, or `CredReconnectRequired` with the reason, one of `EndExpired`, `EndCannotRefresh`, `EndGrantLapsed` and `EndRefused`.

## Device sign-in

`creds.StartDeviceGrant(ctx, conn, family, req, opts...)` starts an OAuth device grant (RFC 8628) on GitHub or GitLab for your OAuth application's `ClientID` and scopes. It refuses Gitea, a web base that is not `https` whatever the options allow (`CodePlaintextRefused`), and a verification page other than the family's own under the web base (`CodeGrantUnsupported`). The grant shows `UserCode()`, `VerificationURI()`, `VerificationURIComplete()` (GitLab's page with the code filled in, empty on GitHub), `Interval()` and `Expires()`, all read-only: the grant's timing is its own.

`Poll(ctx)` waits for the next allowed instant, never closer than the interval to another poll, then sends one. It answers false while approval is pending, the record and true once, then `CodeGrantConsumed`; `CodeGrantExpired` at the expiry, and `CodeGrantDenied` on a denial or after `Close`. The record carries the start's destination: save it in your store. Every failure has `Source` true. Its `Status` is the status the issuer answered the poll, such as GitHub's 200 or GitLab's 400 for a denial.

`Status` is 0 where the failure reports no answer. That is a poll the network lost or that was refused before it was sent, by the attempt hook for example, and `CodeGrantConsumed` after the record. So is `Close` or the codes' expiry while the grant is pending. A `Poll` after the grant ended answers that end again, with its `Status` and figures, also after `Close` or the expiry.

`creds.RevokeRecord(ctx, conn, rec, opts...)` ends a record's credential at its forge where the credential can end itself:

- A GitLab device sign-in's grant, at GitLab (RFC 7009) by client id, which GitLab accepts from a public application.
- A static GitLab token, by `DELETE /personal_access_tokens/self`, which any token may send.
- A static Gitea token, by `DELETE /api/v1/token`, which any token may send from Gitea 1.27.0.

A credential that no longer authenticates answers nil. It refuses every other record with `CodeGrantUnsupported`, sending nothing: a GitHub token or device sign-in (GitHub's revoke route takes the OAuth application's client secret, so the person revokes it in GitHub's settings) and an App installation. Forgejo, which deletes a token only under the account's password, and a Gitea release before 1.27.0 answer that they have no such route, and the revoke answers `CodeGrantUnsupported` with that answer's status. Every revoke is sent only to the destination the record was saved for. A revoke that was sent and whose answer was lost answers `CodeUnreachable`, retryable, because revoking again is safe; where the call's context ended it, `errors.Is` finds the context's error. A failure of a request `RevokeRecord` sent has `Source` true, the status of the forge's answer to that request and that answer's rate-limit figures, and `Status` 0 where no answer came. Removing the record from your store is yours.

## GitHub App sources

Everybody who runs your app should have an App of their own, whose key stays with them. [`appsetup`](https://pkg.go.dev/github.com/cplieger/forgeapi/v3/appsetup) makes one on GitHub's filled-in form and hands you the App and its key to store. [`connect`](https://pkg.go.dev/github.com/cplieger/forgeapi/connect) brings the same as ready calls for an app built on `api`. An App that all your users share would let whoever controls it into the repositories of all of them.

`creds.ParseAppKeyPEM(issuer, pem)` or `creds.NewAppKey(issuer, signer)` holds an App's private key, the issuer being its numeric App id or its client id. `(*AppKey).JWT(ctx)` answers a fresh JWT as a `masked.Secret`. An `AppKey` prints and logs as the fixed text `creds.AppKey{[redacted]}`, naming neither its key nor its issuer.

`creds.NewAppSource(conn, key, cfg, opts...)` is the source of one installation for its life. `cfg.Installation` names it by id (`InstallationByID`), by account (`InstallationOfUser`, `InstallationOfOrg`, `InstallationOfRepo`), by GitHub Enterprise Cloud enterprise (`InstallationOfEnterprise`, refused on GitHub Enterprise Server and beside any grant but `FullGrant`), or as the only one (`OnlyInstallation`). `cfg.Grant` is `FullGrant()` or an `AppGrant` of permissions over at most 500 repositories named by `Repositories` and `RepositoryIDs` together.

- It mints on first use and again within the refresh lead before expiry, one call minting while the others wait. A mint that may have reached GitHub is not sent again in its call: a 5xx or a lost answer is `KindTransient`, retryable on your next call.
- A refusal only a person repairs, such as a 401, 404 or 422, holds 5 minutes, doubling to an hour; a rate limit holds its stated wait. Every call inside a hold answers it with nothing sent.
- `Mint(ctx)` mints a token to hand to another process and leaves the cached one. Its `InstallationToken` carries the grant GitHub answered: `Permissions`, `RepositorySelection`, `Repositories`, `SingleFile`, `SingleFilePaths` and `HasMultipleSingleFiles`.
- `Revoke(ctx)` ends the cached token at GitHub and drops it, so the next call mints afresh.
- `Resolve(ctx)` answers the installation's id. After a 404, a source that looked its installation up and finds another one there, a reinstall, ends with `CodeCredentialChanged` on every call: build a new source.

`creds.NewAppJWTSource(conn, key, opts...)` is the App's own JWT as a source, signed afresh for each request, for the routes an App calls as itself.

## The git credential helper

`gitcred.Serve(ctx, action, in, out, diag, find)` answers git's [credential helper protocol](https://git-scm.com/docs/gitcredentials), so that a git command signs in with a connection's token. git starts the helper as a program of its own for every command; your app writes that small program and gives `find` a way to ask the running app, such as a socket.

`find` gets the scheme, the host and, under `credential.useHttpPath`, the path git asks for, and answers one of three things:

- a user name and a token, with the token's end where it has one. `gitcred.Username(family, account)` is the name each site's git server takes beside a token.
- false: nothing for this address. git goes on to its other helpers.
- an error: git stops, and the person reads its text on one line.

**Make it git's only helper.** After a sign-in worked, git hands the token to every helper it knows, and one of them, such as git's own `store`, may write it to a file in clear. An empty entry first clears the list:

```sh
git -c credential.helper= -c credential.helper='!/usr/local/bin/myapp git-credential' -c credential.useHttpPath=true fetch
```

Whoever may run git chooses the address, so decide in the app which connections this caller may use, and write an error's text for that person. For a GitHub App, `AppSource.Mint` makes a token that reaches one repository. git's `store` and `erase` change nothing.

## What the library leaves out

- An issuer's `error_description` and `error_uri` are free text the library neither keeps nor renders ([RFC 6749 §5.2](https://www.rfc-editor.org/rfc/rfc6749#section-5.2) defines both as optional human-readable text), so only the library's own words and the documented error member names reach a caller or a log.
- A GitHub token, a GitHub device sign-in, a Forgejo token and a token of a Gitea release before 1.27.0 are not revoked by the library, as [Device sign-in](#device-sign-in) says.
- The OAuth authorization-code grant has no source here. To use it, implement `CredentialSource` yourself.
