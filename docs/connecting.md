# Connecting to a forge

This page covers how a client reaches an instance, with the connection settings, family detection, the options a client takes and the capability reads. Read it when you connect to a self-hosted instance or let users pick their own.

## The connection

`forgeapi.Connection` describes one instance, and a client is built per connection.

- `WebBaseURL` is required. It is the origin of the web pages the instance serves, which is also the origin a git remote carries. A URL with a username, a query or a fragment is refused with `CodeConnectionInvalid`.
- `APIBaseURL` is optional. When it is empty, each family derives it from `WebBaseURL`, under its mount path, and `Open` keeps the root of the family it detected for every later request. A GitLab `APIBaseURL` must end in `/api/v4`: GraphQL documents go to `/api/graphql` beside it, on the API host, never the web host. Another path is refused `CodeConnectionInvalid`, before any request when `Family` is pinned to GitLab, and otherwise as soon as detection's GitLab read answers.
- `CABytes` is an optional PEM bundle for an instance with a private certificate authority. It replaces the system trust store for that connection rather than adding to it.
- `ClientCert` and `ClientKey` are an optional pair for mutual TLS. `ClientKey` is the PEM private key as a `masked.Secret`, built with `masked.NewSecret(pem)`. A pair with only one half is refused. The pair is presented to the forge only. An `https` proxy is verified against the same trust anchors and is shown no client certificate.
- `Proxy` is the proxy this connection's traffic leaves through, as an `http`, `https`, `socks5` or `socks5h` URL. Any other scheme is refused with `CodeConnectionInvalid`, and so is a URL with a username or password in it. The library never reads `HTTPS_PROXY`, `HTTP_PROXY` or `NO_PROXY`. An `https` proxy's host must be in its ASCII form (punycode for an internationalized name), or the connection is refused with `CodeConnectionInvalid`.
- `ProxyUsername` and `ProxyPassword` are the proxy's credentials, with the password as a `masked.Secret`. They are sent as Basic `Proxy-Authorization` to an `http` or `https` proxy and as a username and password to a SOCKS5 one. A password without a username, or either without a `Proxy`, is refused with `CodeConnectionInvalid`. So is a pair the proxy's protocol cannot carry. For an `http` or `https` proxy, that is a username with a colon, or a control character in either. For a `socks5` or `socks5h` proxy, it is either over 255 bytes. An `http`, `socks5` or `socks5h` proxy receives them unencrypted. An `https` proxy receives them over TLS.
- `Headers` are extra request headers sent on every request to this connection, for a gateway in front of a self-hosted instance. Each `Header` value is a `masked.Secret`, because a gateway's client secret is the common case. A redirect that leaves the request's origin or API root is refused before it is sent, so they never travel to another endpoint. The names `forgeapi.ReservedHeaders` returns are refused rather than overridden. They include `Cookie`, `Private-Token`, `Job-Token` and `Sudo`, the headers a forge reads as a credential or as acting for another user, so a header never authenticates a connection.

The key, the proxy password and the header values print as `[redacted]` under every `fmt` verb, slog and JSON, so a `Connection`, or a credential source holding one, can be logged whole.

The credential is the `Credential` field, a `CredentialSource`. A connection with no credential sets `Anonymous: true` instead, so a forgotten credential is never read as an anonymous connection: `Open` refuses one setting neither, or both, with `CodeConnectionInvalid`. An anonymous connection carries no `Headers`, `ClientCert` or `ProxyUsername`, since a gateway can map any of them to an account, and `Open` refuses one that sets any of them. Its clients share one rate-limit quota per instance, and an operation the forge does not serve anonymously answers `CodeAnonymousRefused` before any request; each operation's godoc and `SUPPORT.md` mark the ones that are served. A source of kind `CredKindAppInstallation` needs `Family: FamilyGitHub` and HTTPS on both bases whatever `WithPlaintextHTTP` says, and goes only to GitHub's API root for the web base. A `Connection` encodes no `Credential` in JSON and prints it only as the kind it answers, so a source that keeps its token in a field of its own is never printed through the connection.

`Open` copies `CABytes`, `ClientCert` and `Headers` when it is called, so editing those slices afterwards changes nothing the client sends or trusts.

## Private networks and plain HTTP

A self-hosted forge is usually on a private network. A connection refuses a private-range address or a single-label host until you pass `forgeapi.WithPrivateAddresses(true)`. With a `Proxy` set, the proxy resolves the destination, so this check applies to the proxy's own address and the proxy decides which destinations are reachable. A connection refuses `http` until you pass `forgeapi.WithPlaintextHTTP(true)`. With plain HTTP, the token and every request travel in cleartext on that network. A redirect from `https` down to `http` stays refused whatever you set.

## When an instance cannot be reached

A request that never got an answer fails with one of four codes, and `Error.Retryable` says whether trying again can help.

- `CodeUnreachable` is a failed lookup, a refused or unroutable connection, or a dial that timed out. Its message names the host. It is retryable, and the library retries it itself where the budget allows, except a dial timeout, which it hands back at once so the host is not lost to the operation's own deadline.
- `CodeTLSRefused` is a certificate that did not verify, a peer that does not speak TLS, or a fatal alert from the peer during the handshake. It is not retryable. Every fatal alert counts, an `internal_error` from an overloaded peer included, because Go reports alerts only as text.
- `CodePrivateAddressRefused` and `CodeRedirectPortRefused` are a dial whose address or port the connection's policy refused, as they are for a redirect hop. Neither is retryable.

A write is the exception. Once its request was written, a lost connection, a timeout or a cancellation leaves the forge's side unknown, and so does an answer that can follow an executed write (a 2xx or 5xx, or a status the operation reads as its answer) whose body was cut short, over the bound or undecodable. Each fails with `CodeOutcomeUnknown`, `KindTransient` and `Retryable` false. The library never sends that write again, so read the object before you resend it.

An attempt your own attempt hook refused was never sent, and fails with `CodeAttemptRefused` instead, as [Request prices and the budget](request-prices.md#refusing-an-attempt) describes.

A proxy that refuses the `CONNECT` for a destination reaches you as `CodeUnreachable`, because Go's HTTP stack reports that refusal as untyped text. A body over the library's bound fails with `CodeResponseTooLarge`, carrying the status the instance answered with.

## Detecting the family

`families.Open` is the entry point for when the family is a fact about the instance rather than about your configuration. It asks GitLab's connection read first, then GitHub's, then the one Gitea and Forgejo share. It answers the first family that recognizes the instance, beside a `forgeapi.Core` client for it that already holds the connection's capabilities.

GitLab and GitHub recognize themselves by a response header, and Gitea and Forgejo by the version the instance reports. Each family asked before the one that answers costs one request, which no client's budget counts. Detection costs at most 2 requests on GitLab, 3 on GitHub and 5 on Gitea or Forgejo. Every detection read carries the connection's credential and goes only to the instance the connection names.

An instance that no family recognizes is refused with `CodeFamilyUndetected`, which carries the last read's status. A caller that knows its family calls that family's own constructor, `github.New`, `gitlab.New` or `gitea.New`, and spends nothing on detection. Gitea and Forgejo share the `gitea` package because they share an API.

The one optional role, `Releases`, is reached by type assertion on a `Core`. A family that cannot serve it fails the assertion rather than offering a method that always fails.

## Repository identifiers

A `RepoRef` comes from what the forge answered and is never built by hand. It is derived from the family's own canonical selector and carries the family with it. `RepoRef.Encode` and `DecodeRepoRef` round-trip an identifier through a store.

`ParseRemote` reads a git remote, in its URL or scp form, as the `Remote` it names, so every spelling of one repository answers one `Remote.Key`, the host and path joined by `/`. `Owner` and `Name` split the path at its last `/`. `WebOrigin` is the origin an `http` or `https` remote carries, with its port, and is empty for an ssh or scp remote. It answers false for a local path, a remote past 2,048 bytes, git's `<transport>::<address>` helper form, a URL with a query, a fragment or an escaped `/` in its path, and a remote it cannot name canonically. It reads only the string, so it cannot tell which family serves the host. To learn that, pass the instance's web origin to `families.Open` as `Connection.WebBaseURL`.

## Options

`Option` configures a client, `ListOption` a single list call and `ReadOption` a single read. `WithReviews` is both a `ListOption` and a `ReadOption`. Every option takes a parameter, and none is signalled by its presence alone. Leaving an option out gives its documented default, which `DefaultBudget` and `DefaultRefreshLead` publish.

- `WithMutations(false)` refuses every write with `CodeMutationsDisabled`. The default is `true`, so a client can merge and close pull requests unless you say otherwise.
- `WithOwner` scopes the cross-repository lists, `ListMyPRs` and `ListMyIssues`, to every open item under one owner, in place of what the credential authored. On `ListRepos` it lists the repositories that owner owns. The owner is a user or an organization, or a group on GitLab. An owner is one or more segments of ASCII letters, digits, `-`, `_` and `.`, joined by `/` on GitLab alone. The library checks this form rather than escaping it, because the owner can reach a search string. `ValidateOwner` checks an owner against a family's rule before any request.
- `WithSince` bounds `ListRuns` to the runs created at or after a time, read at whole seconds, and every other list refuses it.
- `WithMergeState(false)` leaves merge state unread on `ListPRs` and `ListMyPRs`, so every row answers `Mergeable` and `MergeBlocked` as unknown. GitHub works out merge state for each row as it answers, so leaving it out shortens a list request. The default is `true`, and every other list refuses the option at either value.
- `WithReviews(false)` leaves reviews unread on `ListPRs`, `ListMyPRs` and `ReadPR`, so every pull request they answer has `Approvals` and `ChangesRequested` as `CountUnknown`. On Gitea and Forgejo it saves the review read `ListPRs` makes per row and the one `ReadPR` makes. The default is `true`, and every other list refuses the option at either value.
- `WithWireTransport` replaces the wire under a client's own HTTP stack, which is what a test uses to answer requests without a network. It bypasses the address policy, the trust anchor, the redirect policy and the proxy, because those live in the transport it replaces.

## Capabilities

`ConnectionCaps`, `GrantCaps`, `RepoAffordances` and `ActionState` are four separate scopes. A capability can be disabled for one repository, refused to one credential, or unknown because no safe probe exists, and each scope answers one of those questions.

`CapRerunChecks` says whether the instance serves a route that re-runs failed CI jobs, which `RerunFailedChecks` and `RerunFailedRun` need. Forgejo 17 and later answer yes, through a route that re-runs the whole finished run, passed jobs included. Earlier Forgejo releases answer no.

`ConnectionCaps.RerunScope()` answers what a re-run on the connection starts again, so word a re-run control from it rather than from the product. It is `RerunScopeFailedJobs` on GitHub, on GitLab and on Gitea, and `RerunScopeWholeRun` on a Forgejo whose API document declares only the whole-run route. It is read from the route the connection found, so a Forgejo release that adds a failed-jobs route answers `RerunScopeFailedJobs`. It is `RerunScopeUnknown` where the connection sends no re-run, and its second result is the evidence behind it.

`Client.Caps` answers the `ConnectionCaps` the client holds and never sends a request: on a connection `Open` detected, what its detection read answered; on a pinned family, what the Gitea family's witness exchange read, and on GitHub and GitLab the family's own answers, the re-run verdict unknown until a read answers it. `ConnectionCaps.Family` names the family, and `ConnectionCaps.Product` the product the instance runs: `ProductGitHubCom` where the API base is github.com's and `ProductGHES` on every other GitHub instance, `ProductGitLab`, and `ProductGitea` or `ProductForgejo`, which one family serves.

## Closing a client

A client holds a pool of connections to its instance. Call `Close` when you are done with it, for example when the user disconnects or the connection moves to another address.
