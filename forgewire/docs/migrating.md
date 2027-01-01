# Upgrading

This page lists, newest first, what each breaking change of forgewire asks you to change, and the edits a consumer makes for it. To find the steps between your pin and the new one, run `git diff forgewire/<your tag>..forgewire/<new tag> -- forgewire/docs/migrating.md`, and do the edits it adds oldest first. Until its version `connect/v1.0.0-dev.63` this module was `github.com/cplieger/forgeapi/connect`, and the parts below "The module is called forgewire" call it by that name.

## Only whom your app names sends a saved secret to a new address

Somebody who may change connections could give a connection an address of their own, keep its saved token, and read the token there. `Rows.MayRetarget` is new and says who may. `forgewire.Adapter` refuses `Rows` without it.

### Edits, in order

1. Set `Rows.MayRetarget` to a function that answers nil for an owner of your app, and for everybody else an `*httpwire.Error` of your own, such as `access.RightRequired(access.RightOwner, nil)` gives you the code and the sentence for.
2. List that code in `Rows.DraftCodes`.
3. On your page, let whoever is no owner enter the token again when they change the address.
4. Regenerate your document, reference and client.

## A pasted token and an App's key are secrets by their type

`forgewire.Token` and `forgewire.PrivateKey` were strings that hid themselves in a text log alone. A request that an app logged whole as JSON showed them. Now both hold a `httpwire.Secret`, which no log and no error shows.

### Edits, in order

1. If you build a request in Go, write `forgewire.Token{Secret: httpwire.NewSecret(text)}` where you wrote `forgewire.Token(text)`, and the same for `forgewire.PrivateKey`. Such a request encodes a placeholder, so a Go program that sends one writes the token into the body itself.
2. Regenerate your document, reference and client: both fields are marked as passwords that only a request carries.

## A site that is down is no longer called a refusal

Some failures were answered with a code that sent people to the wrong place. Every error answer now also has one sentence for a person in `message`.

### Edits, in order

1. If you act on the code of a failed row, expect `forge_unreachable` (502) for a site that answers with a fault of its own (5xx) or not in time. Before, that was `forge_refused` (422), `forge_unknown_product` (400) or `internal_error` (500).
2. Expect `connection_invalid` for a proxy that refuses and for an address that leads to another one, where it was `forge_refused`. The `reason` is the same.
3. Give each `*httpwire.Error` of your own a `Message`, because it reaches the page as you built it.
4. Regenerate your document, reference and client: some remediations have new words.

## The test of a connection is called forge.test

`forge.check` is now `forge.test`, because `check` says in every other part of an API what a save would refuse. Each test leaves one line in the log that names the server it asked, and the lines of forgewire have fixed names.

### Edits, in order

1. Call `POST /forges/test` where you called `POST /forges/check`. Its answer has the ticket as `test_ticket`, and `forge.connect` takes it under that name.
2. In Go, `forgewire.RowCheck` is now `forgewire.RowTest`, and `forgewire.CheckResult` is `forgewire.TestResult`. `Connector.Check` keeps its name.
3. If you match log lines or alert on them, use the new messages: `forgewire.token.refused`, `forgewire.store.failed`, `forgewire.outcome.unknown` and `forgewire.revoke.failed`. New is `forgewire.connection.tested` at Info, with `server`, `ok`, `code` and, where programs have another address, `api_server`.
4. If your `Rows.Draft` answers an `*httpwire.Error` of your own, list its code in `Rows.DraftCodes`.
5. If you set `Rows.Grant`, it gets the key and your own data of the connection in place of the `Draft`, so it can choose the application by them. An answer without a `ClientID` is a site that has none.
6. Regenerate your document, reference and client, and deploy the client with the server.

## A removal leaves a token that a person made alone

`forge.delete` and `Connector.Remove` ended a pasted GitLab or Gitea token at the forge. Now they end by themselves only what a sign-in brought, because other programs may use a token that a person made.

### Edits, in order

1. After a removal, say that the token is ended only where `revoked` is true. Before it, promise that only for a GitLab sign-in, because no removal can end a GitHub one. For every other token, link to the page of the forge where a person can end it.
2. To go on offering its end, ask the person, and then send `end_token=true` with `forge.delete`. If you call `Connector.Remove` yourself, set `Removing.EndToken` in your removal.
3. Regenerate your document, reference and client.

## Secrets come from core

forgewire stands on `github.com/cplieger/go/core` `v1.0.0-dev.4` and on forgeapi `v3.0.0-dev.133`, so a `masked.Secret` that your app gets from it or hands to it is the one of `core/masked`. The rows, their paths and their codes are the same.

### Edits, in order

1. Take forgewire together with forgeapi `v3.0.0-dev.133` or later. It brings httpwire, wiregen, httpserver and sse in versions that stand on `core`: take no older one of them, or `go get` takes forgewire back as well.
2. In the same step, change your imports. `core`'s [upgrading page](https://github.com/cplieger/go/blob/dev/core/docs/migrating.md) has a command for it. `masked` is behind every secret, and `errcode` behind `Rows.SaveCodes`.
3. Do the steps of [forgeapi](https://github.com/cplieger/forgeapi/blob/dev/docs/migrating.md#secrets-come-from-core), [httpwire](https://github.com/cplieger/go/blob/dev/httpwire/docs/migrating.md) and [wiregen](https://github.com/cplieger/go/blob/dev/wiregen/docs/migrating.md), then run `go mod tidy`.
4. Regenerate your document, reference and client.

## The API's version is a number of yours

forgewire is built on httpwire `v1.0.0-dev.107`, wiregen `v3.0.0-dev.95`, httpserver `v3.0.0-dev.80`, sse `v3.0.0-dev.46` and jsonx `v2.0.0-dev.3`, and on forgeapi `v3.0.0-dev.119`. Your table names the API's version, and a page is asked to load again only when your server no longer serves its version. forgewire's own rows are the same as before.

Three lists can grow without that: the kind of a token, the product of a site and the source of a piece of evidence.

### Edits, in order

1. Take these versions together, with the steps of [wiregen](https://github.com/cplieger/go/blob/dev/wiregen/docs/migrating.md), [httpwire](https://github.com/cplieger/go/blob/dev/httpwire/docs/migrating.md) and [forgeapi](https://github.com/cplieger/forgeapi/blob/dev/docs/migrating.md).
2. Show a `credential`, a `product` or a `source` your page does not know as unknown, with the word itself beside it, and decide nothing by it. What a site can do follows from its `family`, what a token may do from the verdicts, and whether a kept token can be used from the server's answer.
3. Regenerate your document, reference and client, and deploy the client with the server.

## The module is called forgewire

`github.com/cplieger/forgeapi/connect` is now `github.com/cplieger/forgeapi/forgewire`, by the same rule as `accesswire`: the name says that it brings a library's rows for your API. Its types, its functions, the rows, their paths and their codes keep their names. The old module gets no further version.

forgewire requires `github.com/cplieger/forgeapi/v3` `v3.0.0-dev.118`. A key file for a GitHub App over 4096 bits now answers `forge_app_key_invalid`, with the reason `app_key_too_large`.

### Edits, in order

1. If your pin is a `connect` version older than `connect/v1.0.0-dev.63`, find the parts you still need with `git diff connect/<your tag>..connect/v1.0.0-dev.63 -- connect/docs/migrating.md`, and do them first.
2. Replace the import path `github.com/cplieger/forgeapi/connect` with `github.com/cplieger/forgeapi/forgewire`, and the package name `connect` with `forgewire` in front of its names. Run `go get github.com/cplieger/forgeapi/forgewire@<version>` and `go mod tidy`.
3. If you match log lines or error texts, or alert on them, they begin with `forgewire` where they began with `connect`. The `message` of a `409 connection_changed` is one of them.
4. If your app calls `creds.ParseAppKeyPEM` or `creds.NewAppKey` itself, do forgeapi's [own step](https://github.com/cplieger/forgeapi/blob/dev/docs/migrating.md#a-github-apps-key-has-at-most-4096-bits) for the new code `CodeAppKeyTooLarge`.
5. Regenerate your document, reference and client, and deploy the client with the server. In the document the rows' `adapter` is `forgewire`, so Wire-Version moves, and a page that is still open answers `409 wire_mismatch` until it is loaded again.

## A GitHub App can be connected, and a connection keeps its account

connect now requires `github.com/cplieger/forgeapi/v3` `v3.0.0-dev.117`. A person can connect a GitHub App with its key file, one connection for all its installations. The old App draft, which named a single installation and a signer of yours, is gone. No released app used it.

On the wire, the bodies of `forge.check` and `forge.connect` take an `app` beside `token`. The check answers the `account`, and `credential` can be `app`. The codes `connection_account_changed` and `connection_refused` are new.

### Edits, in order

1. If your app can act through the installations of a GitHub App, set `Config.Apps`. Without it, connect refuses an App with `connection_refused`, reason `app_unsupported`.
2. Handle `connection_account_changed` where you handle a refused check or save. Its detail names both accounts. Keep your own rule against a changed account for a row whose text is gone, as after a restore: connect knows no account there.
3. Drop `AppKey.Signer`, `AppKey.Grant` and `AppKey.Installation` from a draft of your own. `AppKey` is the `Issuer` and the key file in `PEM`. For [an App in your store](https://github.com/cplieger/forgeapi/blob/dev/docs/credentials.md#a-stored-app), build a source for each installation in your app.
4. Pass a `Reach` to `Connector.Detect`, the zero one for no change. If you built several Connectors because connections differ in private addresses or plain HTTP, keep one and set `Draft.Reach`. Take `WithPrivateAddresses` and `WithPlaintextHTTP` out of `Config.ClientOptions` then, since those hold for every connection. Pass the same two options where your app opens its own client on such a connection. Store `Saving.Reach` with the connection, and set `Removing.Reach` in your removal.
5. Answer a `*connect.RefusedError` from `Rows.Draft` or a `Config.Checks` entry for a refusal of your own. Before, such an error of a check answered `internal_error`.
6. Expect `Saving.Stored` in a save that keeps a token whose row has no account number yet, or whose account was renamed. The token is the same, under a new `Binding`.
7. Regenerate your document, reference and client, and deploy the client with the server. Wire-Version moves, so a page that is still open answers `409 wire_mismatch` until it is loaded again.

## Your app saves its connections itself

connect now requires `github.com/cplieger/forgeapi/v3` `v3.0.0-dev.116`, where an app keeps its credentials in its own store. connect checks a connection and hands it to your save. It writes nothing itself any more. Take forgeapi's own steps for that version first.

On the wire, `connection_busy` is gone, `forge_unreachable` can carry a `Retry-After`, and a connection's `version` is a number in decimal of at most 19 characters. The rows, their request bodies and their other answers are unchanged.

### Edits, in order

1. Replace `Config.Store` with `Config.Custody`, your app's one `creds.Custody`. Remove `Config.Commit`, `Config.Owner` and `Config.Connection`.
2. Set `Rows.Save` and `Rows.Remove`. [Your save and your removal](rows.md#your-save-and-your-removal) says what each does in its transaction. What you did inside `Config.Commit`, and what `Config.Connection` answered, moves there. List the codes of your own refusals in `Rows.SaveCodes` and `Rows.RemoveCodes`. If `Rows.Access` and `Rows.Change` differ, set `Config.Authorize`.
3. Drop the settings from what `Rows.Draft` answers: it is `(*Draft, error)` now. Your `Save` gets your connection type from the request and stores it.
4. In Go, pass your save and your removal to `Connector.Save` and `Connector.Remove` as the last argument.
5. Build a version with `connect.VersionOf(binding)` from the row's `Binding`. If a page also has to notice a change of your own data, compare a version of your own in your save.
6. Drop `ErrConnectionBusy` and `ErrCommitMisuse`, and `connection_busy` in a client.
7. Regenerate your document, reference and client, and deploy the client with the server.

## An outage no longer asks for a new sign-in

connect now requires `github.com/cplieger/forgeapi/v3` `v3.0.0-dev.114`, where only the forge ends a stored sign-in. Its rows, codes, Go API and Wire-Version are unchanged.

### Edits, in order

1. Expect a check at the saved destination to send a kept token that is due for a refresh while the forge is down or busy, as long as that token has not expired. Once it has expired, the row answers `forge_unreachable` or `forge_rate_limited`. Before, both answered `reconnect_required`.
2. Expect a check at a new destination to send a kept token that a stopped process was refreshing, as long as that token has not expired, where it answered `reconnect_required` before. If the forge had already replaced that token, the row answers `forge_token_invalid`, so offer a new sign-in there too. A kept token that has expired still answers `reconnect_required` at a new destination.
3. Take forgeapi's own steps from `v3.0.0-dev.100` to `v3.0.0-dev.114` in its `docs/migrating.md`.

## The error envelope follows httpwire's newer contract, and every 429 carries a wait

connect now requires `github.com/cplieger/go/httpwire` `v1.0.0-dev.90`, `github.com/cplieger/go/wiregen/v3` `v3.0.0-dev.81` and `github.com/cplieger/forgeapi/v3` `v3.0.0-dev.100`. Its rows, request bodies, success answers, access and Go API are unchanged. The error envelope changed with httpwire:

- Every 429 carries a wait, in `Retry-After` and in the envelope's `retry_after_ms`. `forge_device_busy` waits 60 s. `forge_rate_limited` waits as long as the forge or a hold states, and at least 1 s.
- An `upstream` detail no longer has a `message` member, and the document lists httpwire's newer request refusals.
- The concept pages changed, so Wire-Version moves: a write that sends the old one answers `409 wire_mismatch`.

### Edits, in order

1. Take httpwire's own steps from `v1.0.0-dev.65` to `v1.0.0-dev.90` and wiregen's from `v3.0.0-dev.55` to `v3.0.0-dev.81`, each in that module's `docs/migrating.md`. A guard whose person check refused a step-up with a 401 code answers a 403 code of its own now.
2. Regenerate your document, reference and client, and deploy the client with the server: an older client's envelope decoder refuses an `upstream` detail with no `message`.

## Four connect rows move onto httpwire's reserved verbs

connect now requires `github.com/cplieger/go/httpwire` `v1.0.0-dev.60`, `github.com/cplieger/go/wiregen/v3` `v3.0.0-dev.55` and `github.com/cplieger/go/httpserver/v3` `v3.0.0-dev.40`. httpwire, from `v1.0.0-dev.56`, holds a row whose name ends in a reserved verb to that verb's shape, and refuses any other verb on a `PUT` or `DELETE` row. Four of connect's rows broke that rule. Three take new names, and two of those new paths with them; `forge.device.cancel` keeps its name and becomes a `POST` on a new path. Their bodies, answers, codes and access, the wire types and the `Connector` methods are unchanged.

| Before | After | Method and path, under the table's `Prefix` |
| --- | --- | --- |
| `forge.save`, `connect.RowSave` | `forge.connect`, `connect.RowConnect` | `POST /forges/connect`, was `POST /forges/save` |
| `forge.remove`, `connect.RowRemove` | `forge.delete`, `connect.RowDelete` | `DELETE /forges/{key}?version=`, unchanged |
| `forge.device.start`, `connect.RowDeviceStart` | `forge.device.begin`, `connect.RowDeviceBegin` | `POST /forges/devices/begin`, was `POST /forges/devices/start` |
| `forge.device.cancel`, `connect.RowDeviceCancel` | unchanged | `POST /forges/devices/{handle}/cancel`, was `DELETE /forges/devices/{handle}` |

### Edits, in order

1. Take httpwire's own steps from your version to `v1.0.0-dev.60`, wiregen's to `v3.0.0-dev.55` and httpserver's to `v3.0.0-dev.40`, each in that module's `docs/migrating.md`.
2. Rename `connect.RowSave`, `connect.RowRemove` and `connect.RowDeviceStart` in your `AdapterUse`'s `Mount` or `Skip` to `connect.RowConnect`, `connect.RowDelete` and `connect.RowDeviceBegin`, and any row name you wrote as text the same way.
3. Drop a `forge` entry from your `Table.Areas`: connect's adapter now describes its `forge` area, and httpwire refuses an area described twice.
4. Regenerate your document, reference and client. The three renamed rows' operation ids and the client's names for them follow the new row names, such as `forge.save` becoming `forge.connect` and `forgeSave` becoming `forgeConnect`; `forge.device.cancel` keeps its operation id and client names, and each row of the `forge` area now carries the `forge` tag.
5. Point a hand-written client at the new paths and send `forge.device.cancel` as a `POST` with no body. The old paths and the `DELETE` of a handle now answer `not_found` or `method_not_allowed`.
