# Log lines

This page lists every line that forgeapi and its module `forgewire` write, for whoever reads an app's log or builds an alert on it. Each goes to the logger of its part, and to `slog.Default()` without one: a client's and a helper's from their own `WithLogger`, those of stored credentials from `creds.WithLogger`, and those of forgewire from `Config.Logger`. Pass all of them, or an alert on your own log misses some.

The message of a line is a name that never changes with the case. The field `detail` has a sentence where the name does not say it by itself. No line holds a token or a password. After a refused merge, `error` can quote the forge's sentence, in one line and with the connection's secrets taken out, and `value` can quote a word of an answer.

These fields mean the same on each line that has them:

- `family` is the kind of forge, and `instance` is its host. A request names the host it went to, which is `api.github.com` for github.com.
- `op` is the call, such as `ReadRepo`.
- `code` is the code of the refusal, and `kind` its kind, both as `Error` has them.
- `diag_id` is the id that the error of the same failure carries, where the call answers one, so you can find the line for a message that a person has seen.

## Requests

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `forgeapi.request.ended` | Debug. Info after a second attempt. Warn for a refusal or a failure | A request has ended, or a call was refused. One call can write several. A field that does not fit the case is left out or empty | `op`, `family`, `instance`, `transport`, `method`, `status`, `kind`, `code`, `diag_id`, `attempt`, `page`, `duration_ms`, `op_elapsed_ms`, `cache`, `upstream_request_id`, `error`, `cause`, `retried_on`, `content_type`, `body_bytes` |
| `forgeapi.value.unknown` | Warn | A forge sent a state, a role or another value of a fixed list that this version does not know | `family`, `field`, `value` |
| `forgeapi.http2.off` | Info | `GODEBUG` turns on Go's debug log for HTTP/2, which may print request headers, or nobody can tell whether it does, as outside Linux. The connection uses HTTP/1 then | `detail` |

The lines of a refused or failed dial come from [`ssrf`](https://github.com/cplieger/go/blob/main/ssrf/docs/transport.md) and begin with `ssrf.`.

## Stored credentials

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `forgeapi.renewal.ended` | Info. Warn where it failed for another reason than GitHub's rate limit | A token was renewed, or made for a GitHub App, or could not be. `state` says what the credential is worth now | `family`, `instance`, `state`, `status`, `failure`, and after a new installation `installation`, `found` |
| `forgeapi.renewal.dropped` | Warn | The connection was replaced or removed while its token was renewed, so the renewed one was not kept | `family`, `instance`, `detail` |
| `forgeapi.store.failed` | Warn | Your app's store did not read or save a credential | `op`, `family`, `code`, `diag_id` |
| `forgeapi.device_grant.refused` | Warn | The page where a person enters the code of a sign-in is not the one this forge has | `family`, `instance`, `failure` |

## The git credential helper

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `gitcred.input.refused` | Warn | git sent an attribute that the helper does not accept, or a wrong value of one | `attribute` |
| `gitcred.connections.unread` | Warn | The saved connections cannot be read | `code`, `diag_id` |
| `gitcred.path.missing` | Warn | A connection is saved under a path, and git sent none | `instance`, `detail` |
| `gitcred.owner.ambiguous` | Warn | Several connections are saved for one place | `instance`, `detail` |
| `gitcred.credential.declined` | Warn | git got no credential. After the reasons `reconnect_required` and `no_account`, connect again. After `unavailable`, try again | `family`, `instance`, `reason` |
| `gitcred.connection.kept` | Info | git asked to erase a credential, and the connection stays | `family`, `instance`, `detail` |

## forgewire

| Line | Level | When | Fields |
| --- | --- | --- | --- |
| `forgewire.connection.tested` | Info | Somebody tested a connection before saving it | `server`, `api_server` where it is another, `ok`, `code` |
| `forgewire.token.refused` | Warn | A saved token has ended or expired, so it was not used | `op`, `family`, `reason` |
| `forgewire.store.failed` | Warn | Your app's store did not read, save or remove a connection | `op`, `family`, `code`, `retryable`, `diag_id` |
| `forgewire.outcome.unknown` | Warn | Nobody can know whether a save or a removal was kept | `op`, `family`, `code`, `diag_id` |
| `forgewire.revoke.failed` | Warn | A token could not be ended at the forge when its connection was removed | `op`, `family`, `code`, `kind`, `diag_id` |
