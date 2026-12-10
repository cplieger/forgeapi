# Non-goals

This page lists what forgeapi leaves out on purpose, with the reason for each. Read it before you ask for one of these, or when you decide whether the library fits your tool.

## A generic request method

It would make every route the caller's business, which is the coupling this library exists to remove. No published price or capability could describe the call. Each operation has one method, with no per-product variant. An option selects what the operation answers, such as one owner's items, and never names a route.

## Routes you add to a client

A route cannot be added from outside this module. Every route forgeapi sends is a row in one table, with its price, its credential, its secret fields and what each product answers, and the published tables and the test suite are generated from that table. A route a consumer needs is added to forgeapi itself: to the base when GitHub, GitLab, Gitea and Forgejo all serve it, otherwise to the extension package of each forge that does. [Extensions](extensions.md) gives the rule.

## A vendor SDK behind any client

Each SDK's types would reach this library's signatures through the answers they return. That would put several other compatibility promises on this library's own. For the same reason, outside its tests forgeapi imports the modules it depends on only from packages under `internal/`. The one exception is `masked.Secret`, which holds the secrets of `forgeapi.Connection` and the token `NewStaticSource` takes. That type appears in their exported signatures, so a consumer passes a secret on still masked.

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
