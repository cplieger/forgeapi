# forgewire's rows

forgewire serves a forge connection's lifecycle as seven httpwire rows. This page covers each row, what it answers, the codes it can refuse with, the version a remove takes, a retarget and a device sign-in, for anyone wiring forgewire into an app or writing its client.

## The rows

Each path is relative to the table's `Prefix`, `/api` for a product table.

| Row | Route | Access | Answers |
| --- | --- | --- | --- |
| `forge.detect` | `POST /forges/detect` | `Rows.Access` | the forge's family, product, version and canonical bases, read anonymously |
| `forge.test` | `POST /forges/test` | `Rows.Access` | `TestResult`: the account's owners, every grant verdict, the probe's reach and permissions, your checks, the token's facts and a `test_ticket` |
| `forge.connect` | `POST /forges/connect` | `Rows.Change` | the saved connection's `version` |
| `forge.delete` | `DELETE /forges/{key}?version=&end_token=` | `Rows.Change` | `revoked`, whether the forge ended the removed token |
| `forge.device.begin` | `POST /forges/devices/begin` | `Rows.Access` | a device sign-in: its handle, the user code, the verification page, the expiry and the poll interval in milliseconds |
| `forge.device.read` | `GET /forges/devices/{handle}/read` | `Rows.Access` | the same sign-in, as far as it got: `polling`, `granted`, `saved` with the version, or `ended` with the code that ended it |
| `forge.device.cancel` | `POST /forges/devices/{handle}/cancel` | `Rows.Access` | `204` with no body: the sign-in ended and its place freed |

A request body carries your own connection type under `connection`, beside forgewire's members: the `key`, a pasted `token`, a GitHub `app` with its `issuer` and `private_key`, a sign-in's `device` handle and an optional `probe` of an `owner` and its `needs`. A draft carries one of the three credentials. To keep the saved one, a request carries none, and your `Rows.Draft` sets `Keep.Credential`. So give your connection type a member that says so. A body with neither answers `connection_invalid`.

No row takes an `If-Match`. `forge.connect` takes the `test_ticket` its check answered, and `forge.delete` takes the version the person confirmed.

## The check and the save

`forge.test` opens a client with the draft's credential, reads the account, its first page of owners and every grant key's verdict through forgeapi's accessors, runs the probe and your `Config.Checks`, and seals a ticket for 15 minutes. `owners_partial` is true where the forge marked the owner page partial, another page follows, or the credential is a GitHub App. `account` is the login the credential acts as. `token` carries what GitLab states about a personal token: `created_at`, `last_used_at` and `expires_at` (`null` where never used or never expiring) and `last_used_ips`; it is absent on every other forge. It leaves one line in the log, `forgewire.connection.tested`, with the scheme, name and port of the server, whether it went well, and the code if it did not. `api_server` is there where the address for programs is another server. An address that was refused is left out. `forge.detect`, `forge.test`, `forge.connect` and `forge.device.begin` ask the forge for 45 seconds at most, all their requests together, so a proxy in front of your app that waits a minute does not answer in their place. The time of your own `Rows.Save` comes on top.

`forge.connect` opens the ticket, refusing `connection_changed` for another caller, key, destination, credential, probe or kept secret, for a credential that changed since the check, and for a connection somebody removed since, with nothing sent to the forge. It then checks the credential again, refuses a missing `Config.Require` grant with `forge_caps_insufficient`, whose detail names each grant, and runs your `Rows.Save`. A save sent again after its answer was lost answers the version it landed.

**One connection acts as one account.** If the key's saved credential belongs to another account than the new one, the check and the save answer `connection_account_changed`, with both logins in the detail. The other account is a connection of its own. At a new address a new credential's login has to be the same too, since every forge counts its accounts from 1. If the forge names another account between the check and the save, the save answers `connection_changed`. The rows always hold to this. An app that calls `Connector.Check` and `Connector.Save` itself, and in which a sign-in replaces whoever was signed in, sets `Draft.OtherAccount` for both.

GitLab makes a new user for each access token of a group or project. forgewire takes two tokens of one group, or of one project, as the same account.

A row without a text, as after a restore, and one that an older version saved hold no account, so any account can take their place. The next save that keeps such a row's token writes the account into it, and one after a rename writes the new login. `Saving.Stored` is set then, under a new `Binding`. Keep `Saving.Record.AccountID` and `Account` beside your own data of the connection, and refuse another one in your save, if your data must not change hands.

If your app can act through the installations of a GitHub App, set `Config.Apps`. Without it, a draft with an `app` answers `connection_refused` with the reason `app_unsupported`. `Config.Require` does not hold an App.

A GitHub App is checked as itself: `account` is its short name, `credential` is `app`, and no owners and no permissions are read, because those belong to its installations. So a `probe` beside an `app` is refused. The saved record holds the App's key, and [A stored App](https://github.com/cplieger/forgeapi/blob/dev/docs/credentials.md#a-stored-app) says how your app then acts as each installation. An App that GitHub just made from your form is different: save its record first, as that page says, since GitHub shows its key only once.

`Draft.Reach` is what one connection may do beyond `Config.ClientOptions`: reach an address of your home network, or use plain HTTP. Your `Rows.Draft` sets it from your connection type, and your save stores `Saving.Reach`. Where your app opens its own client on such a connection, pass `forgeapi.WithPrivateAddresses` and `forgeapi.WithPlaintextHTTP` as the stored `Reach` says. `Reach` belongs to the destination, so a kept token that would go further than it was saved for is a [retarget](#a-retarget).

Your `Rows.Draft` and each of your `Config.Checks` can refuse a connection with a `*forgewire.RefusedError`. The row then answers `connection_refused` with your reason. So can your save and your removal, as long as nothing was written.

A kept token that stays at its address and is due for a refresh is refreshed before the check. From the read of the row until your save returned, forgewire holds the key in your custody, so no refresh runs meanwhile.

## Your save and your removal

`Rows.Save` gets a `Saving` and your own connection type from the request. Do all of it in one transaction:

1. If `Stored` is nil and your own data already equals the request's, answer nil. The same request may arrive again after it landed, because its answer was lost, and then nothing is left to do.
2. Compare the row's `Binding` with `Expected`, which is 0 for no row. Where it differs, answer an error that wraps `forgewire.ErrConnectionChanged`.
3. If your page sends the version of your own data, compare it here, since forgewire knows only the credential. Without one, the last of two tabs wins.
4. Write `Stored` where it is not nil: its `Binding`, and its `Text` sealed. It is nil where the credential stays as it is and only your own data changes.
5. Write the connection from `Saving.Connection` and `Saving.Reach`, never from the request. A request that keeps a gateway header or a client key does not carry it, and `Saving.Connection` does. Seal its secrets (header values, the client key, the proxy password) and leave them out of your backups.
6. Write your own data from the request.

A refusal of your own is an `*httpwire.Error` whose code stands in your table's catalog and in `Rows.SaveCodes`, in `Rows.RemoveCodes` for a removal, or in `Rows.DraftCodes` where `Rows.Draft` answers it, such as a right that only the draft shows to be needed.

`Rows.Remove` gets a `Removing`. Compare `Expected` in the same way, remove the row and your own data, and set `Connection` and `Reach` to where the credential was used. forgewire ends the credential there after your removal returned. Which ones it ends stands under "Remove and its version". A connection that is gone already is no error.

Answer an error that wraps `forgewire.ErrNothingSaved` where you know that nothing was written. Every other error answers `outcome_unknown`. Let every removal of a connection go through `forge.delete` or `Connector.Remove`, one that comes with the deletion of a user or a project too: forgewire refuses an old save only after a removal it did itself. Never call the custody, or forgewire itself, inside either function, and never your own source of the connection inside a `Config.Checks` entry: forgewire holds the key.

## Remove and its version

A connection's version is the `Binding` of its row in decimal, `forgewire.VersionOf(binding)`, and `0` for a connection that has no row, as after a restore. Your connections read hands it to the screen. `forge.delete` takes it back as its required `version` query key, which the binder reads before the handler runs:

| Request | Answer | Written |
| --- | --- | --- |
| no `version` | `bad_query`, field `version`, `required` | nothing |
| `version` in a body only | `bad_query`, field `version`, `required` | nothing |
| a `version` over 19 characters | `bad_query`, field `version`, `range` | nothing |
| characters that are no version | `bad_query`, field `version`, `malformed` | nothing |
| a version the key no longer holds | `connection_changed` (409) | nothing |
| the key's version, a token refresh landed since | success | the removal |
| any version of a key with no row | success | your removal runs, for what is left of the connection |

After your removal returned, forgewire asks the forge once to end the token, where the forge can do that. `revoked` is true when the forge ended it, or said that it was no longer valid. forgewire does so for a token that a sign-in brought. A token that a person made and pasted stays, since other programs may use it: `end_token=true` ends it too, and `Removing.EndToken` does the same for a removal of your own. Leave that choice to the person, and link to the page of the forge where they can end it later. The removal stands whatever the forge answers, and nothing is kept to try the revoke again, so a removal sent again after its answer was lost answers success with `revoked` false, whatever the first attempt's revoke did. The README's scope limits list the credentials no remove can end.

Set `Removing.Connection` and `Removing.Reach` in your removal, so that a revoke reaches a forge behind a gateway header, a client certificate or a proxy. Without it, forgewire revokes at the record's web base and family alone.

## A retarget

A draft that keeps a saved secret and names another destination than the saved record's is refused before anything is sent. On `forge.test`, `forge.connect` and `forge.device.begin` forgewire asks your guard for the action `secret_retarget`, through httpwire's `RequirePersonOrKey`. Whoever can send a saved secret to an address of their own can read it there, so the guard should let only an owner of the app do that, after a recent sign-in, and an API key that somebody gave a right for it. A session that the guard asks to step up gets the guard's refusal, and every other key gets `person_required`. Everybody else enters every secret again with the new address. If the caller may, the request runs with the new destination approved. If your app has a proxy or trusts a certificate for all its connections, ask for the same right where that is changed: forgewire compares what stands in the connection, and knows nothing of a transport of your own. Before the saved secret goes to the new destination, `forge.test` and `forge.device.begin` also ask `Config.Authorize`, as a save does, so a principal that `Rows.Access` admits but that may not save sends no saved secret anywhere. If `Rows.Access` and `Rows.Change` differ, forgewire asks for a `Config.Authorize`.

A move takes the whole credential along, its refresh token included, so later refreshes go to the new address. The check itself sends the access token alone, as it is saved. forgewire reads the record's standing through `creds.Record.Standing` before anything is sent:

- a record that has ended answers `reconnect_required`, and forgewire logs one Warn line with the end reason and no token;
- a token past its expiry answers `reconnect_required` too, logged as `expired_unrefreshed`, even where it could be refreshed at the saved destination;
- a token a refresh is replacing is read once that refresh ended;
- a rotating token that states no expiry answers `reconnect_required`, as every source refuses it;
- a token not yet due for a refresh is sent, even where its refresh token lapsed, since the token itself is still valid.

A connection whose credential is missing or does not open, as after a restore, has no saved destination that a kept header, client key or proxy password could be held to. Let the person enter those again together with the new token.

## A device sign-in

`forge.device.begin` runs the same retarget gate, then starts an OAuth device grant for the OAuth application `Rows.Grant` names, on GitHub or GitLab over `https`. One server-side poller per handle polls at the grant's own interval; `forge.device.read` reads its state and never polls. A handle is its starter's alone: another principal or session reads `not_found`, as an unknown or swept handle does. A principal holds at most 16 sign-ins and the process 256, every sign-in counting until a minute after its code expires, and a start past either answers `forge_device_busy`. `forge.device.cancel` ends a sign-in whatever its state and frees its place at once, sending nothing to the forge, as `Connector.CancelDevice` does in Go; a grant the person approves after it is handed to nobody, and the handle then reads `not_found` on every row. `forge.test` and `forge.connect` take the handle as the draft's `device`. One save consumes it. The same request sent again answers the same version, and any other request on it answers `grant_consumed`.

## The codes

Every code but httpwire's own comes from forgewire's adapter, so it is in the catalog of each table that lists the adapter.

| Code | Status | When |
| --- | --- | --- |
| `connection_changed` | 409 | the ticket does not open or names something else, the credential changed or the connection was removed since the check, or a remove's version is stale |
| `connection_invalid` | 422 | the draft or its connection is refused; `reason` is forgeapi's code, or `draft`. A certificate the app does not trust, a proxy that refuses and an address that leads to another one are among them |
| `reconnect_required` | 409 | the saved credential can no longer be used |
| `connection_forbidden` | 403 | `Config.Authorize` refused the caller with an error wrapping `ErrNotAuthorized`, on `forge.connect`, `forge.delete`, or a `forge.test` or `forge.device.begin` sending a kept secret to a new destination; nothing sent or written. Any other `Authorize` error answers `internal_error` |
| `connection_account_changed` | 409 | the credential belongs to another account than the saved connection; `detail.saved` and `detail.found` name both |
| `connection_refused` | 422 | your own `RefusedError`, whose `reason` is yours, or a GitHub App without `Config.Apps`, whose `reason` is `app_unsupported` |
| `store_failed` | 503 | your store failed and this request wrote nothing, and the app is stopping; `store_unavailable` (503, `Retry-After` 5 s) where it may recover by itself |
| `outcome_unknown` | 502 | on `forge.connect` and `forge.delete`, the write may have landed. Read what is there now, or send the same request again: a save that landed finds itself, and a removal that landed answers success |
| `grant_consumed` | 409 | an earlier request saved this device sign-in |
| `forge_device_pending` | 409 | the person has not approved the sign-in yet |
| `forge_device_busy` | 429 | the caller holds 16 sign-ins or the process 256, each held until it is cancelled or a minute after its code expires; `Retry-After` 60 s |
| `forge_device_unsupported` | 400 | the forge offers no device sign-in here, or the app names no OAuth application |
| `forge_device_expired` | 410 | the sign-in expired |
| `forge_device_denied` | 409 | the person declined the sign-in |
| `forge_caps_insufficient` | 422 | the credential lacks a grant `Config.Require` names; `detail.missing` lists them |
| `forge_token_invalid` | 400 | the forge answered the credential as not signed in |
| `forge_app_key_invalid` | 400 | the App key or its id was refused |
| `forge_unknown_product` | 400 | forgewire found no forge it can connect at the address, or another kind than the one chosen |
| `forge_unreachable` | 502 | the forge did not answer in time or at all, or answered with a fault of its own (5xx); `Retry-After` where a wait is stated, such as the 30 s after a refresh that got no answer |
| `forge_rate_limited` | 429 | the forge or a hold limits the credential's requests; `Retry-After` is the stated wait, at least 1 s |
| `forge_refused` | 422 | the forge refused a request the check needs; `reason` is forgeapi's code |
| `not_found` | 404 | no device sign-in of this caller has the handle |

A forge's refusal reaches the wire as forgewire's code with forgeapi's code as its `reason` and one sentence for a person as its `message`, never the forge's own text. An `*httpwire.Error` of your own reaches the page as you built it, so give it a `Message`.
