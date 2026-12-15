# connect fixture 1

Wire version\: `9e0c9d626491bfbe`

- [Shared concepts](#shared-concepts)
  - [The error envelope](#the-error-envelope)
  - [The wire version](#the-wire-version)
  - [Request ids](#request-ids)
  - [Request bodies](#request-bodies)
  - [Caching, waits and HTTP versions](#caching-waits-and-http-versions)
  - [How the TypeScript client reads an answer](#how-the-typescript-client-reads-an-answer)
- [Area `forge`](#area-forge)
  - [`POST /api/forges/check` forge.check](#post-apiforgescheck-forgecheck)
  - [`POST /api/forges/connect` forge.connect](#post-apiforgesconnect-forgeconnect)
  - [`DELETE /api/forges/{key}` forge.delete](#delete-apiforgeskey-forgedelete)
  - [`POST /api/forges/detect` forge.detect](#post-apiforgesdetect-forgedetect)
  - [`POST /api/forges/devices/begin` forge.device.begin](#post-apiforgesdevicesbegin-forgedevicebegin)
  - [`POST /api/forges/devices/{handle}/cancel` forge.device.cancel](#post-apiforgesdeviceshandlecancel-forgedevicecancel)
  - [`GET /api/forges/devices/{handle}/read` forge.device.read](#get-apiforgesdeviceshandleread-forgedeviceread)
- [Shapes](#shapes)
  - [Shape `CapsDetail`](#shape-capsdetail)
  - [Shape `CheckAnswer`](#shape-checkanswer)
  - [Shape `CheckResult`](#shape-checkresult)
  - [Shape `Conn`](#shape-conn)
  - [Shape `DetectRequest_Conn`](#shape-detectrequest_conn)
  - [Shape `DetectResult`](#shape-detectresult)
  - [Shape `DeviceResult`](#shape-deviceresult)
  - [Shape `DeviceStatus`](#shape-devicestatus)
  - [Shape `DraftRequest_Conn`](#shape-draftrequest_conn)
  - [Shape `Envelope.connection_invalid`](#shape-envelopeconnection_invalid)
  - [Shape `Envelope.forge_caps_insufficient`](#shape-envelopeforge_caps_insufficient)
  - [Shape `Envelope.forge_refused`](#shape-envelopeforge_refused)
  - [Shape `EnvelopeField`](#shape-envelopefield)
  - [Shape `EnvelopeRange`](#shape-enveloperange)
  - [Shape `Evidence`](#shape-evidence)
  - [Shape `EvidenceSource`](#shape-evidencesource)
  - [Shape `Family`](#shape-family)
  - [Shape `Owner`](#shape-owner)
  - [Shape `OwnerKind`](#shape-ownerkind)
  - [Shape `ProbeRequest`](#shape-proberequest)
  - [Shape `Product`](#shape-product)
  - [Shape `RangeUnit`](#shape-rangeunit)
  - [Shape `RemoveResult`](#shape-removeresult)
  - [Shape `SaveRequest_Conn`](#shape-saverequest_conn)
  - [Shape `SaveResult`](#shape-saveresult)
  - [Shape `StartRequest_Conn`](#shape-startrequest_conn)
  - [Shape `Support`](#shape-support)
  - [Shape `SupportEntry`](#shape-supportentry)
  - [Shape `TokenKind`](#shape-tokenkind)
  - [Shape `TokenResult`](#shape-tokenresult)
  - [Shape `Upstream`](#shape-upstream)

## Shared concepts

### The error envelope

Every refusal is one JSON object of at most 65,536 bytes (`MaxEnvelopeBytes` in Go, `MAX_ENVELOPE_BYTES` in TypeScript), decoded from its bytes by the same rules in Go (`DecodeEnvelope`) and TypeScript (`decodeEnvelope`)\: UTF-8 text with no byte order mark, nested at most 10,000 deep, naming no member twice in any object ([RFC 7493](https://www.rfc-editor.org/rfc/rfc7493) section 2.3), and each integer member written as that integer, so `1.00000000000000001` is no `retry_after_ms`. A reader reads an error body to that budget at most and treats a longer one as a failed read; the binder cuts a refusal's `fields` to fit it. The budget is apart from any download limit.

Its members are\:

- `code`\: required, one or more lowercase ASCII letters, digits and `_`.
- `message`\: required, at most 4 KiB.
- `remediation`\: required, at most 4 KiB.
- `request_id`\: required, this request's id, except that a replayed answer keeps the first request's.
- `reason`\: optional, the same grammar as `code`, at most 64 bytes.
- `fields`\: optional, at most 100 entries of `path`, `code`, `message` and, only on code `range`, `range`\: `of` (`value`, `characters`, `bytes` or `items`) with optional `min` and `max`, integers within ±(2^53 - 1) and `min` at most `max`. The writer writes a `path` in errcode's grammar (dotted members, each an ASCII letter then letters, digits and `_` in the case the row declares, each with optional `[...]` elements of 1 to 128 bytes), a `code` that is one of errcode's eight field codes or a code of the row's union, and the `message` itself\: one fixed sentence per field code, or the row code's remediation.
- `retry_after_ms`\: optional, an integer from 0 to 2^53 - 1; `idempotency_in_flight` always carries it.
- `upstream`\: optional, `service` in the same grammar, `status` from 100 to 599, `message` at most 512 bytes.
- `detail`\: optional, the code's typed detail\: a JSON object with at most 100 members per object and 100 items per array, nested at most 8 deep (the detail itself is 1), at most 4 KiB as RFC 8785 encodes it, and every string, member names included, one line of at most 512 bytes.

A member present as `null` breaks its rule, and an unknown member is ignored. `internal_error` carries the message `internal error` and nothing else. A fault before a row's handler was called (a store lookup that panicked, a wiring bug, a reader's panic) answers `internal_not_run` (500, `no_effect`) instead, so `internal_error` always means the request may have run. A code answered before the binder read a `Keyed` row's idempotency slot carries `pre_lookup` beside `no_effect` in the document's `x-error-codes`\: it reports nothing about the key, so a resend under the same key may run. Until the binder reads the slot, a code without `pre_lookup` answers `internal_not_run`, and a row's own code is never `pre_lookup`. `upstream.message` is another service's text\: no code or remediation depends on it.

`outcome_unknown` (502) answers a write whose effect is not known\: it may have run, so the person reads its result before sending it again. A row's union holds it exactly when the row can answer it. On a `Keyed` row the binder answers it to a run whose outcome the store does not establish, and a resend under the key replays the record that run committed or runs once more; it is httpwire's own code, never kept from a handler. Whether a `Keyed` client resends under the same `Idempotency-Key` is the client's choice. Any other write answers it through an `Owners` mapping that sends a store's unknown-commit error to it. A row that records an outside write's state answers a success naming that state, never `outcome_unknown`.

`action_unresolved` (409, `no_effect`) is a handler's refusal of a press while an earlier act on the same object has no settled outcome (app API layer guide 4.7); httpwire never answers it on its own. Its detail, `ActionUnresolved` in Go, carries `action_id`, the row that holds that act's state, and `since`, the time of the press it waits on. The code has no fixed delay\: an answer carries `retry_after_ms` and `Retry-After` when the handler sets `Error.RetryAfter` to the time left in the act's bound. An app's catalog set may give it other words but not another detail type. A `Keyed` row's handler that answers it keeps it, so a resend under the key replays it.

### The wire version

Every answer carries `Wire-Version`, whatever a handler set. A write may send it too\: a write that names another one answers `wire_mismatch` (409), and so does a `Keyed` write naming none; any other request naming none passes. The binder answers `wire_mismatch` before any handler, so a client reads it as a refusal with `no_effect` and `pre_lookup` whatever the document says; any other answer to a write under another version is unknown to it.

The wire version is the first 16 lowercase hex characters of the SHA-256 of the committed document's bytes. Any edit to them moves it, a description's or the layout's included, so a docs-only release makes an open client reload once.

### Request ids

`X-Request-Id` goes both ways. An answer's id is the context's id, else a valid inbound one, else a fresh one; a `Keyed` row's request always gets a fresh one, never the inbound one. Every answer carries this request's id, whatever a handler set, and a refusal's `request_id` is the same id, except that a replayed answer keeps the first request's.

### Request bodies

A row takes no request body, a JSON body or a bytes body of the media types its operation's `requestBody` lists. A bytes body is required\: an empty one answers `bad_body` (400) before the handler runs. One sent as another media type, or with two `Content-Type` field lines, answers `unsupported_media_type` (415); one declaring a length over the row's cap answers `body_too_large` (413) before the handler runs, and one that passes the cap while the handler reads it `upload_over_cap` (413, which may have run).

A JSON body is sent with `Content-Type: application/json` (a charset, if given, is `utf-8`); anything else answers `unsupported_media_type` (415). It must be one JSON value of UTF-8 text naming no member twice ([RFC 8259](https://www.rfc-editor.org/rfc/rfc8259) sections 4 and 8\: an unpaired surrogate escape is refused too), else `bad_body`; a Unicode noncharacter, literal or escaped, is admitted as sent. It is then decoded into the row's type, which admits no member the type does not declare, and a refusal there answers `invalid_body` (400). A path value outside its type answers `invalid_path` (404).

### Caching, waits and HTTP versions

Every answer carries `Cache-Control: no-store`, refusals, replays and bodiless answers included, whatever a handler set.

A refusal that carries a wait carries `Retry-After` in whole seconds, rounded up; the envelope's `retry_after_ms` gives the exact wait. A code whose catalog entry has a delay always carries that one\: 5 seconds for `store_unavailable`, `accounts_unavailable` and `sealing_key_unavailable`, 60 for `idempotency_store_full`.

A row may also take request headers of its own, each an `in: header` parameter of its operation. A header name matches in any case. Each takes one value, and a required one missing, one sent twice, or a value outside its schema answers `bad_header` (400) with no `fields`, since a header name is never a field path. No row takes `Wire-Version`, `Account-Expect`, `X-Request-Id`, `Idempotency-Key`, `If-Match`, `If-None-Match`, a credential, body framing or connection header, or the client version header as its own.

A `Raw` row answers over HTTP/1.1 or HTTP/2 only\: an HTTP/1.0 request to one answers `http11_required` (426, `no_effect` and `pre_lookup`) with `Upgrade: HTTP/1.1` and `Connection: Upgrade, close`, since HTTP/1.0 reads a closed connection as the answer's end and a cut download would read as whole. Every other row serves HTTP/1.0.

### How the TypeScript client reads an answer

`clientRequest` answers by the first of these rules that applies, and a failure is returned, never thrown.

#### Rule 1

`invalid`, with nothing sent\: an `undefined` spec; a spec whose method and path, as URL parsing resolves it with its dot segments, do not match its `route` (a HEAD matches its GET row's route, each `{name}` one non-empty segment, the path on the page's origin without userinfo); an `answers` status outside 2xx, `ifNoneMatch` on a method other than GET, a header `Headers` refuses, one named twice in any case, or one the transport sets; `replay` on a GET or HEAD, beside `setsAccount` or `ifNoneMatch`, or with a bytes body or answer; a spec with `replay` and no `opts.key` or one that is not 22 to 255 base64url characters, or without `replay` and with an `opts.key`; a `wire` that is not 16 lowercase hex digits; and an `opts.expect` that is no sf-string.

#### Rule 2

`network`, `timeout`, `cancelled`\: `network` and `timeout` mean no answer arrived; `cancelled` is the caller's signal firing, or an answer discarded because the signed-in account changed during the call (any answer to a read, or a write's 2xx or 3xx). `sent` is false only when the signal or the timeout had already fired before `fetch` was called; on a write, `sent: true` leaves the outcome unknown.

#### Rule 3

A redirect, either the browser's opaque one (the status-0 answer with no headers that is all `redirect: "manual"` lets a script see) or the 301, 302, 303, 307 or 308 itself in a runtime that does not filter it, such as Node\: `unexpected`, status 0.

#### Rule 4

Authority, before any success, 304 or envelope. Rules 5 to 7 read only an answer carrying a well-formed `Wire-Version`, which on a write must equal the spec's `wire` it sent. An answer with none, a malformed one, two combined (`a, b`), or on a write one other than the spec's `wire`, is `unexpected` with its status, a 304 or an envelope included. The one exception is a write's JSON 409 under another well-formed version whose envelope's code is `wire_mismatch`\: the binder answers it before any handler under every version, so it is `http` and the write ran nothing. A well-formed other version on a GET or HEAD is accepted and tells the page a new API version is out.

#### Rule 5

304 to a spec carrying `ifNoneMatch` (sent as `If-None-Match`)\: `{ok: true, status: 304, notModified: true, headers}`, before any success check or body read. A 304 to any other spec is `decode`.

#### Rule 6

A 2xx in `spec.answers`\: its body is decoded with `decode(body, response.status)`, read as `answers` declares for that status\: a `Blob` for `bytes`, the parsed JSON for `json`, `undefined` for `none`, which must be empty. A `types` entry carries no parameters, and the transport compares a media type by type and subtype alone. JSON is read as UTF-8 with a fatal decoder and refused when it names a member twice or holds a number token that rounds onto an integer it does not spell (`9007199254740993`). A wrong media type or a `decode` that throws is `decode`.

#### Rule 7

A 4xx or 5xx envelope\: `http` when `spec.codes` lists its code and `refused` otherwise, keeping its status, code and envelope. An `http` result also carries the envelope's `upstream` and `detail` when the envelope has them, and never invents one it lacks.

#### Rule 8

Any other 4xx or 5xx\: `unexpected`, with its status.

#### Rule 9

Anything else, such as an undeclared 2xx or a 300\: `decode`.

#### Body reads that fail

A body read that fails after the headers, under rule 6 or 7, is `truncated`, or `cancelled` or `timeout` when the caller's signal or the timeout aborted it.

## Area `forge`

Connects a forge account\: detects the forge, runs a device sign-in, checks what a credential can do, and saves or removes the connection.

### `POST /api/forges/check` forge.check

Check a connection's credential

Reads what the draft's credential can do at its destination\: the account's owners, every grant key's verdict, the probe's reach and permissions and the consumer's own checks, with the check\_ticket forge.connect takes back. A draft keeping a saved secret at another destination is the person action secret\_retarget.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; never by an API key. Actions\: `secret_retarget`.

Adapter\: `connect`

Request body\: JSON [`DraftRequest_Conn`](#shape-draftrequest_conn)

Parameters of forge.check

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of forge.check

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`CheckResult`](#shape-checkresult) |

Reasons of forge.check

| Code | Reasons |
| --- | --- |
| `connection_invalid` | , and reasons not listed here |
| `forge_app_key_invalid` | , and reasons not listed here |
| `forge_device_denied` | , and reasons not listed here |
| `forge_device_expired` | , and reasons not listed here |
| `forge_rate_limited` | , and reasons not listed here |
| `forge_refused` | , and reasons not listed here |
| `forge_token_invalid` | , and reasons not listed here |
| `forge_unknown_product` | , and reasons not listed here |
| `forge_unreachable` | , and reasons not listed here |
| `reconnect_required` | , and reasons not listed here |

Errors of forge.check

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `forge_app_key_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Fix the App key, its App id or its installation, then check it again. |
| 400 | `forge_token_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Use a token the forge accepts\: this one was refused as not signed in. |
| 400 | `forge_unknown_product` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check the address\: it names no forge this app can connect. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `connection_forbidden` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Ask an account that may change the app's forge connections to make this change. |
| 403 | `forge_device_denied` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Start the sign-in again and approve it on the forge. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 403 | `person_required` | yes | yes | | [the error envelope](#the-error-envelope) | Do this from a signed-in session; an API key cannot. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `connection_busy` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The connection's token is being refreshed; send the request again after the Retry-After delay. |
| 409 | `connection_changed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Read the connection again, check it, then save or remove it. |
| 409 | `forge_device_pending` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Approve the sign-in on the forge, then send the request again. |
| 409 | `grant_consumed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Read the connection\: an earlier request saved this sign-in. |
| 409 | `reconnect_required` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Connect the forge account again\: its saved credential can no longer be used. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 410 | `forge_device_expired` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Start the sign-in again. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `connection_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Fix the connection the reason names, then check it again. |
| 422 | `forge_refused` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge refused the request the reason names; fix the credential's access, then check it again. |
| 429 | `forge_rate_limited` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge limits this credential's requests; send the request again after the Retry-After delay. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `forge_unreachable` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check that the forge is reachable from the app, then send the request again. |
| 503 | `store_failed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Nothing was written\: restart the app if its credential store was lost or closed, or remove connections if the store is full. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/forges/connect` forge.connect

Save a checked connection

Checks the draft again and saves it with its settings where the key still holds what forge.check saw, answering the saved connection's version. The check\_ticket is the precondition\: a connection changed since the check answers connection\_changed with nothing sent or written, and a save whose answer was lost answers the same version when sent again.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; never by an API key. Actions\: `secret_retarget`.

Adapter\: `connect`

Request body\: JSON [`SaveRequest_Conn`](#shape-saverequest_conn)

Parameters of forge.connect

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of forge.connect

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SaveResult`](#shape-saveresult) |

Reasons of forge.connect

| Code | Reasons |
| --- | --- |
| `connection_invalid` | , and reasons not listed here |
| `forge_app_key_invalid` | , and reasons not listed here |
| `forge_device_denied` | , and reasons not listed here |
| `forge_device_expired` | , and reasons not listed here |
| `forge_rate_limited` | , and reasons not listed here |
| `forge_refused` | , and reasons not listed here |
| `forge_token_invalid` | , and reasons not listed here |
| `forge_unknown_product` | , and reasons not listed here |
| `forge_unreachable` | , and reasons not listed here |
| `reconnect_required` | , and reasons not listed here |

Errors of forge.connect

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `forge_app_key_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Fix the App key, its App id or its installation, then check it again. |
| 400 | `forge_token_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Use a token the forge accepts\: this one was refused as not signed in. |
| 400 | `forge_unknown_product` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check the address\: it names no forge this app can connect. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `connection_forbidden` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Ask an account that may change the app's forge connections to make this change. |
| 403 | `forge_device_denied` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Start the sign-in again and approve it on the forge. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 403 | `person_required` | yes | yes | | [the error envelope](#the-error-envelope) | Do this from a signed-in session; an API key cannot. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `connection_busy` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The connection's token is being refreshed; send the request again after the Retry-After delay. |
| 409 | `connection_changed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Read the connection again, check it, then save or remove it. |
| 409 | `forge_device_pending` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Approve the sign-in on the forge, then send the request again. |
| 409 | `grant_consumed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Read the connection\: an earlier request saved this sign-in. |
| 409 | `reconnect_required` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Connect the forge account again\: its saved credential can no longer be used. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 410 | `forge_device_expired` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Start the sign-in again. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `connection_invalid` | yes | no | `connect` | [`Envelope.connection_invalid`](#shape-envelopeconnection_invalid) | Fix the connection the reason names, then check it again. |
| 422 | `forge_caps_insufficient` | yes | no | `connect` | [`Envelope.forge_caps_insufficient`](#shape-envelopeforge_caps_insufficient) | Use a credential that holds the grants the detail names. |
| 422 | `forge_refused` | yes | no | `connect` | [`Envelope.forge_refused`](#shape-envelopeforge_refused) | The forge refused the request the reason names; fix the credential's access, then check it again. |
| 429 | `forge_rate_limited` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge limits this credential's requests; send the request again after the Retry-After delay. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `forge_unreachable` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check that the forge is reachable from the app, then send the request again. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The request may have run. Read its result before you send it again. |
| 503 | `store_failed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Nothing was written\: restart the app if its credential store was lost or closed, or remove connections if the store is full. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `DELETE /api/forges/{key}` forge.delete

Remove a connection

Removes the connection where it is still at the version the person confirmed, then asks the forge, once, to end its token; revoked says whether it did. A version the key no longer holds answers connection\_changed with nothing removed, and a removal already done answers success.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Adapter\: `connect`

Parameters of forge.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `key` | path | yes | string | `1` to `256` bytes | |
| `version` | query | yes | string | exactly `43` bytes | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of forge.delete

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`RemoveResult`](#shape-removeresult) |

Reasons of forge.delete

| Code | Reasons |
| --- | --- |
| `connection_invalid` | , and reasons not listed here |

Errors of forge.delete

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `bad_query` | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `connection_forbidden` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Ask an account that may change the app's forge connections to make this change. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `connection_changed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Read the connection again, check it, then save or remove it. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 422 | `connection_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Fix the connection the reason names, then check it again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The request may have run. Read its result before you send it again. |
| 503 | `store_failed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Nothing was written\: restart the app if its credential store was lost or closed, or remove connections if the store is full. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/forges/detect` forge.detect

Detect a forge

Reads, anonymously, which forge the connection's web base names, and answers its family, product, version and bases. A connection carrying a header, client certificate or proxy login is refused connection\_invalid with nothing sent\: check it instead.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Adapter\: `connect`

Request body\: JSON [`DetectRequest_Conn`](#shape-detectrequest_conn)

Parameters of forge.detect

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of forge.detect

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DetectResult`](#shape-detectresult) |

Reasons of forge.detect

| Code | Reasons |
| --- | --- |
| `connection_invalid` | , and reasons not listed here |
| `forge_rate_limited` | , and reasons not listed here |
| `forge_refused` | , and reasons not listed here |
| `forge_unknown_product` | , and reasons not listed here |
| `forge_unreachable` | , and reasons not listed here |

Errors of forge.detect

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `forge_unknown_product` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check the address\: it names no forge this app can connect. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `connection_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Fix the connection the reason names, then check it again. |
| 422 | `forge_refused` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge refused the request the reason names; fix the credential's access, then check it again. |
| 429 | `forge_rate_limited` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge limits this credential's requests; send the request again after the Retry-After delay. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `forge_unreachable` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check that the forge is reachable from the app, then send the request again. |

### `POST /api/forges/devices/begin` forge.device.begin

Start a device sign-in

Starts an OAuth device sign-in for the draft's key and destination and answers its handle, the user code and the page the person approves it on. The server polls the forge; forge.device.read reads how far it got, and forge.check and forge.connect take the handle as the draft's device.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; never by an API key. Actions\: `secret_retarget`.

Adapter\: `connect`

Request body\: JSON [`StartRequest_Conn`](#shape-startrequest_conn)

Parameters of forge.device.begin

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of forge.device.begin

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DeviceResult`](#shape-deviceresult) |

Reasons of forge.device.begin

| Code | Reasons |
| --- | --- |
| `connection_invalid` | , and reasons not listed here |
| `forge_device_unsupported` | , and reasons not listed here |
| `forge_rate_limited` | , and reasons not listed here |
| `forge_refused` | , and reasons not listed here |
| `forge_unknown_product` | , and reasons not listed here |
| `forge_unreachable` | , and reasons not listed here |
| `reconnect_required` | , and reasons not listed here |

Errors of forge.device.begin

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `forge_device_unsupported` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Connect this forge with a token\: it offers no device sign-in here. |
| 400 | `forge_unknown_product` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check the address\: it names no forge this app can connect. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `connection_forbidden` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Ask an account that may change the app's forge connections to make this change. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 403 | `person_required` | yes | yes | | [the error envelope](#the-error-envelope) | Do this from a signed-in session; an API key cannot. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `connection_changed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Read the connection again, check it, then save or remove it. |
| 409 | `reconnect_required` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Connect the forge account again\: its saved credential can no longer be used. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `connection_invalid` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Fix the connection the reason names, then check it again. |
| 422 | `forge_refused` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge refused the request the reason names; fix the credential's access, then check it again. |
| 429 | `forge_device_busy` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Finish a sign-in in progress, or wait for one to expire, then start another. |
| 429 | `forge_rate_limited` | yes | no | `connect` | [the error envelope](#the-error-envelope) | The forge limits this credential's requests; send the request again after the Retry-After delay. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `forge_unreachable` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Check that the forge is reachable from the app, then send the request again. |
| 503 | `store_failed` | yes | no | `connect` | [the error envelope](#the-error-envelope) | Nothing was written\: restart the app if its credential store was lost or closed, or remove connections if the store is full. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/forges/devices/{handle}/cancel` forge.device.cancel

Cancel a device sign-in

Ends the caller's device sign-in whatever its state and frees its place at once, sending nothing to the forge; a grant the person approves after it is handed to nobody. A handle another caller started, one already cancelled, or one that ended and was swept answers not\_found.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Adapter\: `connect`

Parameters of forge.device.cancel

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `handle` | path | yes | string | `1` to `64` bytes | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of forge.device.cancel

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of forge.device.cancel

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |

### `GET /api/forges/devices/{handle}/read` forge.device.read

Read a device sign-in

Answers how far the caller's device sign-in got, sending nothing to the forge. A handle another caller started, or one that ended and was swept, answers not\_found.

Access\: an API key with scope `admin`

Credentials\: `session` (header `X-Session`) with scope `admin` or `key` (header `X-Key`) with scope `admin`

Adapter\: `connect`

Parameters of forge.device.read

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `handle` | path | yes | string | `1` to `64` bytes | |

Answers of forge.device.read

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DeviceResult`](#shape-deviceresult) |

Errors of forge.device.read

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, then resend the request. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Use one of the server's configured host names. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |

## Shapes

### Shape `CapsDetail`

An answer may carry members not listed here; a client ignores them.

Members of CapsDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `missing` | array of string or null | yes | |

### Shape `CheckAnswer`

An answer may carry members not listed here; a client ignores them.

Members of CheckAnswer

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `check` | string | yes | |
| `value` | any JSON value | yes | |

### Shape `CheckResult`

An answer may carry members not listed here; a client ignores them.

Members of CheckResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `check_ticket` | string | yes | |
| `checks` | array of [`CheckAnswer`](#shape-checkanswer) or null | yes | |
| `credential` | [`TokenKind`](#shape-tokenkind) | yes | |
| `grant` | array of [`SupportEntry`](#shape-supportentry) or null | yes | |
| `owners` | array of [`Owner`](#shape-owner) or null | yes | |
| `owners_partial` | boolean | yes | |
| `permissions` | array of [`SupportEntry`](#shape-supportentry) or null | yes | |
| `reach` | [`SupportEntry`](#shape-supportentry) | no | |
| `token` | [`TokenResult`](#shape-tokenresult) | no | |

### Shape `Conn`

A member not listed here is refused.

Members of Conn

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `family` | [`Family`](#shape-family) | yes | |
| `keep_token` | boolean | no | |
| `note` | string | no | at most `256` bytes |
| `web_base_url` | string | yes | `1` to `2048` bytes |

### Shape `DetectRequest_Conn`

A member not listed here is refused.

Members of DetectRequest\_Conn

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `connection` | [`Conn`](#shape-conn) | yes | |

### Shape `DetectResult`

An answer may carry members not listed here; a client ignores them.

Members of DetectResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `api_base_url` | string | yes | |
| `family` | [`Family`](#shape-family) | yes | |
| `product` | [`Product`](#shape-product) | yes | |
| `version` | string | yes | |
| `web_base_url` | string | yes | |

### Shape `DeviceResult`

An answer may carry members not listed here; a client ignores them.

Members of DeviceResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ended` | string | no | |
| `expires_at` | string | yes | format `"date-time"` |
| `handle` | string | yes | |
| `interval_ms` | integer | yes | `0` to `9007199254740991` |
| `state` | [`DeviceStatus`](#shape-devicestatus) | yes | |
| `user_code` | string | yes | |
| `verification_uri` | string | yes | |
| `verification_uri_complete` | string | no | |
| `version` | string | no | exactly `43` bytes |

### Shape `DeviceStatus`

Type\: one of `"polling"`, `"granted"`, `"saved"`, `"ended"`

### Shape `DraftRequest_Conn`

A member not listed here is refused.

Members of DraftRequest\_Conn

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `connection` | [`Conn`](#shape-conn) | yes | |
| `device` | string | no | `1` to `64` bytes |
| `key` | string | yes | `1` to `256` bytes |
| `probe` | [`ProbeRequest`](#shape-proberequest) | no | |
| `token` | string | no | `1` to `8192` bytes |

### Shape `Envelope.connection_invalid`

An answer may carry members not listed here; a client ignores them.

Members of Envelope.connection\_invalid

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"connection_invalid"` | yes | |
| `detail` | never sent | no | |
| `fields` | array of [`EnvelopeField`](#shape-envelopefield) | no | |
| `message` | string | yes | |
| `reason` | string | no | |
| `remediation` | string | yes | |
| `request_id` | string | yes | |
| `retry_after_ms` | integer | no | `0` to `9007199254740991` |
| `upstream` | [`Upstream`](#shape-upstream) | no | |

### Shape `Envelope.forge_caps_insufficient`

An answer may carry members not listed here; a client ignores them.

Members of Envelope.forge\_caps\_insufficient

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"forge_caps_insufficient"` | yes | |
| `detail` | [`CapsDetail`](#shape-capsdetail) | no | |
| `fields` | array of [`EnvelopeField`](#shape-envelopefield) | no | |
| `message` | string | yes | |
| `reason` | string | no | |
| `remediation` | string | yes | |
| `request_id` | string | yes | |
| `retry_after_ms` | integer | no | `0` to `9007199254740991` |
| `upstream` | [`Upstream`](#shape-upstream) | no | |

### Shape `Envelope.forge_refused`

An answer may carry members not listed here; a client ignores them.

Members of Envelope.forge\_refused

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"forge_refused"` | yes | |
| `detail` | never sent | no | |
| `fields` | array of [`EnvelopeField`](#shape-envelopefield) | no | |
| `message` | string | yes | |
| `reason` | string | no | |
| `remediation` | string | yes | |
| `request_id` | string | yes | |
| `retry_after_ms` | integer | no | `0` to `9007199254740991` |
| `upstream` | [`Upstream`](#shape-upstream) | no | |

### Shape `EnvelopeField`

An answer may carry members not listed here; a client ignores them.

Members of EnvelopeField

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `message` | string | yes | |
| `path` | string | yes | |
| `range` | [`EnvelopeRange`](#shape-enveloperange) | no | |

### Shape `EnvelopeRange`

An answer may carry members not listed here; a client ignores them.

Members of EnvelopeRange

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `max` | integer | no | `-9007199254740991` to `9007199254740991` |
| `min` | integer | no | `-9007199254740991` to `9007199254740991` |
| `of` | [`RangeUnit`](#shape-rangeunit) | yes | |

### Shape `Evidence`

An answer may carry members not listed here; a client ignores them.

Members of Evidence

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `detail` | string | yes | |
| `floor` | string | yes | |
| `needs` | array of string or null | yes | |
| `source` | [`EvidenceSource`](#shape-evidencesource) | yes | |

### Shape `EvidenceSource`

Type\: one of `"unknown"`, `"default"`, `"metadata"`, `"probe"`, `"response-body"`, `"response-header"`, `"swagger"`, `"version"`

### Shape `Family`

Type\: one of `"unknown"`, `"github"`, `"gitlab"`, `"gitea"`

### Shape `Owner`

An answer may carry members not listed here; a client ignores them.

Members of Owner

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `forge_id` | integer | yes | `0` to `9007199254740991` |
| `kind` | [`OwnerKind`](#shape-ownerkind) | yes | |
| `login` | string | yes | |
| `web_url` | string | yes | |

### Shape `OwnerKind`

Type\: one of `"unknown"`, `"user"`, `"org"`

### Shape `ProbeRequest`

A member not listed here is refused.

Members of ProbeRequest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `needs` | array of string or null | no | `0` to `32` items |
| `owner` | string | yes | `1` to `255` bytes |

### Shape `Product`

Type\: one of `"unknown"`, `"github.com"`, `"ghes"`, `"gitlab"`, `"gitea"`, `"forgejo"`

### Shape `RangeUnit`

Type\: one of `"value"`, `"characters"`, `"bytes"`, `"items"`

### Shape `RemoveResult`

An answer may carry members not listed here; a client ignores them.

Members of RemoveResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `revoked` | boolean | yes | |

### Shape `SaveRequest_Conn`

A member not listed here is refused.

Members of SaveRequest\_Conn

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `check_ticket` | string | yes | `1` to `2048` bytes |
| `connection` | [`Conn`](#shape-conn) | yes | |
| `device` | string | no | `1` to `64` bytes |
| `key` | string | yes | `1` to `256` bytes |
| `probe` | [`ProbeRequest`](#shape-proberequest) | no | |
| `token` | string | no | `1` to `8192` bytes |

### Shape `SaveResult`

An answer may carry members not listed here; a client ignores them.

Members of SaveResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `version` | string | yes | exactly `43` bytes |

### Shape `StartRequest_Conn`

A member not listed here is refused.

Members of StartRequest\_Conn

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `connection` | [`Conn`](#shape-conn) | yes | |
| `key` | string | yes | `1` to `256` bytes |

### Shape `Support`

Type\: one of `"unknown"`, `"yes"`, `"no"`

### Shape `SupportEntry`

An answer may carry members not listed here; a client ignores them.

Members of SupportEntry

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `evidence` | [`Evidence`](#shape-evidence) | yes | |
| `key` | string | yes | |
| `support` | [`Support`](#shape-support) | yes | |

### Shape `TokenKind`

Type\: one of `"unknown"`, `"classic"`, `"fine_grained"`, `"oauth"`, `"app_user"`, `"app_installation"`

### Shape `TokenResult`

An answer may carry members not listed here; a client ignores them.

Members of TokenResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `created_at` | string | yes | format `"date-time"` |
| `expires_at` | string or null | yes | |
| `last_used_at` | string or null | yes | format `"date-time"` |
| `last_used_ips` | array of string or null | yes | |

### Shape `Upstream`

An answer may carry members not listed here; a client ignores them.

Members of Upstream

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `message` | string | yes | |
| `service` | string | yes | |
| `status` | integer | no | `100` to `599` |

Generated by wiregen from the OpenAPI document; wire version `9e0c9d626491bfbe`.
