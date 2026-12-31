# Non-goals

This page lists what forgeapi leaves out on purpose, with the reason for each. Read it before you ask for one of these, or when you decide whether the library fits your tool.

## A generic request method

It would make every route the caller's business, which is the coupling this library exists to remove. No published price or capability could describe the call. Each operation has one method, with no per-product variant. An option selects what the operation answers, such as one owner's items, and never names a route.

## Routes you add to a client

A route cannot be added from outside this module. Every route forgeapi sends is a row in one table, with its price, its credential, its secret fields and what each product answers, and the published tables and the test suite are generated from that table. A route a consumer needs is added to forgeapi itself: to the base when GitHub, GitLab, Gitea and Forgejo all serve it, otherwise to the extension package of each forge that does. [Extensions](extensions.md) gives the rule.

## A vendor SDK behind any client

Each SDK's types would reach this library's signatures through the answers they return. That would put several other compatibility promises on this library's own. For the same reason, outside its tests forgeapi imports the modules it depends on only from packages under `internal/`. The one exception is `masked.Secret`. It holds the secrets of `forgeapi.Connection`, the token `NewStaticSource` takes and the secrets of a stored record, so a consumer passes a secret on still masked.

## Receiving webhooks

An inbound HTTP endpoint belongs to your server, not to a client. Nothing in this library listens.

## Git operations

Clone, fetch and push speak a different protocol to a different service. This library reads and writes the forge's own records.

## A "partly supported" status in the support matrix

A difference between products is per field, and it is stated on the field it affects. A matrix cell meaning "supported with a note" would state the same fact without being able to name which field it is about.

## Reading a proxy from the environment

A library that reads the environment does so behind its app's back. The app reads `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` itself and hands them over with `WithProxy`, or the person who connects states a proxy on the connection.

## A polling loop in the API

A polling cycle is one consumer's control flow. Putting it here would publish one tool's loop in an API that another tool could neither use nor remove.

## Uploading analysis results or configuring a scanner

`github/security` and `gitlab/security` read a repository's security findings and change a finding's state, and `github/security` also its assignees and a secret's validity. Neither uploads analysis results, such as a SARIF file, or turns on or configures a scanner. An upload states what the code contains, which the tool that analysed it produces, and a scanner's setup belongs to the repository's own settings.

## Verifying an attestation

`github/attestations` answers each bundle as GitHub keeps it and does not check it. What a valid bundle must say depends on your tool: which repository may have signed, by which workflow, and which certificate authority you trust. A library that answered "verified" would decide that for you.

## The OAuth authorization-code grant

It needs a redirect route, which belongs to your own server. A tool that runs it implements `CredentialSource` itself.

## An OAuth issuer's free text

An issuer's `error_description` and `error_uri` are optional human-readable text ([RFC 6749 §5.2](https://www.rfc-editor.org/rfc/rfc6749#section-5.2)) that the issuer, or anyone who answers in its place, writes. The library neither keeps nor renders them, so a log, a counter label or an error a person reads carries only the library's own words and the documented error member names.

## Revoking a GitHub, Forgejo or older Gitea token

GitHub's route that ends an OAuth token takes the OAuth application's client secret, which a device sign-in never holds, and a personal access token cannot end itself. The person revokes either in GitHub's settings. Forgejo deletes a token only under the account's password, never the token's own credentials (`routers/api/v1/api.go` and `routers/api/v1/permissions/req_basic_or_rev_proxy_auth.go` at v17.0.3), so the person deletes it in Forgejo's settings. Gitea serves `DELETE /token`, by which a token ends itself, from 1.27.0 (`routers/api/v1/api.go` at v1.27.0), so on an earlier release the person deletes the token in Gitea's settings. A GitLab device sign-in, a static GitLab token and a static Gitea token are revoked with `creds.RevokeRecord`.

## Registering a GitHub Actions runner

`github/actions` reads, relabels and deletes self-hosted runners, but does not mint the registration or remove token a runner registers or unregisters with, and does not generate a just-in-time runner configuration. Each is a credential for a runner: whoever holds it can put a machine into the repository's or organization's runner pool. Registering a runner is the job of GitHub's runner application and of a scale-set client such as `github.com/actions/scaleset`, which speak the protocol those credentials open; handing the credential out through this library would add a secret with no use of its own here.

## Reading a Gitea or Forgejo merge schedule

On Gitea and Forgejo, `ActionState.AutoMergeArmed` and `MergeStatus.AutoMergeArmed` answer `SupportUnknown`. No pull request read answers whether a merge is scheduled for when its checks pass. Both forges show a schedule only in the issue timeline, which a token needs the issue scope to read, a scope reading a pull request does not need (`routers/api/v1/api.go:1597` and `:1673` at Gitea v1.27.3, `:1681` and `:1760` at v28.4.0, `:1183` and `:1256` at Forgejo v17.0.3). Both can also end a schedule with no timeline entry: Forgejo deletes it before the merge it starts, so a merge that fails leaves the pull request open with no schedule (`services/automerge/automerge.go:230-240` at v17.0.3), and Gitea 28 deletes it when it finds the pull request closed (`services/automerge/automerge.go:132-141` at v28.4.0). A read of the timeline would answer yes while no schedule stands. `MergePR` still answers an arm asked of a pull request whose schedule already stands as `MergeArmed` with `Attributed` false.

## Creating, moving or deleting a repository

forgeapi edits, archives and unarchives a repository, but never creates, transfers or deletes one. A transfer or a deletion is hard to undo, no tool built on this library needs any of the three, and each would widen what a stolen token can do through it. Do them on the forge's own pages.
