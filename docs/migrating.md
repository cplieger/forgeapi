# Upgrading

This page lists, newest first, what each breaking change of forgeapi changed and the edits a consumer makes for it. To find the steps between your pin and the new one, run `git diff <your tag>..<new tag> -- docs/migrating.md`, and do the edits it adds oldest first.

## The message of a log line is a name

Each message was a sentence. It is a name now, and what the sentence said beyond the name stands in the field `detail`. The levels are the same, and so are the other fields but for two: `instance` is the host alone on each line, where the lines of stored credentials had the whole address, and `base_path` is gone. [Log lines](logs.md) lists them all.

### Edits, in order

1. If a test, an alert or a log query of yours looks for an old message, look for the name. A test that wants an old message to be absent passes without proving anything, so change it too.
2. The lines of `ssrf` and `httpclient` have names too. The `docs/migrating.md` of each has its own table.
3. If you search by `instance` for a whole address, search for its host.

| Old message | Name |
| --- | --- |
| `forgeapi request` | `forgeapi.request.ended` |
| `forgeapi unmapped enumeration value` | `forgeapi.value.unknown` |
| `forgeapi: HTTP/2 is off on this connection because ...` | `forgeapi.http2.off` |
| `forgeapi credential refresh` | `forgeapi.renewal.ended` |
| `forgeapi refreshed credential dropped: ...` | `forgeapi.renewal.dropped` |
| `forgeapi credential store failed` | `forgeapi.store.failed` |
| `forgeapi device grant refused` | `forgeapi.device_grant.refused` |
| `forgeapi git credential input refused` | `gitcred.input.refused` |
| `forgeapi git credential helper cannot read the connections` | `gitcred.connections.unread` |
| `forgeapi git credential needs the repository path` | `gitcred.path.missing` |
| `forgeapi git credential owner is ambiguous` | `gitcred.owner.ambiguous` |
| `forgeapi git credential declined` | `gitcred.credential.declined` |
| `forgeapi git credential erase kept the connection` | `gitcred.connection.kept` |

## A failed call speaks in the shared sentences

A call that got no answer said why in words of forgeapi's own, such as `nothing accepted the connection`. It says so in the sentence that `httpclient.Describe` has for every server now: `Nothing answers at the server's address and port.` The codes, the kinds and what is retried are the same. `Error.Describe` and `Error.CauseWord` are new: a sentence for a person, and a word for a log line.

### Edits, in order

1. If you match `Error.Message` or the `error` of a `forgeapi request` line, match the code in its place. The sentences are not fixed.
2. In the `forgeapi request` line, `retried_on` is a word, such as `refused` or `timeout`, or the code where no word is known. It was a sentence. A status is still its number. The line of a call that the network ended has the same word as `cause`, so match that where you told a failed lookup from a refused connection by the text.
3. Take `github.com/cplieger/go/httpclient/v2` `v2.0.0-dev.51` and `github.com/cplieger/go/ssrf/v2` `v2.0.0-dev.29` or later, both together.
4. If you kept a table that turns our codes into sentences for failures of the network, `Error.Describe` or `httpclient.Describe` can take its place.

## A token that may not list organizations can sign in

`ListOwners` answers the account's own namespace, marked `PartialTokenScoped` and with no `Next`, where the token lacks the scope for organizations or groups: one of `repo`, `read:org` and `user` of a classic GitHub token, `read_api` at GitLab, `read:organization` at Gitea and Forgejo. It was an error, so `forgewire` let nobody sign in with such a token. Every other refusal is an error as before, single sign-on and a 404 among them. So is this one where the call has not read the account itself, as on a later page. A throttle after the account was read marks the page `PartialRateLimited` with a `Next`, as it did. `ListAll` still refuses with `CodeListIncomplete`.

### Edits, in order

1. If your code tells a missing permission by the error of `ListOwners`, look at `Page.Partial` in place of it.
2. If your page lets people choose among the owners of a check, let them also type one in where `owners_partial` is true.

## A save from before a removal brings nothing back

`forgewire` refuses a save whose check was made before somebody removed that connection, with `connection_changed`. Since `forgewire/v1.0.0-dev.1` the same save sent again within 15 minutes stored the token anew. A save or a removal whose earlier try may have landed answers `outcome_unknown` where the store cannot be read, and no longer that nothing was written. Nothing in your code changes.

`gitcred.Helper` has a new field, `PassOn`. With it, git goes on to its next helper, or asks the person, where a connection needs a new sign-in or names no account. Without it git asks nobody else, as before.

### Edits, in order

1. If your app deletes a connection's row by itself, do that through `Connector.Remove`. An old save is refused only after a removal forgewire did.
2. If your page tells people that git uses their other helpers once a connection needs a new sign-in, set `PassOn` before the first `Serve`. Tell them too that another helper may hold another account for the same address.

## Secrets come from core

`masked.Secret`, the type of every token, key and password forgeapi takes or gives, is the one of `github.com/cplieger/go/core/masked` now. It was the one of `github.com/cplieger/go/masked`. The package is the same, but Go takes the two for different types, so a secret of the old module does not compile here.

`core` is one module for the small packages of `cplieger/go`. forgeapi takes `jsonx`, `textsafe` and `urlform` from it too, which changes nothing for you.

### Edits, in order

1. If your app uses `forgewire`, take a version after `v1.0.0-dev.5` in the same step. An older one hands forgeapi a secret of the old type.
2. Raise every other library of yours that takes a `masked.Secret` to a version that stands on `core`, in the same step.
3. If your app calls `httpclient` itself, do [its own steps](https://github.com/cplieger/go/blob/dev/httpclient/docs/migrating.md) up to `v2.0.0-dev.45`, the version forgeapi brings with it.
4. Follow the [upgrading page of `core`](https://github.com/cplieger/go/blob/dev/core/docs/migrating.md) for your own code. It lists the packages that moved, the few calls that changed, and a command that rewrites the imports.

## A write is called unsent only with proof

forgeapi says of a failed write that it never left only when `httpclient` can prove it. Over HTTP/2 a call cancelled at the wrong moment could be called unsent although the forge ran it. That is `CodeOutcomeUnknown` and `DispatchPossible` now.

A wire of your own under `WithWireTransport` has no such proof unless it is an `*http.Transport`. A write, or the renewal of a sign-in, that fails there without an answer is `CodeOutcomeUnknown` where it was `CodeUnreachable` before.

### Edits, in order

1. If you pass a wire with layers of its own over an `*http.Transport`, wrap that transport in `httpclient.WitnessSend` of `github.com/cplieger/go/httpclient/v2`, `v2.0.0-dev.39` or later. Send every request through it, with the request's own context.
2. If a test of yours answers with a dial error of its own making, let it come from such a transport whose `DialContext` returns that error.

## Tags, branches and files with other characters

Every call takes a tag, a branch or a commit by its name in git, such as `@biomejs/biome@2.6.10` or `fix/#12`. `ReadFile`, `ListDir`, `WithPath` and `WithWorkflow` take file names with spaces and letters outside ASCII. Before, forgeapi refused them without asking the forge. A name with an encoded character such as `%2F` is still refused, and so is one over 512 bytes. A range of commits such as `v1..v2` is refused now, with `CodeRefInvalid`.

### Edits, in order

1. If you put a name that `ValidateRef` accepted into an address of your own, encode it with `url.PathEscape`. A name can hold `#`, `%` and letters outside ASCII now. forgeapi's own calls encode each name.

## Who is meant by an item, and who spoke last

A pull request and an issue name who they are assigned to, and `ListMyPRs` and `ListMyIssues` can list what your account is assigned to. A pull request says whether changes are asked for its newest commit. `WithLastWords` reads who wrote the ten newest comments and reviews on an item. `ListRuns` can be held to one branch or one workflow file, and it tells a run that waits for a timer from one that waits for a person. A release file carries the digest GitHub keeps of it. [Options](connecting.md#options) describes each.

### Edits, in order

1. If you hold `Client.ReadIssue` behind an interface or a function type of your own, add `opts ...forgeapi.ReadOption` to its parameters. A call needs no change.
2. Add a case for `WaitTimer` where you handle every `WaitReason`. `ListRuns` answers it only under `WithWaitReasons`.

## An answer is read by the names it is written with

forgeapi reads every answer with `jsonx` `v2.0.0-dev.3`, so by the rules of Go's `encoding/json/v2`. A member called `ID` no longer fills what forgeapi reads as `id`. An answer that holds both is no longer refused, only one that repeats a name exactly. No forge answer forgeapi has recorded changes by this.

A change sent as a GraphQL document whose answer does not decode reaches your attempt hook as `ResultUnknown` now. It was `ResultOK`, although nobody could say what the forge had done.

### Edits, in order

1. If your app calls `github.com/cplieger/go/jsonx/v2` itself, do [its own steps](https://github.com/cplieger/go/blob/jsonx/v2.0.0-dev.3/jsonx/docs/migrating.md). forgeapi brings `v2.0.0-dev.3` with it.
2. If your tests serve forge answers of their own, write each name as the forge does.
3. If your attempt hook counts results or alerts on them, expect such an answer among the unknown ones.

## A GitHub App's key has at most 4096 bits

`creds.ParseAppKeyPEM` and `creds.NewAppKey` refuse a larger key with the new code `CodeAppKeyTooLarge`, because every signature of it costs your app more. GitHub issues keys of 2048 bits.

Two waits are shorter now. While a forge takes long to renew a token that is still good, `Token` answers that token after 3 seconds, and the renewal goes on. All calls together wait once for each renewal. `Client.ListRuns` for queued or waiting runs no longer skips a run because another one started between two of its pages, and it reads past GitHub's 1,000 runs for one filter. [No list is a snapshot](pagination.md#walking-a-list-whole), as before.

The same wait holds for the installation tokens of a GitHub App. After a renewal that brought no new token, the next one is tried 30 seconds later as long as the old token is good.

A renewal of a sign-in now has an operation time of its own, 20 seconds unless you set `WithOperationTimeout`, however little time the call has left that needed it. A forge that sends nothing for 15 seconds is given up earlier. Before, such a renewal could be cut off, and the connection then needed a new sign-in.

The walk through waiting runs reads the oldest second of each page once more. So a list of nearly 300 runs can need a fourth page and be marked `PartialBudget` where it was whole before. Set `WithListPages` higher if you have that many.

### Edits, in order

1. If your app takes App keys from people, say what `CodeAppKeyTooLarge` means where you handle `CodeAppKeyInvalid`.

## A GitHub App is a stored credential of its own

An App's private key can be a row in your store now, and one row serves every installation of the App. [A stored App](credentials.md#a-stored-app) describes it. The record of a single installation, which no source could ever use, is gone with `Record.GrantDigest` and `creds.DigestGrant`.

`Client.Whoami` answers the App under its own JWT, where it failed before. `Record` has two new fields, `AppKey` and `AccountID`.

### Edits, in order

1. Drop `Record.GrantDigest` and `creds.DigestGrant`. A record of kind `CredKindAppInstallation` can no longer be saved or read.
2. If you keep an App's key in your settings, save it as `creds.NewAppRecord` builds it, and take the key from `custody.AppKey` in place of `creds.ParseAppKeyPEM`.
3. If you use `connect`, take it with `connect/v1.0.0-dev.63` or later. It is called [forgewire](../forgewire/docs/migrating.md) since then.
4. Add a case for `AccountKindApp` where you handle every `AccountKind`.

## Your app keeps its credentials itself

`creds` has no store of its own any more. Your app keeps each connection's credential in its own database, or in a private file, and gives `creds` two functions to read and update it. Gone are `FileStore`, `ReadOnlyFileStore`, `Floor`, `FileFloor`, `ResealHook`, `Settings`, `Store`, `Events` and the options and errors that belonged to them. Nothing reads the old store's files. [Stored credentials](credentials.md#stored-credentials) describes the new shape.

If your app uses `connect`, take connect v1.0.0-dev.62 or later with it.

### Edits, in order

1. Give your store a row for each connection with a key, a `Binding` and a sealed text, and write the two functions of `creds.Keeper` over it. Run `credstest.TestKeeper` over them.
2. Build one `creds.NewCustody(keeper, opts...)` for your app in place of `creds.OpenFileStore`. `WithLogger` and `WithCounters` stay. Call its `Shutdown` before you close your store.
3. Save a new connection in your own transaction: take the text from `rec.Stored()`, seal it and write the row. A record from a device sign-in is ready as it is. [What you store](credentials.md#what-you-store) shows one built from a pasted token. Do this, and every removal, between `custody.Hold` and its `release`, where you called `Create`, `Replace`, `Remove` and `AwaitRefresh` before.
4. Keep what you stored in `Record.Settings` in your own tables. Seal the secrets in it, such as header values, a client key or a proxy password.
5. Replace `creds.NewStoredSource(conn, store, key, binding, opts...)` with `custody.Source(conn, key, binding, opts...)`. `Binding` is an `int64` now. `Record.Revision` and `Record.SettingsRevision` are gone.
6. Pass a context to `StoredToken`.
7. Drop `UsabilityRefreshing` and `Counters.NonDurableCredentialWrite`.
8. Build git's helper inside your running app with `gitcred.New(sources, opts...)`, and let the program git starts pass its input there. In `Counters.HelperDecline`, `unavailable` takes the place of `expired` and `refreshing`, and `reconnect_required` that of `spent`.
9. Have every person sign in again, or paste their token again. Remove the old folder afterwards. Removing a file ends no token, so end at the forge the tokens that nobody uses any more, never one a person pasted again.

## Waiting runs can be read by state and time, past 1,000

`actions.ListQueuedRuns` takes list options now. `forgeapi.WithRunState` reads the runs of one state. It asks for one to three GitHub statuses, where the plain call asks for six, and each takes one request per 100 runs. `forgeapi.WithSince` reads the runs created at or after a time. The walk now goes on past the 1,000 runs GitHub serves for one filter. The page still says in `Partial` when a page budget or a single second with more than 1,000 runs cut it.

Every run list with a state filter now marks a list that GitHub cut at 1,000 runs with `PartialResultWindow`. Before, such a list could look complete.

### Edits, in order

1. Change a variable or an interface that holds the function's type: its last parameter is `...forgeapi.ListOption`. A plain call needs no edit.
2. Expect `ListAll` to answer `CodeListIncomplete` for a list by state with more than 1,000 runs. Read it under `WithSince`.

## An outage no longer ends a stored sign-in

A stored source ends a sign-in only where the issuer refuses the refresh token or replaces the pair with one the store cannot hold. Before, every refresh without a usable answer ended it: a 5xx, a 429, a redirect, a lost connection, or a process that stopped during the refresh.

### Edits, in order

1. Expect `Token` to answer the stored token during an outage while that token has not expired. After its expiry, `Token` answers an error with `Retryable` true, where it answered `CodeReconnectRequired` before. Its `Code` is empty, or `CodeReserveHeld` while a wait the issuer stated is held. Ask the person to sign in again on `CodeReconnectRequired` alone.
2. Expect a declined refresh to answer the stored token too while it has not expired, and `CodeValidation` after that.
3. Expect `Counters.RefreshOutcome` with `CredRefreshDue` for each refresh that settled nothing, at most one every 30 seconds for a record.
4. Expect `StoredToken` to answer a retryable error, not `CodeReconnectRequired`, for a refresh a stopped process left. The next `Token` sends that refresh again.
5. Expect `AwaitRefresh` to release the claim of a stopped process where it marked the record spent.

## A credential writer checks its directory and lock file before each read and write

A credential store, a reset and a floor's open and moves now check that the path still names the directory they opened and that the lock file is still the one they locked: once they hold the lock file, right before each read they decide on, before each move of a floor, and before each write, once its new bytes are staged and synced and before the commit renames them into place. A directory moved, or a lock file replaced, during that commit itself is not seen. A floor's `Load` takes no lock and checks the directory alone. The answers change in these cases:

- `creds.OpenFileStore` and `creds.ResetFileStore` answer `creds.ErrStorageFailed` carrying `filesafe.ErrRaced`, and write nothing, where the lock file is replaced, by a symlink included, while they open or before a reset writes, as they already did for a moved directory.
- An open store whose directory moves, or whose lock file is replaced, right before a recovery write or a move of its floor answers `creds.ErrWriterLost`, latched, instead of writing through the old directory or moving the floor.
- A reset whose check fails after its empty file was written, right before it settles its floor, answers `creds.ErrNotAcknowledged` carrying that refusal, `creds.ErrStorageFailed` with `filesafe.ErrRaced`: the empty file may be in place.
- A floor's `Reserve`, `Settle` or `Abandon` whose `floor.lock` is replaced while it holds it answers `creds.ErrFloorFailed`. A floor's refusals now carry the sentinel of their cause, such as `filesafe.ErrRaced` for a moved directory or a replaced lock file and `creds.ErrNotDurable` for a write the medium did not prove durable.
- `creds.OpenFileFloor` creating its first `floor.json` with a rename of unknown outcome answers `creds.ErrNotAcknowledged` where it answered `creds.ErrStorageFailed`: open it again to finish. Rewriting an existing floor's file, or a floored store's open rewriting its credential file, with a rename of unknown outcome answers `creds.ErrNotDurable` where it answered `creds.ErrStorageFailed`: the bytes were the file's own, so the file holds them either way.
- A floor's `Abandon` with no step pending, a retry after a reply that was lost, writes `floor.json` again to prove it durable, as `Settle`'s retry does, and answers `creds.ErrFloorFailed` carrying `creds.ErrNotDurable` where the medium does not prove it.

Two costs come with it on the ordinary path. Every write of `credentials.sealed.json` and of `floor.json` syncs its staged bytes before the check, and the commit syncs them again: one more `fsync` per credential write and per floor move. Writes happen at a sign-in, a refresh and a floor move, never per request. A floor's `Abandon` now rewrites and syncs `floor.json` whenever no step is pending; a store calls `Abandon` only for a pending step it found at open.

### Edits, in order

1. Read `creds.ErrNotAcknowledged` from `creds.OpenFileFloor` as a first floor that may be in place, and call it again once its cause is gone.
2. Where you test for `creds.ErrStorageFailed` from `creds.OpenFileFloor` over an existing floor, or from a `creds.OpenFileStore` with a floor over an existing credential file, after a rename the operating system could not acknowledge, test for `creds.ErrNotDurable` instead.

## A reset that may have written its empty file answers ErrNotAcknowledged

`creds.ResetFileStore`, and the first `creds.OpenFileStore` of a new store over an empty floor, now answer `creds.ErrNotAcknowledged` once the empty file may be in place. That covers a write the operating system could not acknowledge, a write the medium did not prove durable, and a floor that did not confirm the step. Beneath it they carry `creds.ErrNotDurable`, `creds.ErrFloorFailed` or `creds.ErrFloorSuperseded` where one of them is the cause, so `errors.Is(err, creds.ErrNotDurable)` still holds where it did. Such a reset answered `creds.ErrWriterHeld`, `creds.ErrFloorFailed`, `creds.ErrStorageFailed` or a bare `creds.ErrNotDurable` before, as if nothing had been written.

`creds.OpenFileStore` and `creds.ResetFileStore` also check that the path still names the directory they opened, once they hold the store's lock file and again right before they write the credential file, as a floor's open does. Where it does not, they answer `creds.ErrStorageFailed` carrying `filesafe.ErrRaced` and write no credential file.

### Edits, in order

1. Read `creds.ErrNotAcknowledged` from `creds.ResetFileStore` as a reset that may have discarded the records without finishing. Call it again once its cause is gone. Do the same for the first `creds.OpenFileStore` of a new store over an empty floor.

## A floor locks each move and checks its directory on every call

A floor now holds the lock file `floor.lock` in its directory while `creds.OpenFileFloor` rewrites `floor.json` and while `Reserve`, `Settle` or `Abandon` read and write it. Two floors on one directory, in one process or two, could write over each other's step before. While another floor holds the lock, an open of a floor now answers `creds.ErrWriterHeld`, as does an open of a store or a reset that must move its floor, before it writes: a store opening over a pending step, a new store over an empty floor, or a reset. A move answers `creds.ErrFloorFailed`.

An open floor also answers `creds.ErrFloorFailed` while its path names another directory than the one it opened, as the writer answers `creds.ErrWriterLost`. A writer whose check of its path or lock file cannot be made at all, for example while a parent directory is not searchable, now answers `creds.ErrStorageFailed` and goes on once the check works, instead of latching `creds.ErrWriterLost`.

### Edits, in order

1. Retry `creds.ErrWriterHeld` from `creds.OpenFileFloor` or from a `creds.OpenFileStore` with a floor, and `creds.ErrFloorFailed` from a floor's `Reserve`, `Settle` or `Abandon`: another floor on the same directory moving it is one cause. Where the refusal persists, check what holds `floor.lock`, and the floor's directory and files.
2. Where every call of an open floor answers `creds.ErrFloorFailed` after its directory was moved or restored, close the store and the floor, then open the floor at its path and the store over it again.

## A reader, a floor and a reset log through WithLogger

`creds.OpenFileStoreReadOnly`, `creds.OpenFileFloor` and `creds.ResetFileStore` take options, of which only `creds.WithLogger` applies: their one warning of a credential directory others can reach goes through that logger, as the writer's does. `creds.ResealHook` now gives its options' logger to the reader it opens to count what is pending too. Without the option each logs through `slog.Default()` as before.

### Edits, in order

1. Where you pass `creds.WithLogger` to `creds.OpenFileStore`, pass it to `creds.OpenFileStoreReadOnly`, `creds.OpenFileFloor` and `creds.ResetFileStore` too, so their warning reaches your logger.

## A credential or floor file another user owns refuses the read

Every read of a credential store's file, `credentials.sealed.json`, and of a floor's file, `floor.json`, now checks on the descriptor it reads from that the process's effective user owns the file. A user who could write in a credential directory others can reach could put a file of their own in its place.

`creds.OpenFileStore`, every read and write of an open writer, `creds.ReadOnlyFileStore.Snapshot` and `creds.OpenFileFloor` refuse a file another user owns with `creds.ErrDirNotPrivate`, carrying `filesafe.ErrNotOwned`, where they read it before. A credential or floor file the store's user cannot open at all is refused when it is opened, before its owner is checked, as a refused permission, as before. An open floor's operations now check the floor's directory as the store's reads do, and answer `creds.ErrFloorFailed` for a floor directory or file another user owns.

An open of a store, a reader, a floor or a reset that sees its path stop naming the directory it holds, such as a path swapped for a symlink while it opens, answers `creds.ErrStorageFailed` carrying `filesafe.ErrRaced`: retry the call. The checks of the lock file are unchanged, and who else can reach the file is not warned of: the reach warning describes the directory alone.

### Edits, in order

1. Read `creds.ErrDirNotPrivate` as the directory, its file or its lock file belonging to another user, for example after a restore made by another account. Check that the file is the one you restored, then give it back to the store's user. `creds.ResetFileStore` is not a repair: it starts the store again empty, every connection is reconnected, and it cannot take over a floor, lock file or directory another user owns.
2. Read `creds.ErrFloorFailed` from an open floor's `Load`, `Reserve`, `Settle` or `Abandon` as possibly the floor's directory or `floor.json` belonging to another user, or one the store's user cannot read. Give back what another user owns, give the store's user search on the directory and read on the file again where a restore took them, and call again: the refusal is not latched.

## GitLab ids are read only in the form GitLab writes them

forgeapi reads every GitLab global id, `gid://gitlab/<model>/<id>`, in the one form GitLab writes it: a positive decimal id with no sign and no leading zero, within int64. A GitLab answer naming a project, pipeline, group, user or namespace by an id of another form now refuses the read with `CodeValidation`: `ListPRs`, `ReadPR`, `RerunFailedChecks`, `ResolveOwner`, `ListOwners`, `ListRepos` for an owner, and every repository-scoped document of an extension, `ListFindings` included. Such an id used to read as the number it ended in, and an id past int64 as the largest one, so two different ids could compare equal. A finding's `ConfirmedBy`, `ResolvedBy` or `DismissedBy` whose id is not a user id keeps its username and now has `ID` 0.

### Edits, in order

1. Treat `CodeValidation` from these reads as a malformed answer, as for any other read.
2. Where you store a `security.Person`, read `ID` 0 as an account GitLab named by its username alone.

## GitLab security findings refuse a path given to another project or group mid-walk

`ListFindings` now holds the project or group its first page answered. On a project, a later page answering another project at the path refuses the read with `CodeRepoRefStale` (`KindMoved`), its `Moved` naming the first page's project by id, as every repository read does. On a group, a later page answering another group refuses it with `CodeListChanged`, which is retryable, and a page answering a group without its id refuses it with `CodeValidation`. Such a walk used to answer the findings of both in one list, and could call it `CoverageComplete`.

### Edits, in order

1. On `CodeRepoRefStale` from `ListFindings`, find the project by the id in `Moved` and re-point the stored reference, or read the path again if you meant the project now there.
2. On `CodeListChanged` from `ListFindings`, read the group again.

## forgeapi builds for Linux only

forgeapi now supports Linux only: its code and tests for Windows, macOS and the other systems are gone. Target Linux when you build a program that uses it, and run its tests and deployments on Linux. A program that must target another system stays on a release from before this change. Nothing changes on Linux.

## GitLab and GraphQL lists refuse an answer that cannot say where they go on

Every GitLab list that pages by page number, an extension's included, now reads its next page as `docs/pagination.md` says. It used to read `X-Next-Page` alone. It ended the list where that field was missing or named no number, with no error and no marker, even where the `Link` header named the next page. It also followed any page number the field named. A `Link` header that names the next page by its number now continues the walk. A page number in either field may carry leading zeros. An answer whose fields disagree, repeat, name another page, name a last page after the one read and no next one, name a keyset position beside the page number or say nothing about the next page now refuses the page with `CodeAnswerMismatch`.

Every list read through a GraphQL document, on GitHub and on GitLab, now reads its next page from the connection's `pageInfo` as `docs/pagination.md` says. So do the walks a call makes on its own: a commit's checks, a pull request's checks and GitLab's security findings. A page whose `hasNextPage` is missing, or is true with no cursor, an empty one or one already asked after, now refuses the page with `CodeAnswerMismatch`. Such a page used to end the list or the walk with no error, and a check fold read from it counted as whole. A GitHub check page whose errors end the fold, as below, is checked for the commit it answers first, and its contexts and `pageInfo` are not read.

A commit's checks and a pull request's checks read past their first page now stay on the commit that page answered: every later page asks for that commit by its id, and on GitHub, Gitea and Forgejo a later page that answers another commit, or on GitHub another repository or no checks, refuses the read with `CodeAnswerMismatch` (one whose commit an error that can reach the fold left null ends the fold instead, as below). On Gitea and Forgejo a first page that names another commit than the full commit id asked for, and a page that names no commit but holds checks, a count or a `Link` header, now refuse the read with `CodeAnswerMismatch` too, where earlier versions folded them. A page that names no commit, holds no check, states a `total_count` of 0 and carries no `X-Total-Count` or `Link` header is the answer Forgejo and Gitea before 1.25 give for a page holding no check: on the first page it reads as no check, `Ref` as asked, and on a later page it ends the fold. The later pages used to ask for the branch or the pull request again, so a push between two pages could fold two commits' checks into one answer, or end the fold as whole. A pull request whose last commit is not its head now refuses the read with `CodeAnswerMismatch` too.

On github.com, `ListTargets` and `ReadTarget` now take each target and its stack's first 100 entries from one answer. They used to read the first 10 entries with the target and the rest page by page in later requests, so a stack that changed between two requests could make a readable stack from two states, or pair the target's head with another moment's stack. A pull request whose own entry lies past its stack's first 100 entries now has `Readable` false, as `Merge` already refuses it with `CodeStackTooDeep`.

On GitHub, a page of a commit's or a pull request's checks that answers an error that can reach the fold now ends the fold there, on every page and on every pull request read. Such an error names no path, a field on the way to the rollup (the repository, the list of pull requests, the pull request or commit read, its commits or its head commit), or a field at or under the rollup. Then `State` is `CheckUnknown` with no count, the contexts of the pages before it are kept, and `Partial` is `PartialForbidden` where each such error is GitHub's `FORBIDDEN`, else `PartialGraphQLPartial`. An error beside the fold, such as one at `rateLimit`, leaves a commit's checks whole. A pull request used to keep a verdict and counts beside `PartialGraphQLPartial`, which an error that left out one of the count arrays made wrong, and a list page carried that marker for its rows. Now the row whose fold an error reached is marked, once; a pull request read alone is marked `PartialGraphQLPartial` where another error fell beside the fold, and a list page where an error reached every row or fell beside every fold. A commit's first page whose commit such an error left null now fails the read as an upstream error, where it answered `CodeRefInvalid`.

`ListMyIssues` and `ListMyPRs` on GitLab under a user owner now walk the user's projects by id, newest first, and resume at the project the continuation names. They used to walk them by page number and resume at a project's place on its page, so a project the user created or removed between two pages could repeat or skip items with no error. A continuation an earlier version stored for such a walk is refused with `CodeCursorInvalid`.

A few answers now read as unfinished where they read as whole before:

- A GitLab security findings walk cut at its 50-page cap is never `CoverageComplete`, even where its rows match GitLab's count.
- A GitLab merge request whose labels do not say they end is marked `PartialPaginationCap`. One whose reviewers do not say they end is marked too, and its changes-requested count is `CountUnknown`. Such a marker's `OmittedAtLeast` is 0 unless the answer shows a row left out.
- A finding whose links do not say they end has `MoreLinks` set.
- A GitLab user's `ListRepos` whose empty first page names a next page returns that page with its `Next` and no `PartialProfileHidden`; so does an empty filtered first page whose unfiltered check names a next page.
- GitLab `LatestRelease` answering an empty first page that names a next page refuses the read with `CodeAnswerMismatch`, where it answered `KindNotFound`.

### Edits, in order

1. Treat `CodeAnswerMismatch` on a list page or on a call that walks pages as a failed read of that page, as on any other page: retry later, or report the instance.
2. Read again any GitLab list an earlier version answered whole where a proxy or a custom front end sits between the client and GitLab and may drop `X-Next-Page`.
3. Discard every stored continuation of a GitLab `ListMyIssues` or `ListMyPRs` under a user owner, and walk that list again from its first page.
4. Where you read a GitHub pull request's check verdict or counts beside `PartialGraphQLPartial`, on the pull request or on its list page, read the row's own check `State` and counts instead: a fold an error reached is `CheckUnknown` with no count, to read again later, and a verdict beside the marker is one no error reached.

## Continuations of Gitea and Forgejo path histories start again

A continuation of `ListCommits` called with `WithPath` on Gitea or Forgejo now carries its own encoding, so one an earlier version stored is refused with `CodeCursorInvalid`. Under a path, earlier versions could return Forgejo 16 and later history pages with commits missing and no error, wherever the page bound was below the instance's `COMMITS_RANGE_SIZE` (50 by default).

### Edits, in order

1. Discard every stored continuation of a Gitea or Forgejo `ListCommits` called with `WithPath`, and walk that history again from its first page.
2. Read again any Forgejo 16 or later path history that an earlier version read at a page bound below the instance's `COMMITS_RANGE_SIZE`.
3. A Forgejo 16 or later path history that now ends with `PartialResultWindow` was read by a client whose `max_response_items` is below the instance's `COMMITS_RANGE_SIZE`. Walk the history again from its first page a minute later, when the client has read the maximum again. If it still ends so, the instance's own `max_response_items` is below its range size: the rest of each range stays out of the API's reach until the administrator raises it to at least the range size.

## A credential directory others can reach is opened with a warning

forgeapi now takes `github.com/cplieger/go/filesafe` `v1.3.0-dev.16`, whose checks never refuse a directory for who else can reach it. `creds.OpenFileStore`, `creds.OpenFileStoreReadOnly`, `creds.OpenFileFloor` and `creds.ResetFileStore` open a credential directory that its group, other users or an access-control entry can reach, where they answered `creds.ErrDirNotPrivate`, and the reads and writes of an open store go on when the directory is widened later. `creds.ErrDirNotPrivate` now means a directory, or on Linux its lock file, that another user owns. Each open of such a directory logs one warning, `forgeapi credential directory reachable by others`, with a `reach` attribute such as `reachable by group bits` or `reachable by the owning group`, or `unproven` where it cannot be shown, followed by `; observed` and the classes seen where there are any, and no path: a writer through `creds.WithLogger`'s logger, and a reader, a floor and `creds.ResetFileStore` through `slog.Default()`. A reader that starts before the directory exists warns at the first `Snapshot` that finds it. The writer's warning names no family. Each warning is logged as the directory is opened, so an open that then fails, on a held lock file, a file that does not decode or a write not proved durable, has logged it too. On every platform but Linux and Windows the reach is unproven, so every open of a credential directory there warns; Windows still refuses the open. On Linux the reach can be unproven too, for example where the directory's access-control list cannot be read. On Linux a lock file others can read no longer refuses the writer's open, and it adds no warning of its own: it matters only where others can search the directory, which the directory's warning reports.

### Edits, in order

1. Where you relied on `creds.ErrDirNotPrivate` to stop a store over a directory others can reach, alert on the warning instead, or check the directory's mode and access-control entries yourself before the open: keeping it closed to others is the operator's call.
2. In a test or an alert that expected `creds.ErrDirNotPrivate` for a directory at a mode such as 0750 or 0755, expect the open to succeed and the warning; for a lock file at 0644, expect the open to succeed.

## A status line net/http cannot parse reads transport failure

forgeapi now takes `github.com/cplieger/go/httpclient/v2` `v2.0.0-dev.21`, whose reduced errors no longer name a malformed status line.

### Edits, in order

1. For an answer whose status line net/http cannot parse, expect `transport failure` where the reason read `malformed HTTP response`: `cannot reach the forge: transport failure` with `CodeUnreachable`, or `lost the answer from the forge: transport failure` with `CodeOutcomeUnknown` for a write that was sent. The `forgeapi request` log line's `error` attribute reads the same, and its `retried_on` attribute reads `transport failure` where the last attempt retried got such an answer, whatever the next attempt got. Match `Code` and `Kind`, never the text. Every other reason reads as before.

## Continuations of label-filtered lists start again

A continuation of a list filtered by at least one label now names those labels as the call resolves them, so one an earlier version stored is refused with `CodeCursorInvalid`.

### Edits, in order

1. Discard every stored continuation of a list called with at least one label in `WithLabels`, and walk that list again from its first page.

## A continuation can be up to 4,096 bytes

A `Cursor` and a `RotationCursor` can now be up to 4,096 bytes long, so GitLab's `ListDir` can page a directory of long paths. A selector, a ref and a path keep their 512-byte bound. `ValidateCursor` passes a continuation of up to 4,096 bytes of the library's alphabet without reading the position it names, which the call it resumes checks. `Page.Next` can be longer than 512 bytes. A forge position longer than a continuation can carry is still refused with `CodeAnswerMismatch` on the page that names it. The workflow-run walk under `WithSince` keeps its continuations within 512 bytes.

### Edits, in order

1. Where you store a cursor, size the field for 4,096 bytes.
2. Where a cursor rides in a URL, leave room for its 4,096 bytes beside the rest of the request target under any length limit on the way, such as a proxy's.

## A pinned Gitea family names its product by Forgejo's version route

On a connection that names the Gitea family, `Open` no longer reads the API document, `/swagger.v1.json`. Where neither a `+gitea-` mark in the version nor an `X-Forgejo-Version` or `X-Gitea-Version` header names the product, as on every Gitea and on a Forgejo built with a version of its own, it reads Forgejo's version route beside the API base instead, `/api/forgejo/v1/version` where the base ends in `/api/v1`: a release there is Forgejo, and a 404 read whole is Gitea, whoever answers it, a proxy in front of the forge included. A 404 cut short is a failed read. A base that does not end in `/api/v1` does not show where that route is, so such a connection is refused with `CodeConnectionInvalid`, where before it opened on the document's title.

### Edits, in order

1. On a connection that names `FamilyGitea`, whose instance reports a version with no `+gitea-` mark and sends no `X-Forgejo-Version` or `X-Gitea-Version` header, and whose `APIBaseURL` does not end in `/api/v1`: set `APIBaseURL` to the forge's REST root ending in `/api/v1`. Leave it empty only where `WebBaseURL`'s origin and mount serve the API too, since `Open` then derives the API base from it. The base must reach the same forge under `/api/forgejo/v1` as under `/api/v1`, since the route is read there with the connection's credential.
2. In front of a pinned Forgejo, forward `/api/forgejo/v1/version` to Forgejo in any proxy, since a 404 the proxy answers itself and that is read whole names the instance Gitea.
3. In a test fake or a proxy in front of a pinned Gitea or Forgejo, answer a path the instance does not serve with a complete 404: any answer on Forgejo's route but a release or a 404 ends `Open`, a body that decodes and carries no release with `CodeFamilyMismatch`, and a failed read, a body that does not decode included, with that failure's own code.
4. In a test that reads a pinned `gitea/giteatest` fake's `Requests` after `Open`, expect `GET /api/forgejo/v1/version` where it expected `GET /swagger.v1.json`, on a Gitea fake and on a Forgejo fake whose version carries no `+gitea-` mark and that sends no naming header.

## The read-only store takes sealed's read-only opener

This change lets git's credential helper read the store while your server holds the key file. `creds.OpenFileStoreReadOnly` takes the read-only opener of `github.com/cplieger/go/sealed/v2` `v2.0.0-dev.9` and no options. sealed's own [upgrading notes](https://github.com/cplieger/go/blob/sealed/v2.0.0-dev.9/sealed/docs/migrating.md) from `v2.0.0-dev.6` on apply to your code.

### Edits, in order

1. Open the reader's key with `sealed.OpenKeyFileReadOnly(ctx, path)` in place of `sealed.OpenKeyFile`, and pass the `*sealed.Opener` it answers as `creds.OpenFileStoreReadOnly`'s second argument, dropping the options: `creds.OpenFileStoreReadOnly(dir, key)` where you passed `creds.OpenFileStoreReadOnly(dir, creds.WithSealer(keys.Sealer()))`. Remove the `Close` of that key file, since the opener holds no file. A nil opener, or one holding no key, answers `creds.ErrNoSealer`.

## Pull requests and merges are back

`v3.0.0-dev.67` brings back pull requests and the merge on `*forgeapi.Client`, adds the writes beside them, and adds the `github/merge`, `gitlab/merge`, `github/security` and `gitlab/security` extension packages, and gives the fakes a constructor a binary can call. One test helper changes for code written against `v3.0.0-dev.66`, and nothing on a client's normal path does. Off that path, a GitLab GraphQL document that an instance's schema refuses, as an old release's or a Community Edition's can, now fails with `CodeSchemaRefused` under `KindUnsupported`, the instance's messages in its evidence, where it failed as an upstream error with no code.

The added operations, each answered on GitHub, GitLab, Gitea and Forgejo with its route and price in its godoc:

- Pull requests: `ListPRs`, `ListMyPRs`, `ReadPR`, `CreatePR`, `EditPR`, `ClosePR`, `ReopenPR`, `SetDraft`, `SubmitReview`, `RequestReview`, `UpdateBranch` and `RerunFailedChecks`, with the list options `WithMergeState`, `WithReviews` and `WithReviewRequested`, the read option `WithReviews`, and the client options `WithStatusReadsPerInterval`, `WithStatusTimePerInterval` and `WithRotationCursor`.
- The merge: `MergePR`, `MergeResult`, `MergeStatus` and `CancelAutoMerge`.
- In `github/merge`: `ReadTarget`, `ListTargets`, `ReadQueue`, `Merge`, `Status`, `CancelAutoMerge` and `Dequeue`. In `gitlab/merge`: `ReadTarget`, `ListTargets`, `ListCompleted`, `Merge` and `Status`.
- In the fakes: `NewServer` in `github/githubtest`, `gitlab/gitlabtest` and `gitea/giteatest`, `githubtest.NewTLSServer`, and `Fake.Close` on each.
- In `github/security`: `ListFindings`, `ListInstances`, `ListLocations`, `ConfirmFinding`, `SetState`, `Assign`, `SetValidity` and `ClearValidity`. In `gitlab/security`: `ListFindings` over `ProjectScope`, `GroupScope` or `InstanceScope`, `ConfirmFinding` and `SetState`.

### Edits, in order

1. Pass `githubtest.Fake.Answer` a header as its third argument, `nil` for the answer `v3.0.0-dev.66` gave, as `gitlabtest` and `giteatest` already take one. A header it names replaces the fake's own of that name.

### Pull request and merge calls, for code from before the rebuild

A consumer still on `v3.0.0-dev.16` that waited for pull requests and the merge does the edits of every section from `v3.0.0-dev.17` on, then these. Each operation is now a method on the `*forgeapi.Client` that `Open` answers, in place of the family client's method or the `PullRequests` and `Merges` interfaces.

1. Call `ListPRs`, `ListMyPRs`, `ReadPR`, `CreatePR`, `ClosePR`, `ReopenPR` and `RerunFailedChecks` with their `v3.0.0-dev.16` arguments. `ListPRs` lists open pull requests unless `WithState` names another state, and `ListMyPRs` refuses `WithState` with `CodeRequestInvalid`, where `v3.0.0-dev.16` answered `CodeListStateInvalid`.
2. Render a pull request's number yourself: `PRRef` no longer carries `Sigil`, so write `!` before a GitLab merge request's number and `#` before the others.
3. Read a pull request's place on a merge queue from `github/merge.ReadTarget`'s `Target.Entry`, where `v3.0.0-dev.16` read `ActionState.QueueState` and `QueuePosition`, which are gone. GitLab's merge train place is `gitlab/merge.ReadTarget`'s. Count `ActionState.ChecksCancelled` and `ChecksSkipped`, where `v3.0.0-dev.16` counted both as neutral.
4. Fill `MergeRequest.RepoForgeID`, `HeadSHA` and `BaseRef` from the row the person confirmed. `MergePR` refuses a merge missing any of them with `CodeRequestInvalid` before any request, and compares each with its own read before any write.
5. Read `MergeOutcome.State` by its new members: `MergeMerged` for `MergeOutcomeMerged`, `MergeAccepted` for `MergeOutcomeAccepted` and `MergeOutcomeInFlight`, whose `Ticket` `MergeResult` reads, `MergeArmed` for an armed auto-merge and `MergeRouted` for a pull request seen on a queue or train, both of which `MergeOutcomeEnqueued` covered, and `MergeRefused` for `MergeOutcomeRefused`. Read the refusal from `MergeOutcome.Refusal`, an `*Error`, where `v3.0.0-dev.16` read `MergeOutcome.Code`.
6. Merge a pull request a merge queue, train or stack decides through the extension the refusal names, `github/merge.Merge` or `gitlab/merge.Merge`: `MergePR` refuses it before any write with `CodeQueueRequired` or `CodeStackRequired`, where `v3.0.0-dev.16` enqueued it.
7. Set `MergeRequest.ArmLatestHead` on an auto-merge where `FieldArmPinsHead` is not yes, GitHub, Gitea and Forgejo among them: `MergePR` refuses an `AutoMerge` without it with `CodeRequestInvalid`, since that forge merges whatever head passes its checks later.
8. Pass `MergeStatus` the repository's forge id as its fourth argument, and read `MergeStatus.State`, a `PRState`, where `v3.0.0-dev.16` read `MergeStatus.Merged`; the queue state is `github/merge.Status`'s.
9. Pass `CancelAutoMerge` a fourth argument, the `CancelRequest` with the repository id, head and target branch the person confirmed.

## Every stored credential has to be connected again

`v3.0.0-dev.59` binds each sealed value of a stored credential to the store's id, the key the record is stored under and its `Binding`, so a value copied into another record, into a record created again at the same key, or into another store's file, a store started again with `ResetFileStore` included, no longer opens. The API is unchanged.

### Edits, in order

1. Reconnect each stored credential. A value stored before this tag no longer opens: its record loads with `Entry.Unopenable` true, and its `StoredSource` answers `CodeReconnectRequired` before any request, as for a value sealed under no key the store holds. `Remove` the record, or `Replace` it with a `Binding` of 0, and save it again.
2. Rotate the key only once every stored credential is reconnected. Until then sealed's `rotate-key` with `creds.ResealHook` in its hooks stops with `ErrUnopenable`, naming each record not yet reconnected by its family and binding.

## A host with letters outside ASCII is refused

`v3.0.0-dev.53` refuses a host outside ASCII wherever forgeapi reads one from a remote or a credential record, and compares logins and protocol words by ASCII case alone. Go's Unicode case folding reads some non-ASCII letters as ASCII ones, such as U+0130 as `i` and U+212A as `k`, so a homograph of a forge host previously matched that forge. The API is unchanged.

### Edits, in order

1. Expect `ParseRemote` to answer false for a remote whose host is not ASCII, in the URL and the scp form, where `v3.0.0-dev.52` answered it with the host lowercased. Name an internationalized host by its punycode form, such as `xn--bcher-kva.example`.
2. In a `gitcred` credential directory, save a record whose web base names an internationalized host under its punycode form. A record whose web base host is not ASCII now answers no remote.
3. Expect `github/actions` `QueuedRun.ReferencedOwners` to keep a non-ASCII byte of an owner as GitHub sent it, with only ASCII letters lowercased.

## Issues, runs and releases are back, and `Repository.Private` is gone

`v3.0.0-dev.51` brings back issues, labels, commit statuses, runs, releases and tags on `*forgeapi.Client`, adds the writes beside them, and adds the `gitlab/ci` and `gitea/actions` extension packages, the `run` writes of `github/actions`, and the fakes `gitlab/gitlabtest` and `gitea/giteatest`. Pull requests and the merge arrive in a later dev tag. Four changes reach code written against `v3.0.0-dev.50`.

The added operations, each answered on GitHub, GitLab, Gitea and Forgejo with its route and price in its godoc:

- Issues: `ListIssues`, `ListMyIssues`, `ReadIssue`, `CreateIssue`, `EditIssue`, `CloseIssue`, `ReopenIssue`, `LockIssue`, `UnlockIssue` and `AddComment`, with the list options `WithState` and `WithLabels`.
- Labels: `ListLabels`, `AddLabels`, `RemoveLabels`, `CreateLabel`, `EditLabel` and `DeleteLabel`.
- Checks and runs: `CommitStatus`, `SetCommitStatus`, `ListRuns`, `ReadRun`, `RerunFailedRun` and `CancelRun`, with the list option `WithSince`.
- Releases and tags: `ListReleases`, `LatestRelease`, `ReleaseByTag`, `CreateRelease`, `EditRelease`, `DeleteRelease`, `AddReleaseAsset`, `DeleteReleaseAsset`, `ListTags`, `CreateTag` and `DeleteTag`, with the list option `WithTagPrefix`.
- Repositories: `EditRepo`, `ArchiveRepo` and `UnarchiveRepo`.
- In `github/actions`: `RerunRun`, `ApproveRun`, `PendingDeployments` and `ReviewDeployments`. In `gitlab/ci`: `PlayManualJobs`. In `gitea/actions`: `RerunRun` and `ApproveRun`, which answers `SupportNo` on Forgejo before any request.

### Edits, in order

1. Replace `Repository.Private` with `Repository.Visibility`: `VisibilityPrivate`, `VisibilityPublic` or the new `VisibilityInternal`. A GitHub Enterprise internal repository and a GitLab internal project now read `VisibilityInternal` where `Private` was true, and on Gitea and Forgejo a public repository under a private owner reads `VisibilityInternal` where `Private` was false. `WithVisibility(VisibilityPrivate)` no longer lists internal repositories; pass `WithVisibility(VisibilityInternal)` for them.
2. Expect a cancelled run or check to read `CheckCancelled` and a skipped one `CheckSkipped` in `Run.Conclusion` and `github/actions`' job conclusions, where `v3.0.0-dev.50` read both as `CheckNeutral`. Add the two members, and `CheckPending`, to any exhaustive switch over `CheckState`.
3. Expect `ListRepos(WithOwner(user))` on a GitLab user whose first page of projects is empty, under `WithVisibility` only where the user has no project at any level, to carry `Page.Partial` with `PartialProfileHidden`, since GitLab answers a private profile the same way, and `ListAll` over it to answer `CodeListIncomplete`, where `v3.0.0-dev.50` answered an empty complete page.
4. Expect `CapCanPush` of an archived GitHub, Gitea or Forgejo repository to answer no, as GitLab's already did, and a GitHub write to an archived repository, such as a `github/actions` variable write, to be refused with `CodeRepoArchived` where it was a forbidden with no code.

### Issue, label, check, run and release calls, for code from before the rebuild

A consumer still on `v3.0.0-dev.16` that waited for the work-item operations does the edits of every section from `v3.0.0-dev.17` on, then these. Each operation is now a method on the `*forgeapi.Client` that `Open` answers, in place of the family client's method or the `Issues`, `Labels`, `Checks` and `Releases` interfaces.

1. Call `ListIssues`, `ListMyIssues`, `ReadIssue`, `CreateIssue` and `ReopenIssue` with their `v3.0.0-dev.16` arguments. `ListIssues` refuses `ListStateMerged` with `CodeListStateInvalid`, and `ListMyIssues` refuses `WithState` with `CodeRequestInvalid`, since it lists open issues alone.
2. Pass `CloseIssue` a fourth argument, `forgeapi.IssueClose{}` for the close `v3.0.0-dev.16` sent, or with `Reason` set to the close reason GitHub records; another forge refuses a reason with `CodeRequestInvalid` before any request.
3. Call `ListLabels`, `AddLabels` and `RemoveLabels` with their `v3.0.0-dev.16` arguments.
4. Call `CommitStatus` with its `v3.0.0-dev.16` arguments, and read `CommitChecks.Moved` where it read `CommitChecks.Successor`.
5. Call `ListRuns` and `RerunFailedRun` with their `v3.0.0-dev.16` arguments, `WithSince` included. Read a run's state from `Run.State`, now a `RunState` (queued, in progress, waiting or completed), and its result from `Run.Conclusion`, the `CheckState` that `v3.0.0-dev.16` held in `Run.State`.
6. Store a `CheckState` by its `String` spelling: `CheckNeutral` is now 3 and `CheckPending` 4, where `v3.0.0-dev.16` numbered them the other way.
7. Call `ListReleases` and `CreateRelease` with their `v3.0.0-dev.16` arguments. On GitLab, a `NewRelease` with `Draft` or `Prerelease` set is refused with `CodeRequestInvalid` before any request, where `v3.0.0-dev.16` dropped both and created a published release.

## GitHub test fakes no longer share an account or its holds

`v3.0.0-dev.49` makes every `github/githubtest` fake an instance of its own, so two fakes in one process share no account and no hold. The API is unchanged.

### Edits, in order

1. In a test that uses `github/githubtest`, expect a hold from one fake to hold only that fake's clients and credential sources. In `v3.0.0-dev.48` it also held the clients of every other github.com fake in the process on the same account.
2. To make two clients share an account, build both from one fake. Use `Fake.Client`, or use the connection and every option that `Fake.Connection` returns, since one of those options gives the fake its identity.
3. In an `AttemptHook` on a fake's client, compare `Attempt.Instance` and `Quota.Instance` with each other, not with a fixed string. They are now the fake's web base followed by a path of its own, such as `/fake3`.

## A pause the forge asks for holds back the whole account

`v3.0.0-dev.45` sends no request while a hold an earlier answer stated stands on the account the request spends. The API is unchanged.

Every client of one account on one instance shares that account's holds. A client whose source names its account before any token is held from its first attempt, before `AttemptHook.Before` runs. Its first `Before` carries that account as `Quota`, with no `Joined`. Such a source is a `creds` App source whose installation is known at `Open`, or a `creds` App JWT source whose key names its App by its numeric App ID.

Any other client learns its account from its first token, or from `Whoami` for a user account. Its attempts now meet that account's holds right before the send.

A held attempt that already ran `Before` gets its one `After` with `DispatchUnsent` and `ResultUnsent`. A `creds` App source's own lookups and mints meet its App's holds where its key names the App by its numeric App ID. A key that names the App by its client ID gives the source no App account, so its lookups and mints meet no other source's hold. `AppSource.Revoke` under a hold on its installation sends nothing and answers `CodeReserveHeld` with `Error.Source` set. A revoke that sent nothing keeps the cached token for a retry, unless a 401 dropped it meanwhile.

### Edits, in order

1. Expect `CodeReserveHeld`, with `KindDeferred`, `Status` 0 and the held pool's figures, from an attempt on an account under a hold, with nothing sent, where `v3.0.0-dev.44` sent it.

## A public repository outside the installation is not found

`v3.0.0-dev.41` makes `apps.ReadInstallationRepo` tell a public repository the installation holds from one it does not. The API is unchanged.

### Edits, in order

1. Expect `apps.ReadInstallationRepo` to answer `KindNotFound` with `CodeGone` for a public repository the installation does not hold, where `v3.0.0-dev.40` answered the repository. GitHub serves a public repository to any token, so the read now also sends `GET /repos/{owner}/{repo}/installation` under the App's JWT for a public repository, and reads a 404 or another installation's id there as the repository gone. The read costs 1 to 3 requests, where it cost 1 to 2. A private repository is read as before.

## GitHub Actions and Apps have packages of their own

`v3.0.0-dev.38` adds GitHub's Actions and Apps extension packages, `github/actions` and `github/apps`, and the run types they answer. A consumer of `v3.0.0-dev.37` makes no edit: the root package, `creds`, `gitcred`, `github/owners` and `github/githubtest` only gain names, and every operation they already had answers as before, except the two changes below.

The added names:

- In `forgeapi`: `Run`, `RunRef`, `RunState` (`RunUnknown`, `RunQueued`, `RunInProgress`, `RunWaiting`, `RunCompleted`), `CheckState` (`CheckUnknown`, `CheckPassing`, `CheckFailing`, `CheckNeutral`), `WaitReason` (`WaitUnknown`, `WaitApproval`, `WaitForkApproval`), `RunTrigger` (`TriggerUnknown`, `TriggerPush`, `TriggerPullRequest`, `TriggerSchedule`, `TriggerManual`, `TriggerOther`, `TriggerMergeQueue`), the list option `WithRunState`, and the codes `CodeGone` and `CodeScopeNotVisible`, which `Codes()` now lists. Every list of the base package refuses `WithRunState` with `CodeRequestInvalid` before any request: only a list of runs takes it.
- In `github/githubtest`: `NewTLS`, `Fake.Connection`, `Fake.Actions`, `Fake.Apps`, `EnvScope` and the record types the two fakes hold. A fake's existing routes answer as before.
- The packages `github/actions` and `github/apps`, whose functions [Extensions](extensions.md) lists.

Two changes reach existing code without an edit. The first is on the wire: the connection `creds` opens with no credential for its OAuth exchanges with the forge, the device sign-in's start and poll, a stored source's refresh and `RevokeRecord`'s revocation of a GitLab device sign-in, now keeps no idle HTTP/1 connection and speaks HTTP/1.1 alone where Go's HTTP/2 debug log may be on (`GODEBUG=http2debug=1` or `2`), as a connection holding a credential already did. Its answers are unchanged.

The second is in the facts a source reports: a `creds` App source whose grant names no repository now reports `SourceFacts.WholeGrant` on every acquisition, where `v3.0.0-dev.37` reported it only when GitHub answered `repository_selection` "all". An installation set to selected repositories, and a GitHub Enterprise Server answer that names no selection, now report the whole grant too, since the token reaches every repository the installation does. A consumer that reads `Acquisition.Facts()` itself sees the new value. A grant that names `Repositories` or `RepositoryIDs` still reports no whole grant.

## A credential source's held call repeats the refusal's status

`v3.0.0-dev.36` answers each call inside a credential source's hold of a refusal with that refusal's status and figures, where `v3.0.0-dev.31` to `v3.0.0-dev.35` answered `Status` 0 and no figures. The API is unchanged.

### Edits, in order

1. Expect a `creds` source's held repeat to carry the refusal's `Error.Status` and its figures in `Error.Pool`, `Error.Remaining`, `Error.Reset` and `Error.Secondary`, where it answered 0. An App source's call after a refused mint answers that mint's status again, such as its 422. A call after a reinstall ended the source answers `CodeCredentialChanged` with the lookup's status again. A `Poll` after a poll's answer ended the grant answers that status again. `Error.RetryAfter` stays the time the hold has left, zero once a reinstall ended the source. Pace requests from `Client.BudgetState`, not from a repeated error's figures.

## An error of a credential source keeps the forge's status

`v3.0.0-dev.31` gives a credential source's failure the status of the forge's answer to the source's own request, where `v3.0.0-dev.17` to `v3.0.0-dev.30` answered `Status` 0 for every source's failure. The API is unchanged.

### Edits, in order

1. Read `Error.Status` on a GitHub App source's mint refusal as GitHub's answer, 401, 403, 404 or 422, as `v3.0.0-dev.16` answered it. `Error.Source` is true there: the operation was not sent, because the source failed first. A check of your own that maps a mint's 403 or 422 to a cause can be reached again.
2. Expect the same of every other `creds` exchange with the forge. A stored source's OAuth refresh, the device grant's start and poll, `RevokeRecord`, and an App source's installation lookup and token revoke carry the status the forge answered. A refused refresh answers 400, for example, and so does GitLab's denial of a device grant. Each such error, the mint refusal of step 1 included, carries that answer's figures in `Error.Pool`, `Error.Remaining`, `Error.Reset` and `Error.Secondary`. `CodeCredentialChanged` carries the status of the lookup that named another installation. `Status` stays 0 where no answer came: a network failure, a refusal that sent no request, a held throttle, and a later call answering a refusal the source already gave. An App source's call after a mint refusal is one, and so is a `Poll` after the grant ended.
3. Expect a `*forgeapi.Error` your own source answers to keep its `Status` where it is an HTTP status, 100 to 599.
4. Read `Error.Source` as "the credential source answered this failure and the operation was not sent". Read `Error.Status` as the real HTTP status of the answer the failure reports, a source's own request to the forge included. `Source` no longer implies `Status` 0: tell a source's failure from the forge's answer to your operation by `Source`, never by a zero `Status`.

## The packages for credentials are back

`v3.0.0-dev.29` brings back the `creds` and `gitcred` packages, rebuilt: a credential store whose secrets are sealed at rest under your app's own key, with one writer and read-only readers, the stored source that refreshes under a claim, the OAuth device sign-in, GitHub App installation tokens and JWTs, and the git credential helper over the read-only store. [Credentials](credentials.md) covers them.

For a consumer of `v3.0.0-dev.17` to `v3.0.0-dev.28`, the root package only gains names, and a source of your own is held to the same first-token rule as before: `Acquirer`, `Acquisition`, `SourceFacts`, `Destination.Digest`, `CredKindAppJWT`, the codes `CodeAppGrantInvalid`, `CodeAppKeyInvalid`, `CodeCredentialChanged`, `CodeGrantConsumed`, `CodeGrantDenied`, `CodeGrantExpired`, `CodeGrantUnsupported` and `CodeStoreFailed`, and the `Counters` fields `NonDurableCredentialWrite`, `RefreshOutcome`, `HelperDecline` and `HelperErase`. It makes no edit. A GitHub web base on a GHE.com origin, `https://<subdomain>.ghe.com` with no port or path and no `APIBaseURL`, now derives `https://api.<subdomain>.ghe.com`, where earlier dev tags derived `<web base>/api/v3`, which GHE.com does not serve. A write whose call ends while its answer is read, at a status that may follow an executed write, now answers `CodeOutcomeUnknown`, not retryable, with the context's error under `errors.Is`, where it answered the bare context error; compare the context error with `errors.Is`, never `==`.

A consumer still on `v3.0.0-dev.13` for its credentials takes every section from [The API is built anew](#the-api-is-built-anew) (`v3.0.0-dev.17`) up, then the steps below.

### Starting empty

1. Stop the old release before starting this one, and never run both on one directory: the old store took no file lock, so the new one cannot see it.
2. Expect the new store to start empty. It reads and writes only `credentials.sealed.json` and, on Linux, `credentials.sealed.lock`, never opens `credentials.json`, and no option reads, converts, moves or deletes the old file, so every stored connection is checked and saved again by the person. Pass `creds.WithOldRecordDir(dir)` with the directory the old release used, and read `(*FileStore).OldRecordFile()` to tell the person the old file is still on disk.
3. Tell the person, in your release note, to reconnect each forge connection, where the old file is, and to revoke the old tokens at the forge first and then remove the file once the new connections work: removing the file ends no token. Where your note has the person delete the old store's whole directory, open the new store in a new directory.

### The store

1. Open the writer with `creds.OpenFileStore(dir, creds.WithSealer(sealer), opts...)`, where `sealer` is your app's `*sealed.Sealer` from `github.com/cplieger/go/sealed/v2`, such as its key file's. Its options are `creds.Option`s (`WithSealer`, `WithLogger`, `WithCounters`, `WithFloor`, `WithOldRecordDir`), never `forgeapi.Option`s. Without a sealer the open answers `creds.ErrNoSealer`.
2. Handle the open's errors: `creds.ErrWriterHeld` (on Linux, another writer holds the directory), `creds.ErrDirNotPrivate`, `creds.ErrFileInvalid`, `creds.ErrStorageFailed` and `creds.ErrNoSealer`; with a floor also `creds.ErrRolledBack`, `creds.ErrNotDurable` and `creds.ErrFloorFailed`. Replace a check of `creds.ErrDirNotSynced` with `creds.ErrStorageFailed`, after which opening again is safe. No error's text names a path.
3. Keep the directory for the store alone: nothing else of your user writes, creates, removes or lists entries in it, and on a network share one designated host runs the writer.
4. Replace `Store.Load(key) (Record, bool, error)` with `Load(key) (Entry, error)`, reading `Entry.Present` and `Entry.Record`, and `Entry.Unopenable` for a record whose secret opens under no key your sealer holds.
5. Replace `Store.Save(key, rec)` with `Create(key, entry.AbsentAt, rec)` for a key the entry shows absent, or `Replace(key, prev, next)` over the record you loaded, and `Store.Delete(key)` with `Remove(key, prev)`. Each answers whether its condition held; on false nothing was written, so load again and decide again.
6. Set `Record.Destination` from `creds.DigestDestination(conn, opts...)`, `Record.GrantDigest` from `creds.DigestGrant` for an App connection, and `Record.Settings` from `creds.NewSettings(data)`: `Create` refuses a zero `Destination` or `Settings` with `creds.ErrRecordInvalid`. Move your connection's own configuration into `Settings`, at most 64 KiB in canonical form, so one commit saves the credential and its configuration. The store sets `Binding`, `Revision` and `SettingsRevision`.
7. Read `creds.ErrNotAcknowledged` as a write that may have landed, answered with true and the record as published; call `(*FileStore).LoadSettled` where you must know. Read `creds.ErrRefreshInFlight` from a `Replace` keeping a refreshing record's secret: call `AwaitRefresh`, load again and write over it.
8. Close the store with `(*FileStore).Close`, which `creds.Store` does not carry, so hold the `*FileStore` beside it. `Close` waits for every refresh in flight, so call it outside any lock your readers or counters take. On `creds.ErrWriterLost`, close the store and open it again.
9. Give a wrapper of your own around a `creds.Store` a `Deferred(e *creds.Events) creds.Store` answering its own view over the inner store's, or the view skips the wrapper's methods. A caller holding a lock of its own reads the store through `Deferred(&events)` and calls `events.Deliver()` once it released the lock.
10. Remove `creds.Backend` and `creds.NewStore`: this tag has no store over your own database.
11. Add `creds.UsabilityRefreshing` to a switch over `Usability`, and store a `Usability` by its `String` spelling: the members renumber, `UsabilityReconnectRequired` now 1 and `UsabilitySpent` 2.

### Sealed records and key rotation

1. Add `creds.ResealHook(dir, creds.WithSealer(sealer))` to the hooks map your `rotate-key` command passes in `sealed.RotateInput`, and `(*FileStore).PendingCount` to what your retire verb checks through `sealed.RetireInput`. A record whose value is unopenable is reconnected: `Remove` it, or `Replace` it with a `Binding` of 0.

### The stored source

1. Replace `creds.NewStoredSource(store, key, conn, opts...)` with `creds.NewStoredSource(conn, store, key, binding, opts...)`, `binding` being the committed record's `Binding`. Set `conn.Family` to the record's family, `FamilyGitHub`, `FamilyGitLab` or `FamilyGitea`: the source refuses a `conn` with no family with `CodeConnectionInvalid`, where the old source accepted one. Expect `CodeReconnectRequired` from a source whose record's `Binding`, destination, `WebBaseURL` or `Family` is not its own, so a connection whose API base, CA, client certificate, proxy or options changed is saved again before its source hands out a token.
2. Hand a client the `*creds.StoredSource` itself, or `src.Committed()` for a client that must never refresh on its own, never a type of your own that holds the source in a field: the client passes a refreshed token only from a source that vouches its identity, and ends one that does not at its first refresh with `CodeReconnectRequired`. A refresh keeps the client's account, so no `Whoami` follows it.

### The device sign-in

1. Replace reads of the `DeviceGrant` fields `UserCode`, `VerificationURI`, `Expires` and `Interval` with the methods of those names, and show `VerificationURIComplete()` where it is not empty (GitLab). Remove your own check of the verification page: `StartDeviceGrant` refuses one off the family's own page under the web base with `CodeGrantUnsupported`, and a web base that is not `https` with `CodePlaintextRefused`.
2. Expect `Poll` to answer `CodeGrantConsumed` after the call that answered the record, and `CodeGrantDenied` after `Close`. The record it answers has a zero `Binding` and its `Destination` set: store it with `Create`. Read `Record.IssuerCreated` for the issuer's own minting instant where it states one.
3. End a GitLab device sign-in at GitLab with `creds.RevokeRecord(ctx, conn, rec, opts...)` before you remove its record. A GitHub one is revoked by the person in GitHub's settings.

### GitHub App sources

1. Keep `creds.ParseAppKeyPEM`, `creds.NewAppKey`, the `Installation` selectors, `creds.AppGrant`, `creds.AppSourceConfig` and `creds.NewAppSource(conn, key, cfg, opts...)` as they are, and set `Family: forgeapi.FamilyGitHub` on `conn`, which an App source now requires. Expect `CodeConnectionInvalid` for a `conn` that pins another family or none, or that sets `Credential` or `Anonymous`, and `CodePlaintextRefused` for a plaintext base.
2. Reveal the JWT where a string is needed: `(*AppKey).JWT(ctx)` now answers a `masked.Secret`, so a function taking `func(context.Context) (string, error)` gets `func(ctx context.Context) (string, error) { j, err := key.JWT(ctx); return j.Reveal(), err }`.
3. Expect a mint that may have reached GitHub, a 5xx or a lost answer, to be sent once per call and answer `KindTransient` with `Retryable` true, where the old source sent it again inside the call; retry on your next run. A mint that left nothing, such as a refused dial, is still sent again inside the call.
4. Build a new source where `Token`, `Resolve` or `Mint` answers `CodeCredentialChanged`: a source that looks its installation up keeps that id for its life, and after a 404 ends on another id, a reinstall, where the old source followed the new id. An `InstallationByID` source never answers it.
5. Read a refusal's `Error.Message` as the library's words: the source no longer carries GitHub's message, and an `OnlyInstallation` refusal names the count of installations, not the accounts.

### The git credential helper

1. Replace `gitcred.New(store)` and `gitcred.NewFor(store, keys)` with `gitcred.New(reader, opts...)` over `creds.OpenFileStoreReadOnly(dir, key)`, where `key` is the `*sealed.Opener` that `sealed.OpenKeyFileReadOnly(ctx, path)` answers for the writer's key file. Remove a check that the directory exists, since a missing one reads as no record, and the list of keys you passed `NewFor`: every record the store holds is served.
2. Expect the helper to write `quit=1` when it declines a remote a record owns, so git asks no later helper for it, and for every remote while it cannot read the store, and `Counters.HelperDecline` to count the reasons `unowned_origin`, `input_invalid`, `path_required`, `ambiguous_owner`, `expired`, `refreshing`, `reconnect_required`, `spent`, `no_account` and `store_unreadable`.
3. Set `credential.useHttpPath` for an origin where a connection is saved under a path, such as `https://host/gitlab`: the helper declines that origin's remotes without a path as `path_required`.

## Family detection ends when a request cannot be sent

`v3.0.0-dev.28` ends `Open`'s family detection at a failure no family's read could pass. The API is unchanged.

### Edits, in order

1. Expect `Open` with no `Family` to stop after one family's read when that read failed before any of the request reached the instance, where v3.0.0-dev.27 and earlier asked every family and answered `CodeFamilyUndetected`. `Open` now answers the failure's own code, retryable where that code is:
   - `CodeUnreachable` for a failed lookup, a dial that failed, such as one refused, unroutable or timed out, or a proxy that could not be looked up, reached or answered in time, or that could not reach the forge;
   - `CodeTLSRefused` for a TLS verdict, such as an instance answering plain HTTP on its HTTPS port or one that requires a client certificate the connection lacks;
   - `CodePrivateAddressRefused` or `CodeRedirectPortRefused` for an address the connection's policy refused.

   Where the connection's operation deadline ended the read before any of its request was written, as on a host that takes the connection and never completes the TLS handshake, `Open` answers the context sentinel `context.DeadlineExceeded` after one family's read, not a code.

   Code that read `CodeFamilyUndetected` as "the address is wrong" for an instance that was down now sees the instance's own failure. An instance that answers with no family's signature still ends in `CodeFamilyUndetected` after every family's read, and so does a connection the instance closed after the request went out.

## Some failures of a proxy's tunnel are tried again

`v3.0.0-dev.26` tells a proxy that failed on its side apart from one that refused. A proxy's 5xx answer to the tunnel request, or a SOCKS5 general failure, network or host unreachable, connection refused or TTL expired reply, is now retried. The API is unchanged.

### Edits, in order

1. Expect `CodeUnreachable`, `KindTransient` and `Retryable` true, reading `cannot reach the forge: the proxy could not reach the forge`, for a proxy's 5xx answer to the tunnel request (a 502 or 503 for a forge it cannot reach among them) and for a SOCKS5 reply of general failure, network unreachable, host unreachable, connection refused or TTL expired (replies 1, 3, 4, 5 and 6), where v3.0.0-dev.24 and v3.0.0-dev.25 answered `CodeProxyRefused`, not retried, reading `the proxy refused the tunnel`. Code that branches on `CodeProxyRefused` to tell the operator to fix the proxy setting no longer sees these: their remedy is the proxy's own health or its route to the forge. On `Open` with no `Family`, each family is asked in turn, as for a forge that cannot be reached, so the proxy is asked once per family and allowed attempt and `Open` answers `CodeFamilyUndetected`, `Retryable` true, with the same message; v3.0.0-dev.28's section changes that. Every other answer outside 2xx and 407, such as a 403 or a 302, and every other SOCKS5 failure reply keep answering `CodeProxyRefused`.
2. Expect a `Proxy` refused at `Open` for its form (a path, query or fragment, a port outside 1 to 65535, or a host that is neither an address without a zone nor an ASCII DNS name whose last label is not a number) to keep answering `CodeConnectionInvalid`, now reading `proxy URL is not scheme://host[:port] with a port from 1 to 65535 and a host that is an address without a zone or an ASCII DNS name whose last label is not a number` for every such form. The check is now the one the proxy dial runs, so `Open` refuses a URL for its form exactly where a dial would.

## A proxy at home needs no option, and its refusal has a code

`v3.0.0-dev.24` treats a proxy as the operator's own setting and gives a proxy's refusal its own code. A proxy on a private literal or a single-label name now opens without `WithPrivateAddresses`, which governs the forge's addresses alone. A proxy's refusal, such as a refused proxy password, now answers `CodeProxyRefused` and is sent once. The API adds that code and is otherwise unchanged.

### Edits, in order

1. Drop `forgeapi.WithPrivateAddresses(true)` from a connection that passed it only for a `Proxy` on a private-range address or a single-label name, such as `http://10.0.0.5:3128` or `http://squid:3128`: such a proxy now opens without it, where v3.0.0-dev.23 refused it with `CodePrivateAddressRefused`, and the option would also let the forge resolve to a private address. A forge whose name resolves to a private-range address is still refused without the option, through a proxy or not, and the proxy URL keeps its form check.
2. Expect `CodeProxyRefused`, `KindUpstream` and `Retryable` false, sent once, for a proxy's refusal or a refused proxy setting, where v3.0.0-dev.23 answered `CodeUnreachable` and retried it, so a wrong proxy password was sent once per allowed attempt, and `Open` on a connection with no `Family` answered `CodeFamilyUndetected` after asking every family, so it was sent once per family and allowed attempt. Its message is exactly one of `the proxy asked for credentials or refused the ones sent` (an `http` or `https` proxy's 407, a SOCKS5 login refused or no method accepted), `the proxy refused the tunnel` (any other answer but 2xx, or a SOCKS5 refusal; from the tag after v3.0.0-dev.25 neither a 5xx nor a SOCKS5 reply 1, 3, 4, 5 or 6, see that section), `the proxy's answer to the tunnel request was malformed`, `the proxy's TLS handshake failed` (an `https` proxy whose certificate does not verify, which v3.0.0-dev.23 answered `CodeTLSRefused`), or a refused proxy setting's `the proxy URL could not be built`, `the proxy URL is malformed`, `the proxy URL's scheme is refused` or `a host the proxy is asked for by name is refused`, none naming the proxy's URL, host or login. v3.0.0-dev.23 read `cannot reach the forge: the proxy refused the connection's proxy credentials` for a refused login and `cannot reach the forge: transport failure` for a refused proxy setting. Branch on `CodeProxyRefused` where your code handles `CodeUnreachable`, `CodeTLSRefused` or `CodeFamilyUndetected` from a proxied connection: its remedy is the proxy setting or the proxy, not the forge. A log or alert rule keyed on the old words keys on `Code` and `Kind` instead.
3. Expect a proxy that cannot be reached, answers too late or hangs up to keep answering `CodeUnreachable`, retryable, reading `cannot reach the forge: <reason>`, where `<reason>` is now exactly one of `the proxy's host name did not resolve`, `nothing accepted the connection at the proxy`, `the proxy did not answer in time` or `the proxy closed the connection`.

## A forge behind a proxy gets the same address check

`v3.0.0-dev.22` holds a proxied connection to the same address check as a direct one: the library resolves the forge's name itself, checks every address under the connection's address policy, then asks the proxy for a tunnel to a checked address, so a proxy no longer reaches a private forge the connection did not opt in to. The proxy's own host keeps its form check, a private literal or a single-label name refused without `WithPrivateAddresses`, and the address that name resolves to is no longer checked. The API is unchanged.

### Edits, in order

1. Replace a `socks5h://` `Proxy` with `socks5://`: `Open` and `DestinationOf` now refuse `socks5h` with `CodeConnectionInvalid`, because that scheme has the proxy resolve the forge's name past the address check. A `socks5` proxy now receives the checked address, never the name.
2. Pass `forgeapi.WithPrivateAddresses(true)` on a proxied connection whose forge's name resolves to a private-range address: such a forge is now refused at dial with `CodePrivateAddressRefused`, before the proxy is asked for anything, where v3.0.0-dev.21 handed the name to the proxy and checked only its form.
3. Make the forge's name resolve on the host the client runs on: the library resolves it before asking the proxy, so a name only the proxy's resolver knows now fails with `CodeUnreachable`, `cannot reach the forge: the host name did not resolve`. github.com, api.github.com, gitlab.com and codeberg.org are left to the proxy to resolve.
4. Let the proxy admit the forge by address: an `http` or `https` proxy now receives `CONNECT <address>:<port>` with the checked address, and a `socks5` proxy a request carrying that address, for every instance but github.com, api.github.com, gitlab.com and codeberg.org, whose tunnel still names the host. Plain `http` requests now travel through such a tunnel too, where v3.0.0-dev.21 forwarded them to an `http` or `https` proxy as proxy requests, so that proxy must allow `CONNECT` to every port the connection uses, such as 80 or the port in `WebBaseURL`.
5. Remove a path, query or fragment from a `Proxy` URL (a lone `/` path is kept), keep its port from 1 to 65535, write its host in its ASCII form (punycode for an internationalized name) whatever its scheme, and make that host an IP address with no zone or a DNS name whose labels are 1 to 63 letters, digits, `-` or `_`, with no hyphen at either end and a last label that is not a number (such as `127.1` or `0x7f000001`): `Open` and `DestinationOf` now refuse each with `CodeConnectionInvalid`, where v3.0.0-dev.21 refused a non-ASCII host on an `https` proxy alone and, with `WithPrivateAddresses(true)`, opened a connection whose every dial failed on such a host.
6. Expect `DestinationOf` to refuse every `Proxy`, `ProxyUsername` and `ProxyPassword` statement `Open` refuses, with the same code, where v3.0.0-dev.21 answered a destination for it.
7. Expect a proxy's own failure to answer `CodeUnreachable` reading `cannot reach the forge: <reason>`, where `<reason>` is exactly one of `the proxy's host name did not resolve`, `nothing accepted the connection at the proxy`, `the proxy's TLS handshake failed`, `the proxy did not answer in time`, `the proxy refused the connection's proxy credentials`, `the proxy refused the tunnel`, `the proxy closed the connection` or `the proxy's answer to the tunnel request was malformed`, where v3.0.0-dev.21 read `transport failure` for a refused tunnel. An `https` proxy whose certificate does not verify answers `CodeTLSRefused` reading `the proxy's TLS handshake failed`. A log or alert rule keyed on the old words keys on `Code` and `Kind` instead.

## Errors, logs and hooks carry no free text of the forge

`v3.0.0-dev.21` stops a failure, a log line and a hook argument from carrying text the forge sent, which can name the request it refused, such as a private repository's path: `Error.Message`, `Error.Needs`, the pool names and the `forgeapi request` log line carry this library's words or a value of a fixed shape instead. It also answers a body the decode refuses ahead of its status, and keeps an attempt hook's error for `errors.Is` alone. The API is unchanged.

### Edits, in order

1. Expect `Error.Message` of a refusal the forge answered to be this library's words for its `Kind`, never the forge's `message`, `error` or `error_description` text: `the forge refused the credential` (`KindUnauthorized`), `the forge refused this operation to the credential` (`KindForbidden`), `the forge found nothing the credential can see there` (`KindNotFound`), `the forge refused to merge` (`KindNotMergeable`), `the forge refused a conflicting change` (`KindConflict`), `the forge rate-limited the request` (`KindRateLimited`), `the forge could not answer the request now` (`KindTransient`), `the forge answered that the repository moved` (`KindMoved`), `the forge does not serve this operation` (`KindUnsupported`) and `the forge refused the request` for any other kind. A GraphQL document's refusal reads `the <document> document was refused`, followed by a colon and those words where its envelope maps to a kind, or `the <document> document was rate-limited` or `the <document> document answered in part`, never the envelope's own message. Read what the forge said from `Code`, `Kind`, `Status` and `Needs`.
2. Expect `CodeScopeInsufficient` to read `the forge refused this operation to the credential; it needs <labels>`, the labels separated by commas, and `Error.Needs` to keep only a label of one of three shapes, at most 64 bytes each: a scope (`repo`, `read:org`, `read_api`), GitHub permissions (`pull_requests=write`, alternatives joined by `;`) or a GitLab granular permission, whose resource and action GitLab's permission catalog both name (`Merge Request: Read`, `On-Demand DAST Scan: Create`, `User: Disable Two Factor`). Any other text the forge named, and a label of those shapes that holds a credential the connection sent, is dropped, and the message ends before `; it needs` where no label is kept.
3. Expect `Error.Pool`, `ReadLimit`'s `Limit.Pool`, `Attempt.Pool`, the `After` hook's `Answer.Limit.Pool` and `BudgetState().Pools` to name only the product's own pools, as [SUPPORT.md](../SUPPORT.md) lists them: an answer whose `X-RateLimit-Resource` or `RateLimit-Name` names any other pool reads as naming none, its figures are not kept, and `BudgetState().Pools` no longer lists it.
4. Expect an answer at any status whose body is a JSON document (its first byte past whitespace is `{` or `[`) and that the decode refuses (text that is not Unicode, a member repeated, data after the value or a body past a decode bound) to answer `CodeValidation`, `KindUpstream` and `Retryable` false, sent once, with its real `Status`, its figures and its `RetryAfter`, ahead of its status's own mapping: v3.0.0-dev.20 answered a 502, 503 or 504 with such a body by its status, `Retryable` true. Three answers whose headers settle them keep their status's mapping, each still sent once: a retired API version (`CodeAPIVersionRetired`), a rate limit (`KindRateLimited`, counted by `Counters.RateLimited`) and a scope refusal whose answer names what the credential lacks (`CodeScopeInsufficient`). A 401 with such a body is not passed to your source's `Discard` and is not sent again. A body in any other form, such as a proxy's `404 page not found` or `503 Service Unavailable` text page, is not refused and keeps its status's mapping, `Retryable` included.
5. Match an attempt hook's error in `Error.Refusal` with `errors.Is` alone: `errors.As` no longer reaches it, and every rendering of `Error.Refusal`, `%v`, `%+v`, `%#v` and JSON included, reads `the attempt hook refused this attempt`, as a credential source's error already did. A hook whose error type you matched with `errors.As` answers a sentinel value, or wraps one, instead.
6. Expect the `forgeapi request` log line's `error` attribute for a body that did not decode to read `decoding response: <class>`, or `decoding response: <class> at byte <n>` where the decode error holds an offset, where `<class>` is one of `a member name repeated`, `data after the value`, `a string that is not Unicode text`, `malformed JSON`, `a value of the wrong JSON type`, `body length over <n>`, `element count over <n>`, `nesting depth over <n>` or `a value its type refused`, and `empty response body` for a body with no bytes. It never carries the decode error's text, which quoted the value it refused, such as a timestamp that did not parse.
7. Expect the same line's `upstream_request_id` attribute to carry the answer's `X-Request-Id` or `X-GitHub-Request-Id` only where it has a request id's shape (letters, digits, `-`, `_` and `:`, at most 64 bytes), and never GitLab's `X-Gitlab-Meta`; its `content_type` attribute to carry the media type alone where it is one of `application/json`, `application/problem+json`, `application/graphql-response+json`, `application/xml`, `application/octet-stream`, `text/html`, `text/plain` or `text/xml`, and `other` for any other; and the unmapped enumeration warning's `value` attribute and `Counters.EnvelopeError`'s type to carry the forge's value only in an enumeration member's shape (letters, digits, `_` and `-`, leading with a letter, at most 64 bytes), and `other` otherwise. A request id of that shape that holds a credential the connection sent is left out, and an enumeration value or envelope type that holds one reads `other`. A log or alert rule keyed on the forge's text in any of these keys on `Code`, `Kind` and `Status` instead.

## A failed connection names no address, and JSON has to be Unicode

`v3.0.0-dev.18` moves forgeapi's transport to `github.com/cplieger/go/httpclient/v2` and `github.com/cplieger/go/ssrf/v2`, whose errors keep the address dialled, the port and the bytes a peer sent behind accessors, so a transport failure's `Error.Message` no longer carries them, and forgeapi's own words for it no longer name the host. It also takes `jsonx` `v1.2.0-dev.3`, which refuses JSON text that is not Unicode. `Code`, `Kind`, `Retryable` and `Status` are unchanged for every failure that existed before; the API is unchanged.

### Edits, in order

1. Expect `CodeUnreachable` to read `cannot reach the forge: <reason>` in `Error.Message`, and in `Error()` after the code, where `<reason>` is exactly one of `the host name did not resolve`, `nothing accepted the connection`, `the connection was closed or reset`, `the attempt timed out`, `malformed HTTP response`, `malformed response header` or `transport failure`, in place of the network library's text and the host's name. `transport failure` covers every failure the others do not name, a proxy refusing the tunnel included. A version read past its bound reads `cannot reach the forge: the version read outlived its bound of <duration>`. A log or alert rule keyed on the old text, or on the host, a resolver's address, a dialled IP or a peer's bytes in it, keys on `Code` and `Kind` instead; the `forgeapi request` log line still names the instance in its `instance` attribute.
2. Expect `CodeTLSRefused` to read exactly one of `tls: certificate signed by unknown authority`, `tls: certificate is not valid for the host`, `tls: certificate is not valid`, `http: server gave HTTP response to HTTPS client` or `transport failure` (a malformed record, an alert the peer sent or any other handshake failure), never a certificate's names; `CodePrivateAddressRefused` at dial to read `the address dialled is outside this connection's address policy`, `CodeRedirectPortRefused` at dial `the port dialled is outside this connection's allowlist`, and any other address check refusal `the address check refused the address dialled`, none naming the host, the IP or the port.
3. Expect a body read cut short, and a write that was sent and got no answer (`CodeOutcomeUnknown`), to read `lost the answer from the forge: <reason>` with the reasons of step 1, never the socket's addresses, the `forgeapi request` log line's `error` attribute to carry the same words, its `retried_on` attribute on a retried attempt to carry the reason alone, without the `lost the answer from the forge` prefix, or the status for a retried answer, so a 200 whose body was cut short logs `retried_on=200`, and the address check's own debug line through your logger to carry no `error` attribute.
4. Expect an answer whose JSON holds invalid UTF-8 or an escaped surrogate with no partner, such as `"\ud800"`, in a string or a member name, to be refused with `CodeValidation`, `KindUpstream` and `Retryable` false, sent once, where v3.0.0-dev.17 decoded it with the bad text replaced by U+FFFD. A noncharacter such as U+FFFE is valid Unicode and still decodes.
5. If your module also requires `github.com/cplieger/go/httpcache` or `github.com/cplieger/go/jsonx`, this tag requires at least `httpcache` `v1.2.0-dev.3` and `jsonx` `v1.2.0-dev.3`, and Go's minimum version selection keeps any later version your module requires: read their upgrade pages, since `httpcache` with a nil next no longer follows `HTTP_PROXY` or `HTTPS_PROXY`, and `jsonx` decoding into a string-keyed map or an `any` now refuses only an exact repeated key, while into a map keyed by an integer or a float it refuses two keys of the same decoded value, such as `"1"` and `"1.0"` into a `map[float64]T`.

## The API is built anew

`v3.0.0-dev.17` rebuilds forgeapi's API on the same module path, `github.com/cplieger/forgeapi/v3`, with no shim, alias or forwarding package. It carries the transport, the credential interface with a static token source, and the base reads on GitHub, GitLab, Gitea and Forgejo: owners and repositories, `Whoami`, `GrantCaps`, paging with `ListAll`, `ReadLimit` and the attempt hook, plus the `github/owners` extension.

### Check first whether you can take it

One module path means one forgeapi version per build, so a consumer cannot take part of this tag and keep the rest on `v3.0.0-dev.16`. These are removed with no replacement in this tag:

- the `creds` package (App keys, the OAuth device flow, installation tokens and stored sources) and `gitcred`;
- the pull-request, issue, label, check, run, merge and release operations;
- the `families`, `github`, `gitlab` and `gitea` client packages, replaced by `forgeapi.Open`.

If any part of your code uses one of them, stay on `v3.0.0-dev.16`: later dev tags bring the credential track and the work-item operations back, each with its own section here. A consumer on a personal access token, or on a token source of its own, can take this tag now.

### What stays

`CredentialSource` keeps its three methods unchanged, `Token(ctx context.Context) (string, error)`, `Kind() CredKind` and `State() CredState`, with the optional `Discard(token string) (retry bool)` (now the exported `Discarder`) and the new optional `BoundSource` (`Destination() Destination`). A source written against an earlier dev tag keeps its method shape.

### Edits, in order

1. Replace `CredKindStaticPAT` with `CredKindStatic`; its text spelling is `static`.
2. Replace a static token held in a `creds` record with `forgeapi.NewStaticSource(conn, token)`, `token` a `masked.Secret`; it refuses a zero token and a `conn` that already sets `Credential` or `Anonymous` with `CodeConnectionInvalid` before any request, and implements `BoundSource` through `forgeapi.DestinationOf`.
3. Replace `WithCredentialSource(src)` with `Connection.Credential`, and set `Connection.Anonymous: true` on a connection with no credential; neither or both is refused `CodeConnectionInvalid`, and an anonymous connection setting `Headers`, a client certificate or a proxy login is refused the same before any request.
4. Expect `Open` to refuse a `BoundSource` whose `Destination()` names another web base, API base or address containment.
5. Expect a `Connection` printed through fmt or slog, or encoded with `json.Marshal`, to show each URL's userinfo and query as `redacted`, drop its fragment, print a URL with no host, or with userinfo the URL parser does not separate (`user:pass@host`, `http://user:12#rest@host`), as `redacted` whole, and keep only the `CERTIFICATE` blocks of `CABytes` and `ClientCert`; decode no stored connection from that JSON.
6. Expect `CodeReconnectRequired` with nothing sent where a source's `Token` answers an empty token with a nil error, and where it later answers a different token than its first: this tag carries static sources only, so open a new client for a new token.
7. Read `Error.Refusal` with `errors.Is` or `errors.As`: `json.Marshal` of an `*Error` omits it, since it holds a hook's or a source's own error.
8. Expect a source's own error to answer `CodeSourceFailed` with fixed text, a fresh `DiagID` and `Error.Source` true: its text is never rendered, `errors.Is` still matches a sentinel it wraps, and `errors.As` no longer reaches it.
9. Replace `families.Open(ctx, conn, ...)` with `forgeapi.Open(ctx, conn, ...)`, and `github.New`, `gitlab.New` and `gitea.New` with `forgeapi.Open` and `Connection.Family` set; a pinned family whose first answer lacks its witness answers `CodeFamilyMismatch`.
10. Replace `forgeapi.Core`, the role interfaces (`Identity`, `Repos`, `Capabilities`, `Governor` and the rest) and any type assertion on them with `*forgeapi.Client`.
11. Use `forgeapi.GitHubDotCom`, `forgeapi.GitLabDotCom` and `forgeapi.Codeberg` for those instances, and drop any host rule of your own for them.
12. Expect a GitHub web base naming github.com with a port other than 443, a path or plain `http`, and no `APIBaseURL`, to derive `<web base>/api/v3` as an Enterprise Server does, where earlier dev tags sent it to `https://api.github.com`; only an `https` origin of `github.com`, `www.github.com` or `api.github.com` on the default port with no path uses that API.
13. Replace `Client.ConnectionCaps(ctx)` with `Client.Caps()`, which sends nothing, and `ProductGitHub` with `ProductGitHubCom` or `ProductGHES`.
14. Replace reads of `Caps[k]` and `Ev[k]`, and any `range` over them, with `s, ev := x.Support(k)` in each scope, walking `ConnectionCapabilities()`, `GrantCapabilities()` or `RepoCapabilities()`; `Capability` is now `ConnectionCap`, `GrantCap` and `RepoCap`, and `Error.Capability` is a `ConnectionCap`.
15. Replace `RepoAffordances.HasIssues` and `.CanPush` with `a.Support(forgeapi.CapHasIssues)` and `a.Support(forgeapi.CapCanPush)`, and the `ConnectionCaps.RerunScope` and `RerunScopeEv` fields with the method `scope, ev := c.Caps().RerunScope()`.
16. Remove reads of `RepoAffordances.MergeTrain` and `CapMergeTrain`; their replacement arrives with the merge path in a later dev tag.
17. Replace `Successor` on `Error` and `Page` with `Moved` (a `*Move`), and expect `RepoAffordances` on a moved repository to answer `KindMoved`, while `ReadRepo` answers the repository from its new home, which its `Ref` names.
18. Read `Error.Needs` as a `[]string`.
19. Add `KindDeferred`, `KindMoved` and `KindUnsupported` to any exhaustive switch over `ErrorKind`, and compare kinds by name, since the members renumber.
20. Store `ErrorKind`, `Product` and `PartialReason` by their `String` spelling, never their integer, and convert an integer stored by an earlier dev tag by its name there: `Product` 2, 3 and 4 (GitLab, Gitea, Forgejo) now read as `ProductGHES`, `ProductGitLab` and `ProductGitea`, and `PartialReason` 5, 6 and 7 (`PartialLabelsNotApplied`, `PartialResultWindow`, `PartialForbidden`) as `PartialResultWindow`, `PartialSSOWithheld` and `PartialTokenScoped`.
21. Expect `CodeReserveHeld` and `CodePollIntervalHeld` on `KindDeferred`, a request this library chose not to send at status 0, retryable on your own schedule once its `RetryAfter` passes; `KindRateLimited` now means only that an instance answered a throttle, which is not retryable until the instance says so.
22. Expect `CodeCapabilityUnsupported` on `KindUnsupported`, where earlier dev tags answered `KindUnknown`.
23. Expect a list the reserve holds whole to answer `CodeReserveHeld`, where earlier dev tags answered an empty page marked `PartialRateLimited`, and a read held inside a call that already has rows to mark them `PartialReserveHeld` with `Partial.Pool` set.
24. Replace `ActionReads(ctx, n)` with `PersonAction(ctx, reads)`, `reads` from 0 to 20: an app whose background writes succeeded on a low reserve now sees them held, because a write, or a counted preflight, outside `PersonAction` is held at the reserve with `CodeReserveHeld`.
25. Replace `Counters.ReadDeferred` with `Counters.Deferred`, which fires when the governor defers an attempt at the reserve, on a spent pool or on a rate-limit hold an answer stated, a write included, never on a poll-interval hold, with the same family and operation arguments.
26. Replace `WithAttemptObserver`, `WithRequestObserver` and `Mutates(req)` with `WithAttemptHook(AttemptHook{Before, After})`, reading `Attempt.Write`, `Answer.Limit` and `Answer.Cost`, and merge a pending quota into the known one, idempotently, where `Attempt.Joined` names one.
27. Expect a followed redirect hop to be an attempt of its own, with the redirected attempt's `Try`, its own `Seq` and one `After`, and a retry the hook refuses to answer the earlier attempt's error with `Error.Refusal` set.
28. Replace `github.ReadLimit` and `github.RateLimit` with `forgeapi.ReadLimit(product, status, header, body)` and `forgeapi.Limit`, which read every product, and on GitHub read a `graphql` answer whose body carries errors and no data as the client does, so a GraphQL limit answered at 200 reads `Limited`.
29. Replace `PoolOf(req *http.Request)` with `PoolOf(variant string) (pool string, ok bool)`, named from the operation before any answer; the Gitea family answers `forgeapi.PoolService`.
30. Remove `forgeapi.Resolve`, `ResolveList`, `ResolveRead`, `Settings`, `ListSettings` and `ReadSettings`; pass options to `Open` and to each call.
31. Remove `WithRefreshLead`, `DefaultRefreshLead`, `WithRotationCursor`, `BudgetState.RotationCursor`, `WithStatusPages`, `WithStatusReadsPerInterval`, `WithStatusTimePerInterval` and their defaults, and the `Counters` fields `CapabilityContradicted`, `HelperDecline`, `HelperErase`, `NonDurableCredentialWrite` and `RefreshOutcome`.
32. Remove reads of `PartialForbidden`, `PartialLabelsNotApplied` and `Page.Indexed`, which no operation in this tag answers.
33. Read `ListRepos` rows' `ForgeID` and `Owner` (with its kind), `Account.ID` and `Account.Credential`, and `Page.Total` where the forge states it; a row the forge answers without an id or owner fails the page with `CodeValidation`.
34. Expect an answer whose JSON repeats a member name, names matched case-folded as Go's decoder matches them, to be refused with `CodeValidation`, with no knob; the refusal is permanent, because the same body comes again, so a retry cannot succeed and this library sends the request once.
35. Expect a body of more than 100,000 JSON elements, which earlier dev tags decoded up to 500,000, to be refused with the same permanent `CodeValidation`.
36. Expect `CodeResponseTooLarge` with `Retryable` false and its status and figures kept, where earlier dev tags retried it on a 5xx.
37. Expect a connection with a credential, a header or a proxy login to speak HTTP/1 alone, at one TCP and TLS handshake per request with no idle connection kept, on every operating system other than Linux and on Linux where `/proc/self/environ` cannot be read, because Go's HTTP/2 debug log can print request headers.
38. Expect a GitHub connection to read `GET /versions` once before its first REST request and pin `X-GitHub-Api-Version: 2026-03-10` only where the instance serves it; a pinned 400 or 410 without the version echo answers `CodeAPIVersionRetired`.
39. Remove `github.APIVersion` and `github.APIVersionHeader`, which have no replacement: the client chooses the pin, and `X-GitHub-Api-Version` is a header `Connection.Headers` may not set.
40. Remove `Cookie`, `Private-Token`, `Job-Token`, `Sudo`, `Idempotency-Key` and `X-Idempotency-Key` from `Connection.Headers`; they are refused `CodeHeaderReserved` by `Open`, `DestinationOf` and `NewStaticSource`, and a header name with a byte outside HTTP's token characters is refused `CodeConnectionInvalid` by the same three.
41. Give GitLab an `APIBaseURL` ending in `/api/v4`; any other is refused `CodeConnectionInvalid`, and GitLab documents go to `/api/graphql` on the API host.
42. Expect a redirect off the request's own endpoint to be refused `CodeRedirectRefused` before the hop, and a write answered with a redirect to be refused `KindMoved` naming the new home.
43. Expect a write that was sent and got no readable answer to answer `CodeOutcomeUnknown`; it is never sent again, so read the state before writing again.
44. Expect an `https` proxy to be shown no client certificate.
45. Write every host outside ASCII in its punycode form: a web base, an API base or an `https` proxy whose host is not ASCII is refused `CodeConnectionInvalid` at `Open` and by `DestinationOf`, and a redirect hop to one is refused `CodeRedirectRefused` before it is sent.
46. Expect GitLab's `CapCanPush` to answer `SupportYes` only where the project role allows a push and the token states `api` or `write_repository`, `SupportUnknown` for any other token, and `SupportNo` on an archived project; the first such answer on a client reads `GET /personal_access_tokens/self` once.
47. Expect a `RepoRef` whose `Family` names another family than the client's, and a GitLab selector with no namespace, to be refused `CodeRepoRefInvalid` before any request, by `ReadRepo` with `ByRef`, `RepoAffordances` and `ValidateSelector`.
48. Expect a `ReadRepo` or `ListRepos` owner on Forgejo and on Gitea before 28 to be `OwnerUnknown`, its `ForgeID` and `Login` set, where the instance refuses the token the owner read with a 403, as both products refuse a token without the organization or user scope.
