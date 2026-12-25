# Credentials

This page covers how a client gets its token: the `CredentialSource` interface, the static source in the root package, the `creds` package's stored credentials, device sign-in and GitHub App sources, and the `gitcred` package that runs git with them. Read it before you connect a client to an account.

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

`forgeapi.NewStaticSource(conn, token, opts...)` builds the source of one token that never changes, for the connection and options the client will be opened with. The token is a `masked.Secret` from [`github.com/cplieger/go/masked`](https://pkg.go.dev/github.com/cplieger/go/masked), built with `masked.NewSecret(token)`.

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

## The credential store

`creds.OpenFileStore(dir, creds.WithSealer(sealer), opts...)` opens a credential directory as its one writer. The directory holds one file, `credentials.sealed.json`, at mode 0600, and the lock file `credentials.sealed.lock`. The directory is created at mode 0700 where it is absent.

A directory, file or lock file another user owns is refused with `creds.ErrDirNotPrivate`. Every open, read and write checks the directory. Every read of the store's file checks the file, and a floor's open checks the floor's file. The writer's open checks the lock file, and a floor's open checks `floor.lock`. An open floor's `Load` answers `creds.ErrFloorFailed` for a floor directory or file another user owns, and its moves for `floor.lock` too.

A credential or floor file the store's user cannot open at all is refused when it is opened, before its owner is checked, as a refused permission. The store answers `creds.ErrStorageFailed` carrying `fs.ErrPermission`, and an open floor `creds.ErrFloorFailed`. Neither refusal is latched: the next call checks again. Keep every parent of the directory writable only by the store's user or root: whoever can change a parent chooses which directory the path names.

Who else can reach the directory, by its mode or an access-control entry, is yours to decide: such a directory is opened, with one warning, `forgeapi credential directory reachable by others`, whose `reach` attribute names the classes that can, such as `reachable by group bits` or `reachable by the owning group`, or reads `unproven` where that cannot be shown, followed by `; observed` and the classes seen where there are any, and no path.

Every open logs it through `creds.WithLogger`'s logger, or through `slog.Default()` without one. That holds for a writer, a reader, a floor and `creds.ResetFileStore`; of the options, the last three take only `creds.WithLogger`. A reader that starts before the directory exists logs it at the first `Snapshot` that finds it. `creds.ResealHook`'s callbacks log it through the hook's options for each open they make: `Pending` opens a reader, and `Reseal` a reader, then the writer where values are stale. The writer's warning names no family.

Each warning is logged as the directory is opened, so an open that then fails, on a held lock file, a file that does not decode or a write not proved durable, has logged it too. A directory widened after the open is served, and warned of at the next open. The reach can be unproven, for example where the directory's access-control list cannot be read.

A key in the store names one connection. `Load(key)` answers an `Entry`: the record, or the absence the last removal under the key left. Every write is conditional on what the caller read, and answers false with nothing written where that no longer holds:

- `Create(key, entry.AbsentAt, rec)` stores a record where the key still holds the absence the caller read. The store draws the record's `Binding`, the name of one credential lineage, and sets its revisions.
- `Replace(key, prev, next)` stores `next` where the stored record equals `prev`. A `next` keeping `prev`'s `Binding` may change only `Settings`; a `Binding` of 0 takes a new one.
- `Remove(key, prev)` removes the record where it equals `prev`.

A write the operating system could not acknowledge answers `creds.ErrNotAcknowledged` with true and the record as published: readers may already see it, and the store learns whether it landed before it serves that key or writes again. `LoadSettled` finishes such a write and reads in one hold, and `Sync` finishes it without reading. `ErrRefreshInFlight` refuses a `Replace` that keeps the secret of a record being refreshed: call `AwaitRefresh`, load again and write over what it answers.

A record's `Settings` is the consumer's configuration for that connection, any JSON object, kept by `creds.NewSettings` in one canonical form of at most 64 KiB (`sealed.MaxAtRestPayload`, the most the store seals in one field). The library never reads it. `Settings` prints, logs and encodes masked, since a configuration can hold a TLS client key or a proxy password.

### One writer per directory

The store is built for one writer process per directory, and detects a second one only where the filesystem lets it:

- Over a local filesystem, a second `OpenFileStore` on the directory, in this process or another on the host, answers `creds.ErrWriterHeld` until the first is closed.
- Over a network mount that carries the lock to the server (NFS with locking on and `local_lock=none` or `local_lock=posix`, SMB on Linux 5.5 and later mounted without `nobrl`), a second writer on any host that mounts the directory is refused while the server keeps the first writer's lock. A network partition longer than the server's lease time, or a server restart outside the client's reclaim, can drop that lock without the writer noticing.
- Over a mount that keeps the lock on the client (SMB before Linux 5.5, NFS mounted `local_lock=flock`, `local_lock=all` or `nolock`, SMB mounted `nobrl`), a second writer on another host is not detected.

Every case not detected is a caller error: two writers on one directory can erase each other's commits. Where the directory sits on a network share, run the writer on one designated host.

The lease holds only where nothing else of the same user writes in the directory and no other user can list it. Keep the directory for the store alone: no other process creates, removes or lists entries in it. An access-control entry that grants another user listing or changing the directory's entries is yours to remove; the open's warning counts it.

Moving the directory aside and putting a copy at its path, or restoring its files over it, stops the running writer: its next write, read or `Sync` answers `creds.ErrWriterLost`, latched, and you close the store and open it again. Replacing or removing its lock file does the same. The writer checks the path and the lock file right before each read of its file and each move of its floor, and before each write once the new bytes are staged and synced, ahead of the commit that renames them into place; a move during that commit itself is not seen, so stop the writer before you move or restore its directory. A check of the path that cannot be made at all, for example while a parent directory is not searchable, answers `creds.ErrStorageFailed` instead and latches nothing. A reader keeps reading the directory it opened.

### A restored backup

Without a floor, a store opened over a restored file accepts it, and the restored records are served until each is saved over or removed. With `creds.WithFloor(floor)`, the store acknowledges a commit only once the floor settled it, and an open over a file that is neither the settled state nor that state with its pending step applied answers `creds.ErrRolledBack`. `creds.ResetFileStore(dir, floor)` then starts the store again empty, and every connection is checked and saved again. A reset can stop once its empty file may be in place, for example after a write the operating system could not acknowledge or a floor that did not confirm the step. It then answers `creds.ErrNotAcknowledged`, with the cause beneath it where one applies. Call it again once that cause is gone. `creds.OpenFileFloor(dir)` keeps a floor as `floor.json` in a directory the process's user owns, created at mode 0700 where it is absent and opened with the same warning where others can reach it, which must sit outside the credential directory and outside every backup that restores it, or a restore brings the floor back with the file.

A floor's open rewrites `floor.json`, and `Reserve`, `Settle` and `Abandon` read and write it, each holding the lock file `floor.lock` in that directory, so two floors on one directory never write over each other. While another floor holds the lock, a floor's open answers `creds.ErrWriterHeld` and a floor's move `creds.ErrFloorFailed`. A store's open or a reset that must move its floor answers `creds.ErrWriterHeld` before it writes: a store opening over a pending step, a new store over an empty floor, and every reset with a floor. Once a reset's empty file may be in place, it answers `creds.ErrNotAcknowledged` instead. Another floor moving it is one cause of these answers, so retry. A store opening over a settled floor with nothing pending only reads the floor, so it opens while the lock is held. An open floor whose path names another directory than the one it opened, for example after the directory was moved aside for a copy, answers `creds.ErrFloorFailed` until the path names it again, and so does a move whose `floor.lock` is replaced while it holds it; both carry `filesafe.ErrRaced`. Every write of `floor.json` checks both right before its rename. A floor's open that creates `floor.json` and cannot tell whether the write landed answers `creds.ErrNotAcknowledged`: open it again to finish.

`floor.lock` follows the rules of the store's lock file above: never remove or replace it, and keep the floor where the filesystem's locks reach every process that opens it. It is created at mode 0600 where it is absent, which needs a filesystem that supports hard links; on one that does not, create it yourself, owned by the store's user.

### Starting empty

The store reads and writes only its own two files. It never opens `credentials.json`, the clear record file of releases through `v3.0.0-dev.13`, and no option reads, converts, moves or deletes it. A store opened in a directory that still holds one starts empty beside it.

`creds.WithOldRecordDir(dir)` names the directory the old release kept that file in, and `FileStore.OldRecordFile()` then answers its path and whether it was there at open, so you can tell the person it is still on disk. To retire it, revoke the old tokens at the forge first, then remove the file: removing a file ends no token.

### The read-only store

`creds.OpenFileStoreReadOnly(dir, key, opts...)` reads a directory another process writes, as git's credential helper does. `key` is the `*sealed.Opener` that `sealed.OpenKeyFileReadOnly(ctx, path)` answers for the writer's key file. That open takes no lease, so the reader opens while the writer holds the key file, and the opener cannot seal. A nil `key`, or one holding no key, answers `creds.ErrNoSealer`. Of the options, the reader takes only `creds.WithLogger`. The opener keeps the keys it read, so a reader that runs across a key rotation opens the key file and the store again.

The reader has no write method, takes no lock, creates nothing, and is never refused because a writer exists or does not; a missing directory or file reads as no record. `Snapshot(ctx)` reads the file once and answers one whole commit. A reader cannot tell a restored file from the current one and serves whatever file is committed.

## Sealed records

Every secret a record holds is sealed at rest with [`github.com/cplieger/go/sealed/v2`](https://pkg.go.dev/github.com/cplieger/go/sealed/v2) under the `*sealed.Sealer` your app passes with `creds.WithSealer`, usually its key file's. A store opened without one, or with a `Sealer` that holds no key, answers `creds.ErrNoSealer`; nothing is ever written in clear instead.

The record's `token`, `refresh_token`, `destination` and `settings` are each sealed on their own with `SealAtRest`, under a purpose that binds the value to the record's family, the field, the store's id, the record's web base URL, the key the record is stored under, and its `Binding`. A sealed value moved into another field, into another record, into a record created again at the same key under a new `Binding`, or into another store's file, does not open, so editing a record's `Family`, `WebBaseURL` or `binding` in the file makes its secrets unopenable. A copy of the whole file, as a backup and its restore make, keeps the store's id and every record at its own key and `Binding`, so its values open wherever the same key file's `Sealer` reads it. The other fields stay clear and are not covered: someone who can write the file can change a record's expiry, scopes, usability, issue times, account or client id. They are not secrets, and the clear form lets an operator read the file while diagnosing.

A value that does not open, sealed under no key the `Sealer` holds or for another record or store, leaves its field zero, and the entry's `Unopenable` is true; the file keeps the value as it is. A `Remove`, or a `Replace` taking a new `Binding`, clears it, which means reconnecting that connection.

### Rotating the key

sealed's `rotate-key` gives the key file a new key and keeps the old one as the previous key, with the app stopped. Pass `creds.ResealHook(dir, opts...)` in the hooks map of `sealed.RotateInput`, with the options your app opens the store with, such as `creds.WithLogger(logger)`; its callbacks seal under the `Sealer` that `sealed.ResealInput` carries. It opens the directory inside each call, seals every stale value again under its own purpose, bound to the same record, and names a value that does not open by its record's family and binding, such as `github/7`, never its web base.

Once the app is running again, every read of a record through the writer seals that record's stale values again and writes them back, and `FileStore.PendingCount(ctx, in)` answers how many values still open only under the previous key, for sealed's `RetireInput`. A read-only store answers a stale value and leaves it as it is; `Snapshot.Stale()` counts them. [sealed's rotation guide](https://github.com/cplieger/go/blob/sealed/v2.0.0-dev.9/sealed/docs/rotation.md) gives the order of the steps.

## Stored sources

`creds.NewStoredSource(conn, store, key, binding, opts...)` builds the source of the record saved at `key` under `binding`, for the connection and options the client is opened with. It refuses, before any token, a record whose `Binding`, destination, `WebBaseURL` or `Family` is not its own, with `CodeReconnectRequired`, so a connection whose API base, CA, client certificate, proxy or options changed is checked and saved again before its source hands out a token.

A rotating record due within its refresh lead is refreshed under a claim the store commits before the refresh is sent and settles after it, so no refresh token is sent twice, across a crash included. A refresh the issuer may have processed and whose answer was lost marks the record spent. `StoredToken()` answers the committed token without refreshing, and `Committed()` answers a source that serves it with the same identity, for a client that must never refresh on its own.

`creds.WithCounters` and `creds.WithLogger` receive the store's and its sources' events: `Counters.NonDurableCredentialWrite`, and `Counters.RefreshOutcome` at each refresh's end. Every counter and log line runs once the call that reported it released its locks, so it may call the store. A caller holding a lock of its own uses `FileStore.Deferred(events)` and runs them with `events.Deliver()` once it released it.

### A stored credential's standing

`rec.Standing(now)` answers where a record you loaded sits, from the record alone, without building a source. It answers `CredValid`, `CredRefreshDue` once the token is inside its refresh lead and a refresh can be sent, including after the token expired, or `CredReconnectRequired` with the `EndReason` that ended the record:

- `EndExpired`: the token expired and nothing can refresh it.
- `EndCannotRefresh`: the record is of a kind a stored source does not serve, or a rotating record states no expiry.
- `EndGrantLapsed`: the record is due and its refresh token is past its own expiry.
- `EndSpent`: a refresh rotated the pair and its successor was lost.
- `EndRefused`: the issuer refused a refresh.

The reason is `EndNone` for the other two states. A record under a refresh claim reads `CredRefreshDue`. The record alone cannot tell a refresh in flight from one a stopped process left; a stored source marks the second spent at its next `Token`, and the record then reads `EndSpent`. A record never answers `CredRefreshing`: only a source's `State` knows that a refresh of its own is being sent.

## Device sign-in

`creds.StartDeviceGrant(ctx, conn, family, req, opts...)` starts an OAuth device grant (RFC 8628) on GitHub or GitLab for your OAuth application's `ClientID` and scopes. It refuses Gitea, a web base that is not `https` whatever the options allow (`CodePlaintextRefused`), and a verification page other than the family's own under the web base (`CodeGrantUnsupported`). The grant shows `UserCode()`, `VerificationURI()`, `VerificationURIComplete()` (GitLab's page with the code filled in, empty on GitHub), `Interval()` and `Expires()`, all read-only: the grant's timing is its own.

`Poll(ctx)` waits for the next allowed instant, never closer than the interval to another poll, then sends one. It answers false while approval is pending, the record and true once, then `CodeGrantConsumed`; `CodeGrantExpired` at the expiry, and `CodeGrantDenied` on a denial or after `Close`. The record carries the start's destination and a zero `Binding`: save it with `Create`. Every failure has `Source` true. Its `Status` is the status the issuer answered the poll, such as GitHub's 200 or GitLab's 400 for a denial.

`Status` is 0 where the failure reports no answer. That is a poll the network lost or that was refused before it was sent, by the attempt hook for example, and `CodeGrantConsumed` after the record. So is `Close` or the codes' expiry while the grant is pending. A `Poll` after the grant ended answers that end again, with its `Status` and figures, also after `Close` or the expiry.

`creds.RevokeRecord(ctx, conn, rec, opts...)` ends a record's credential at its forge where the credential can end itself:

- A GitLab device sign-in's grant, at GitLab (RFC 7009) by client id, which GitLab accepts from a public application.
- A static GitLab token, by `DELETE /personal_access_tokens/self`, which any token may send.
- A static Gitea token, by `DELETE /api/v1/token`, which any token may send from Gitea 1.27.0.

A credential that no longer authenticates answers nil. It refuses every other record with `CodeGrantUnsupported`, sending nothing: a GitHub token or device sign-in (GitHub's revoke route takes the OAuth application's client secret, so the person revokes it in GitHub's settings) and an App installation. Forgejo, which deletes a token only under the account's password, and a Gitea release before 1.27.0 answer that they have no such route, and the revoke answers `CodeGrantUnsupported` with that answer's status. Every revoke is sent only to the destination the record was saved for. A revoke that was sent and whose answer was lost answers `CodeUnreachable`, retryable, because revoking again is safe; where the call's context ended it, `errors.Is` finds the context's error. A failure of a request `RevokeRecord` sent has `Source` true, the status of the forge's answer to that request and that answer's rate-limit figures, and `Status` 0 where no answer came. Removing the record from the store is yours.

## GitHub App sources

`creds.ParseAppKeyPEM(issuer, pem)` or `creds.NewAppKey(issuer, signer)` holds an App's private key, the issuer being its numeric App id or its client id. `(*AppKey).JWT(ctx)` answers a fresh JWT as a `masked.Secret`. An `AppKey` prints and logs as the fixed text `creds.AppKey{[redacted]}`, naming neither its key nor its issuer.

`creds.NewAppSource(conn, key, cfg, opts...)` is the source of one installation for its life. `cfg.Installation` names it by id (`InstallationByID`), by account (`InstallationOfUser`, `InstallationOfOrg`, `InstallationOfRepo`), by GitHub Enterprise Cloud enterprise (`InstallationOfEnterprise`, refused on GitHub Enterprise Server and beside any grant but `FullGrant`), or as the only one (`OnlyInstallation`). `cfg.Grant` is `FullGrant()` or an `AppGrant` of permissions over at most 500 repositories named by `Repositories` and `RepositoryIDs` together.

- It mints on first use and again within the refresh lead before expiry, one call minting while the others wait. A mint that may have reached GitHub is not sent again in its call: a 5xx or a lost answer is `KindTransient`, retryable on your next call.
- A refusal only a person repairs, such as a 401, 404 or 422, holds 5 minutes, doubling to an hour; a rate limit holds its stated wait. Every call inside a hold answers it with nothing sent.
- `Mint(ctx)` mints a token to hand to another process and leaves the cached one. Its `InstallationToken` carries the grant GitHub answered: `Permissions`, `RepositorySelection`, `Repositories`, `SingleFile`, `SingleFilePaths` and `HasMultipleSingleFiles`.
- `Revoke(ctx)` ends the cached token at GitHub and drops it, so the next call mints afresh.
- `Resolve(ctx)` answers the installation's id. After a 404, a source that looked its installation up and finds another one there, a reinstall, ends with `CodeCredentialChanged` on every call: build a new source.

`creds.NewAppJWTSource(conn, key, opts...)` is the App's own JWT as a source, signed afresh for each request, for the routes an App calls as itself.

## The git credential helper

`gitcred.New(reader, opts...)` answers git's [credential helper protocol](https://git-scm.com/docs/gitcredentials) from a `creds.ReadOnlyFileStore`, so a git operation against a connected forge authenticates with that connection's token. Your program's helper subcommand opens the key file with `sealed.OpenKeyFileReadOnly` and the directory with `creds.OpenFileStoreReadOnly`, builds the helper and calls `Serve(ctx, action, os.Stdin, os.Stdout, os.Stderr)` with git's operation argument.

`gitcred.NewTokenHelper(conn, src, opts...)` serves one connection instead, with the token a creds source acquires at each `get`, for an app that holds its credential in a source rather than in a store a helper process reads. git starts a fresh helper process for each request, so the helper subcommand opens that source itself. Without acquiring a token, it refuses with `CodeConnectionInvalid` an anonymous connection, a family other than GitHub or GitLab (Gitea and Forgejo take the account's login as the git username, which a source does not carry), a web base no remote can match and a bound source built for another destination, and with `CodeRequestInvalid` a nil source and a GitHub App JWT source. A `get` hands git only a token from a creds acquisition minted for that connection's destination, never a GitHub App's own JWT, and declines anything else with `quit=1`.

`gitcred.Command(ctx, dir, helper, args...)` builds the git command for either helper, and `gitcred.NewHelperRef(bin, args...)` builds its `helper` from your binary's absolute path and its helper subcommand's arguments, quoted for git's shell.

- git is the image's own, from `/usr/bin` or `/bin`, never from `PATH`. Before your arguments the command sets `protocol.ext.allow=never`, clears `core.fsmonitor` and resets `credential.helper` to your helper alone; it disables terminal and askpass prompts (which also keeps `core.askPass` from running), sets `GIT_PROTOCOL_FROM_USER=0` and clears `GIT_CONFIG_COUNT`, `GIT_CONFIG_PARAMETERS` and the four pathspec variables. The rest of the environment is inherited, so your user and system configuration still load.
- The token reaches git through the helper protocol alone: the command carries none in its arguments or environment.
- git runs in a session of its own. When the context ends while it runs, its whole process group is killed, hooks and helpers included, and `Wait` waits at most five seconds more for pipes a descendant still holds.
- It refuses with `CodeRequestInvalid` a top-level `-c` or `--config-env` that names `credential.helper` (any subsection), `protocol.allow` or any `protocol.<name>.allow`, `core.fsmonitor`, `include.path`, `includeIf.<condition>.path` or any alias, each of which could undo a guard. `-c` splits at the first `=`, `--config-env` at the last, and the section and key match in any ASCII case. The subcommand's own options are left alone. Name a concrete subcommand, and never pass untrusted text as a top-level option: a repository's hooks, filters and `core.sshCommand` still run, as git runs them for any command.

`gitcred.Redact(s)` strips credentials from what git, a hook or a remote wrote before you log or show it: a URL's userinfo and the value of each header, field, variable or query parameter whose name names a credential, an `Authorization` value keeping its scheme word. It is best effort, and a second call changes nothing; cap its result, never its input.

- A `get` is answered from one snapshot: the record whose `WebBaseURL` owns the remote's scheme, host, port and path answers its access token, never its refresh token, with `password_expiry_utc` where the token expires. The longest base path owns a remote; two records with equal bases decline it as ambiguous. A connection saved under a path (`https://host/gitlab`) needs git to send the path, which it does under `credential.useHttpPath` for that origin. A record whose web base host is not ASCII owns no remote: save an internationalized host in its punycode form, such as `https://xn--bcher-kva.example`.
- The helper refuses, before it reads the store, a remote whose attributes are not plain: a host outside letters, digits, `-`, `.` and `_` or a bracketed address, or a path segment that is empty, `.`, `..` or holds `\`, `%` or a control byte.
- A decline for a remote a record owns writes `quit=1`, so git asks no later helper for that remote's credential. A store the helper cannot read writes `quit=1` for every remote, since no owner can be decided. `Counters.HelperDecline` counts each decline by reason: `unowned_origin`, `input_invalid`, `path_required`, `ambiguous_owner`, `expired`, `refreshing`, `reconnect_required`, `spent`, `no_account` or `store_unreadable`, and for a token helper `source_failed`, `app_jwt` or `other_destination`.
- `erase` and `store` write nothing, so a record stays after git reports a failed authentication; `Counters.HelperErase` counts an erase for a remote a record owns, or a token helper's connection owns, and a token helper acquires nothing for it. The helper never refreshes: the process holding the writer does.

## What the library leaves out

- An issuer's `error_description` and `error_uri` are free text the library neither keeps nor renders ([RFC 6749 §5.2](https://www.rfc-editor.org/rfc/rfc6749#section-5.2) defines both as optional human-readable text), so only the library's own words and the documented error member names reach a caller or a log.
- A GitHub token, a GitHub device sign-in, a Forgejo token and a token of a Gitea release before 1.27.0 are not revoked by the library, as [Device sign-in](#device-sign-in) says.
- The OAuth authorization-code grant has no source here. To use it, implement `CredentialSource` yourself.
