# Log lines

This page lists every line that forgeapi and its module `forgewire` write, for whoever reads an app's log or builds an alert on it. The lines go to the logger you pass with `WithLogger`, and to `slog.Default()` without one.

The message of a line is a name that never changes with the case. The field `detail` has a sentence where the name does not say it by itself. No line holds a token, a password or the text of an answer.

These fields mean the same on each line that has them:

- `family` is the kind of forge, and `instance` is its host.
- `op` is the call, such as `ReadRepo`.
- `code` is the code of the refusal, and `kind` its kind, both as `Error` has them.
- `diag_id` is the id that the error of the same failure carries, so you can find the line for a message that a person has seen.

## Requests

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `forgeapi.request.ended` | Debug. Info after a second attempt. Warn for a refusal or a failure | Each call to a forge, once it has ended | `op`, `family`, `instance`, `transport`, `method`, `status`, `kind`, `code`, `diag_id`, `attempt`, `page`, `duration_ms`, `op_elapsed_ms`, `cache`, `upstream_request_id`, `error`, `cause`, `retried_on`, `content_type`, `body_bytes` |
| `forgeapi.value.unknown` | Warn | A forge sent a state, a role or another value of a fixed list that this version does not know | `family`, `field`, `value` |
| `forgeapi.http2.off` | Info | `GODEBUG` turns on Go's debug log for HTTP/2, which may print request headers, so the connection uses HTTP/1 | `detail` |

The lines of a refused or failed dial come from [`ssrf`](https://github.com/cplieger/go/blob/main/ssrf/docs/transport.md) and begin with `ssrf.`.

## Stored credentials

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `forgeapi.renewal.ended` | Info. Warn where no usable credential came of it | A token was renewed, or could not be | `family`, `instance`, `state`, `status`, `failure`, `installation`, `found` |
| `forgeapi.renewal.dropped` | Warn | The connection was replaced while its token was renewed, so the renewed one was not kept | `family`, `instance`, `detail` |
| `forgeapi.store.failed` | Warn | Your app's store did not answer | `op`, `family`, `code`, `diag_id` |
| `forgeapi.device_grant.refused` | Warn | The page where a person enters the code of a sign-in lies outside the forge | `family`, `instance`, `failure` |

## The git credential helper

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `gitcred.input.refused` | Warn | git sent an attribute that the helper does not accept | `attribute` |
| `gitcred.connections.unread` | Warn | The saved connections cannot be read | `code`, `diag_id` |
| `gitcred.path.missing` | Warn | A connection is saved under a path, and git sent none | `instance`, `detail` |
| `gitcred.owner.ambiguous` | Warn | Two connections are saved for one place | `instance`, `base_path`, `detail` |
| `gitcred.credential.declined` | Warn | The connection has no credential that git can use | `family`, `instance`, `reason` |
| `gitcred.connection.kept` | Info | git asked to erase a credential, and the connection stays | `family`, `instance`, `detail` |

## forgewire

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `forgewire.connection.tested` | Info | Somebody tested a connection before saving it | `server`, `api_server`, `ok`, `code` |
| `forgewire.token.refused` | Warn | A saved token has ended or expired, so it was not used | `op`, `family`, `reason` |
| `forgewire.store.failed` | Warn | Your app's store did not save or read a connection | `op`, `family`, `code`, `retryable`, `diag_id` |
| `forgewire.outcome.unknown` | Warn | Nobody can know whether a save was kept | `op`, `family`, `code`, `diag_id` |
| `forgewire.revoke.failed` | Warn | A token could not be ended at the forge when its connection was removed | `op`, `family`, `code`, `kind`, `diag_id` |
