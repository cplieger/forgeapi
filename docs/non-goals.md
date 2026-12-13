# Non-goals

This page lists what forgeapi leaves out on purpose, with the reason for each. Read it before you ask for one of these, or when you decide whether the library fits your tool.

## A generic request method

It would make every route the caller's business, which is the coupling this library exists to remove. No published price or capability could describe the call. Each operation has one method, with no per-product variant. An option selects what the operation answers, such as one owner's items, and never names a route.

## Routes you add to a client

A route cannot be added from outside this module. Every route forgeapi sends is a row in one table, with its price, its credential, its secret fields and what each product answers, and the published tables and the test suite are generated from that table. A route a consumer needs is added to forgeapi itself: to the base when GitHub, GitLab, Gitea and Forgejo all serve it, otherwise to the extension package of each forge that does. [Extensions](extensions.md) gives the rule.

## A vendor SDK behind any client

Each SDK's types would reach this library's signatures through the answers they return. That would put several other compatibility promises on this library's own. For the same reason, outside its tests forgeapi imports the modules it depends on only from packages under `internal/`. There are two exceptions. `masked.Secret` holds the secrets of `forgeapi.Connection`, the token `NewStaticSource` takes and the secrets of a stored record, so a consumer passes a secret on still masked. sealed's `*sealed.Sealer`, `ResealHook` and `ResealInput` appear in `creds`, because the credential store seals under the app's own key and joins the app's key rotation, and a copy of either would hand over the key or the hook's contract.

## Receiving webhooks

An inbound HTTP endpoint belongs to your server, not to a client. Nothing in this library listens.

## Git operations

Clone, fetch and push speak a different protocol to a different service. This library reads and writes the forge's own records.

## A "partly supported" status in the support matrix

A difference between products is per field, and it is stated on the field it affects. A matrix cell meaning "supported with a note" would state the same fact without being able to name which field it is about.

## Reading a proxy from the environment

The person connecting states a proxy on each connection. A proxy read from the environment would apply to every connection at once, and nothing in the connection would show where its traffic goes.

## A polling loop in the API

A polling cycle is one consumer's control flow. Putting it here would publish one tool's loop in an API that another tool could neither use nor remove.

## Changing security findings

forgeapi lists a repository's open security findings in two extension packages, which arrive in a later v3 dev tag: GitHub's code scanning (CodeQL and other tools), Dependabot and secret-scanning alerts in `github/security`, and GitLab's vulnerability findings in `gitlab/security`. It does not dismiss, reopen or resolve a finding, upload analysis results, or configure a scanner. Dismissing a finding is a judgement about the code, made where the code and the finding's history are shown, on the forge's own page.

## The OAuth authorization-code grant

It needs a redirect route, which belongs to your own server. A tool that runs it implements `CredentialSource` itself.

## An OAuth issuer's free text

An issuer's `error_description` and `error_uri` are optional human-readable text ([RFC 6749 §5.2](https://www.rfc-editor.org/rfc/rfc6749#section-5.2)) that the issuer, or anyone who answers in its place, writes. The library neither keeps nor renders them, so a log, a counter label or an error a person reads carries only the library's own words and the documented error member names.

## Revoking a GitHub, Forgejo or older Gitea token

GitHub's route that ends an OAuth token takes the OAuth application's client secret, which a device sign-in never holds, and a personal access token cannot end itself. The person revokes either in GitHub's settings. Forgejo deletes a token only under the account's password, never the token's own credentials (`routers/api/v1/api.go` and `routers/api/v1/permissions/req_basic_or_rev_proxy_auth.go` at v17.0.3), so the person deletes it in Forgejo's settings. Gitea serves `DELETE /token`, by which a token ends itself, from 1.27.0 (`routers/api/v1/api.go` at v1.27.0), so on an earlier release the person deletes the token in Gitea's settings. A GitLab device sign-in, a static GitLab token and a static Gitea token are revoked with `creds.RevokeRecord`.

## Registering a GitHub Actions runner

`github/actions` reads, relabels and deletes self-hosted runners, but does not mint the registration or remove token a runner registers or unregisters with, and does not generate a just-in-time runner configuration. Each is a credential for a runner: whoever holds it can put a machine into the repository's or organization's runner pool. Registering a runner is the job of GitHub's runner application and of a scale-set client such as `github.com/actions/scaleset`, which speak the protocol those credentials open; handing the credential out through this library would add a secret with no use of its own here.

## Creating, moving or deleting a repository

forgeapi edits, archives and unarchives a repository, but never creates, transfers or deletes one. A transfer or a deletion is hard to undo, no tool built on this library needs any of the three, and each would widen what a stolen token can do through it. Do them on the forge's own pages.
