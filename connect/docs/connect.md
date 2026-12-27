# connect's rows

connect serves a forge connection's lifecycle as seven httpwire rows. This page covers each row, what it answers, the codes it can refuse with, the version a remove takes, a retarget and a device sign-in, for anyone wiring connect into an app or writing its client.

## The rows

Each path is relative to the table's `Prefix`, `/api` for a product table.

| Row | Route | Access | Answers |
| --- | --- | --- | --- |
| `forge.detect` | `POST /forges/detect` | `Rows.Access` | the forge's family, product, version and canonical bases, read anonymously |
| `forge.check` | `POST /forges/check` | `Rows.Access` | `CheckResult`: the account's owners, every grant verdict, the probe's reach and permissions, your checks, the token's facts and a `check_ticket` |
| `forge.connect` | `POST /forges/connect` | `Rows.Change` | the saved connection's `version` |
| `forge.delete` | `DELETE /forges/{key}?version=` | `Rows.Change` | `revoked`, whether the forge ended the removed token |
| `forge.device.begin` | `POST /forges/devices/begin` | `Rows.Access` | a device sign-in: its handle, the user code, the verification page, the expiry and the poll interval in milliseconds |
| `forge.device.read` | `GET /forges/devices/{handle}/read` | `Rows.Access` | the same sign-in, as far as it got: `polling`, `granted`, `saved` with the version, or `ended` with the code that ended it |
| `forge.device.cancel` | `POST /forges/devices/{handle}/cancel` | `Rows.Access` | `204` with no body: the sign-in ended and its place freed |

A request body carries your own connection type under `connection`, beside connect's members: the `key`, a pasted `token`, a sign-in's `device` handle and an optional `probe` of an `owner` and its `needs`. A draft with no `token` and no `device` keeps the saved credential, or carries an App key that your `Draft` sets.

No row takes an `If-Match`. `forge.connect` takes the `check_ticket` its check answered, and `forge.delete` takes the version the person confirmed.

## The check and the save

`forge.check` opens a client with the draft's credential, reads the account, its first page of owners and every grant key's verdict through forgeapi's accessors, runs the probe and your `Config.Checks`, and seals a ticket for 15 minutes. `owners_partial` is true where the forge marked the owner page partial, another page follows, or an App installation's owners were not read. `token` carries what GitLab states about a personal token: `created_at`, `last_used_at` and `expires_at` (`null` where never used or never expiring) and `last_used_ips`; it is absent on every other forge.

`forge.connect` opens the ticket, refusing `connection_changed` for another caller, key, destination, credential, probe or kept secret, and for a key that moved since the check, with nothing sent to the forge. It then checks the credential again, refuses a missing `Config.Require` grant with `forge_caps_insufficient`, whose detail names each grant, and writes the record and its settings inside `Config.Commit`. A save sent again after its answer was lost answers the version it landed.

## Remove and its version

`Connector.Version` answers a saved connection's version, a 43-character text, and your connections read hands it to the screen. `forge.delete` takes it back as its required `version` query key, which the binder reads before the handler runs:

| Request | Answer | Written |
| --- | --- | --- |
| no `version` | `bad_query`, field `version`, `required` | nothing |
| `version` in a body only | `bad_query`, field `version`, `required` | nothing |
| a `version` of another length | `bad_query`, field `version`, `range` | nothing |
| 43 characters that are no version | `bad_query`, field `version`, `malformed` | nothing |
| a version the key no longer holds | `connection_changed` (409) | nothing |
| the key's version, a token refresh landed since | success | the removal |

After the removal commits, connect asks the forge once to end the token, and `revoked` says whether it did. The removal stands whatever the forge answers, and nothing is kept to try the revoke again, so a removal sent again after its answer was lost answers success with `revoked` false, whatever the first attempt's revoke did. The README's scope limits list the credentials no remove can end.

`Config.Connection` answers the connection a removed record was saved for, from its settings, so a revoke reaches a forge behind a gateway header, a client certificate or a proxy. With none, connect revokes at the record's web base and family alone.

## A retarget

A draft that keeps a saved secret and names another destination or App grant than the saved record's is refused before anything is sent. On `forge.check`, `forge.connect` and `forge.device.begin` connect asks httpwire for the person action `secret_retarget`: a key is refused `person_required`, a session your guard asks to step up gets the guard's refusal, and a session that may act has the request run with the new destination approved. Before the saved secret goes to the new destination, `forge.check` and `forge.device.begin` also ask `Config.Authorize`, as a save does, so a principal that `Rows.Access` admits but that may not save sends no saved secret anywhere. A retarget sends the saved token as saved and never refreshes it, so connect reads the saved record's standing through `creds.Record.Standing` before anything is sent:

- a record the store reads as ended answers `reconnect_required`, and connect logs one Warn line with the end reason and no token;
- a token past its expiry answers `reconnect_required` too, logged as `expired_unrefreshed`, even where the store would refresh it at the saved destination;
- a token a refresh is replacing waits for that refresh and is read again: the refreshed token is sent, a refresh that got no usable answer or that a stopped process left keeps the old token, which is sent while it has not expired, a refresh still claimed after the wait answers `connection_busy`, and a record replaced meanwhile answers `connection_changed`;
- a rotating token that states no expiry answers `reconnect_required`, as the store refuses it;
- a token not yet due for a refresh is sent, even where its refresh token lapsed, since the token itself is still valid.

## A device sign-in

`forge.device.begin` runs the same retarget gate, then starts an OAuth device grant for the OAuth application `Rows.Grant` names, on GitHub or GitLab over `https`. One server-side poller per handle polls at the grant's own interval; `forge.device.read` reads its state and never polls. A handle is its starter's alone: another principal or session reads `not_found`, as an unknown or swept handle does. A principal holds at most 16 sign-ins and the process 256, every sign-in counting until a minute after its code expires, and a start past either answers `forge_device_busy`. `forge.device.cancel` ends a sign-in whatever its state and frees its place at once, sending nothing to the forge, as `Connector.CancelDevice` does in Go; a grant the person approves after it is handed to nobody, and the handle then reads `not_found` on every row. `forge.check` and `forge.connect` take the handle as the draft's `device`; one save consumes it, and any other request on it answers `grant_consumed`.

## The codes

Every code but httpwire's own comes from connect's adapter, so it is in the catalog of each table that lists the adapter.

| Code | Status | When |
| --- | --- | --- |
| `connection_changed` | 409 | the ticket does not open or names something else, the key moved since the check or while a retarget waited for a refresh, or a remove's version is stale |
| `connection_busy` | 409 | a token refresh of the connection met the save twice, or a retarget met a refresh of the saved token still claimed after waiting for it; `Retry-After` 1 s |
| `connection_invalid` | 422 | the draft or its connection is refused; `reason` is forgeapi's code, or `draft` |
| `reconnect_required` | 409 | the saved credential can no longer be used |
| `connection_forbidden` | 403 | `Config.Authorize` refused the caller with an error wrapping `ErrNotAuthorized`, on `forge.connect`, `forge.delete`, or a `forge.check` or `forge.device.begin` sending a kept secret to a new destination; nothing sent or written. Any other `Authorize` error answers `internal_error` |
| `store_failed` | 503 | the credential store failed, nothing written: it was lost or closed, which a restart recovers, or it is full, which removing connections recovers; `store_unavailable` (503, `Retry-After` 5 s) where it may recover by itself |
| `outcome_unknown` | 502 | on `forge.connect` and `forge.delete`, the write may have landed; send the same request again |
| `grant_consumed` | 409 | an earlier request saved this device sign-in |
| `forge_device_pending` | 409 | the person has not approved the sign-in yet |
| `forge_device_busy` | 429 | the caller holds 16 sign-ins or the process 256, each held until it is cancelled or a minute after its code expires; `Retry-After` 60 s |
| `forge_device_unsupported` | 400 | the forge offers no device sign-in here, or the app names no OAuth application |
| `forge_device_expired` | 410 | the sign-in expired |
| `forge_device_denied` | 409 | the person declined the sign-in |
| `forge_caps_insufficient` | 422 | the credential lacks a grant `Config.Require` names; `detail.missing` lists them |
| `forge_token_invalid` | 400 | the forge answered the token as not signed in |
| `forge_app_key_invalid` | 400 | the App key, its id or its installation was refused |
| `forge_unknown_product` | 400 | the address names no forge connect can connect |
| `forge_unreachable` | 502 | the forge did not answer |
| `forge_rate_limited` | 429 | the forge or a hold limits the credential's requests; `Retry-After` is the stated wait, at least 1 s |
| `forge_refused` | 422 | the forge refused a request the check needs; `reason` is forgeapi's code |
| `not_found` | 404 | no device sign-in of this caller has the handle |

A forge's refusal reaches the wire as connect's code with forgeapi's code as its `reason`, never the forge's own text.
