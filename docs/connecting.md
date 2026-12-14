# Connecting to a forge

This page covers how a client reaches an instance, with the connection settings, family detection, the options a client takes and the capability reads. Read it when you connect to a self-hosted instance or let users pick their own.

## The connection

`forgeapi.Connection` describes one instance, and a client is built per connection.

- `WebBaseURL` is required. It is the origin of the web pages the instance serves, which is also the origin a git remote carries. A URL with a username, a query or a fragment is refused with `CodeConnectionInvalid`.
- `APIBaseURL` is optional. When it is empty, each family derives it from `WebBaseURL`, under its mount path, and `Open` keeps the root of the family it detected for every later request. Only github.com's own origin, `https://github.com` with no port or path, uses `https://api.github.com`; a github.com name with a port, a path or plain `http` derives `<web base>/api/v3` as an Enterprise Server does. A GHE.com origin, `https://<subdomain>.ghe.com` with no port or path, uses `https://api.<subdomain>.ghe.com`. A GitLab `APIBaseURL` must end in `/api/v4`: GraphQL documents go to `/api/graphql` beside it, on the API host, never the web host. Another path is refused `CodeConnectionInvalid`, before any request when `Family` is pinned to GitLab, and otherwise as soon as detection's GitLab read answers.
- `CABytes` is an optional PEM bundle for an instance with a private certificate authority. It replaces the system trust store for that connection rather than adding to it.
- `ClientCert` and `ClientKey` are an optional pair for mutual TLS. `ClientKey` is the PEM private key as a `masked.Secret`, built with `masked.NewSecret(pem)`. A pair with only one half is refused. The pair is presented to the forge only. An `https` proxy is verified against the same trust anchors and is shown no client certificate.
- `Proxy` is the proxy this connection's traffic leaves through, as an `http`, `https` or `socks5` URL with a host, an optional port and no path, query or fragment. Any other URL is refused with `CodeConnectionInvalid`, and so is one with a username or password in it. A `socks5h` URL is refused too, because that scheme asks the proxy to resolve the forge's name and so skips the address check: use `socks5`. The host must be an IP address with no zone or a DNS name in its ASCII form (punycode for an internationalized name), whose last label is not a number such as `127.1`. The library never reads `HTTPS_PROXY`, `HTTP_PROXY` or `NO_PROXY`.
- `ProxyUsername` and `ProxyPassword` are the proxy's credentials, with the password as a `masked.Secret`. They are sent as Basic `Proxy-Authorization` to an `http` or `https` proxy and as a username and password to a SOCKS5 one. A password without a username, or either without a `Proxy`, is refused with `CodeConnectionInvalid`. So is a pair the proxy's protocol cannot carry. For an `http` or `https` proxy, that is a username with a colon, or a control character in either. For a `socks5` proxy, it is either over 255 bytes. An `http` or `socks5` proxy receives them unencrypted. An `https` proxy receives them over TLS.
- `Headers` are extra request headers sent on every request to this connection, for a gateway in front of a self-hosted instance. Each `Header` value is a `masked.Secret`, because a gateway's client secret is the common case. A redirect that leaves the request's origin or API root is refused before it is sent, so they never travel to another endpoint. The names `forgeapi.ReservedHeaders` returns are refused rather than overridden. They include `Cookie`, `Private-Token`, `Job-Token` and `Sudo`, the headers a forge reads as a credential or as acting for another user, so a header never authenticates a connection.

The key, the proxy password and the header values print as `[redacted]` under every `fmt` verb, slog and JSON, so a `Connection`, or a credential source holding one, can be logged whole.

The credential is the `Credential` field, a `CredentialSource`. A connection with no credential sets `Anonymous: true` instead, so a forgotten credential is never read as an anonymous connection: `Open` refuses one setting neither, or both, with `CodeConnectionInvalid`. An anonymous connection carries no `Headers`, `ClientCert` or `ProxyUsername`, since a gateway can map any of them to an account, and `Open` refuses one that sets any of them. Its clients share one rate-limit quota per instance, and an operation the forge does not serve anonymously answers `CodeAnonymousRefused` before any request; each operation's godoc and `SUPPORT.md` mark the ones that are served. A source of kind `CredKindAppInstallation` or `CredKindAppJWT` needs `Family: FamilyGitHub` and HTTPS on both bases whatever `WithPlaintextHTTP` says, and goes only to GitHub's API root for the web base. A `Connection` encodes no `Credential` in JSON and prints it only as the kind it answers, so a source that keeps its token in a field of its own is never printed through the connection.

`Open` copies `CABytes`, `ClientCert` and `Headers` when it is called, so editing those slices afterwards changes nothing the client sends or trusts.

## Private networks and plain HTTP

A self-hosted forge is usually on a private network. A connection refuses a private-range address or a single-label host until you pass `forgeapi.WithPrivateAddresses(true)`. With a `Proxy` set, the library still resolves the forge's name and checks every address, then asks the proxy for a tunnel to a checked address: `CONNECT <address>:<port>` to an `http` or `https` proxy, a SOCKS5 request carrying the address to a `socks5` one. Plain `http` requests travel through such a tunnel too, so the proxy must allow `CONNECT` to every port the connection uses, not only 443. The known instances, github.com, gitlab.com and codeberg.org, are the exception: their tunnel names the host, so a proxy that allows destinations by name can admit them. The proxy itself is your own setting and is outside that rule: a proxy on a private address or a single-label name, such as `http://10.0.0.5:3128` or `http://squid:3128`, needs no opt-in, and the address its name resolves to is not checked. `WithPrivateAddresses` governs the forge's addresses alone. A connection refuses `http` until you pass `forgeapi.WithPlaintextHTTP(true)`. With plain HTTP, the token and every request travel in cleartext on that network. A redirect from `https` down to `http` stays refused whatever you set.

## When an instance cannot be reached

A request that never got an answer fails with one of five codes, and `Error.Retryable` says whether trying again can help.

- `CodeUnreachable` is a failed lookup, a refused or unroutable connection, or a dial that timed out. Its message names the failure's class, such as `cannot reach the forge: the host name did not resolve`, never the host; the `forgeapi request` log line names the instance. It is retryable, and the library retries it itself where the budget allows, except a dial timeout, which it hands back at once so the caller reads `CodeUnreachable` rather than the operation's own deadline.
- `CodeTLSRefused` is a certificate the forge presented that did not verify, a forge that does not speak TLS, or a fatal alert from the forge during the handshake. It is not retryable. Every fatal alert counts, an `internal_error` from an overloaded peer included, because Go reports alerts only as text.
- `CodePrivateAddressRefused` and `CodeRedirectPortRefused` are a dial whose address or port the connection's policy refused, as they are for a redirect hop. Neither is retryable.
- `CodeProxyRefused` is a `Proxy` answer whose remedy is the proxy setting or the proxy: credentials asked for or refused, a refused tunnel, a malformed answer, an `https` proxy's certificate that did not verify or its fatal alert, or a proxy URL the dialer refused. Its message names which, such as `the proxy refused the tunnel`, never the proxy's URL, host or login. It is not retryable, so a wrong proxy password is sent once. A refused tunnel is any answer but 2xx, 407 and 5xx, or a SOCKS5 failure reply other than general failure, network or host unreachable, connection refused and TTL expired (replies 1, 3, 4, 5 and 6). A proxy's 5xx, or one of those five SOCKS5 replies, means the proxy failed on its side or could not reach the forge, so it answers `CodeUnreachable` with `cannot reach the forge: the proxy could not reach the forge` and is retried.

A write is the exception. Once its request was written, a lost connection, a timeout or a cancellation leaves the forge's side unknown, and so does an answer that can follow an executed write (a 2xx or 5xx, or a status the operation reads as its answer) whose body was cut short, over the bound or undecodable. Each fails with `CodeOutcomeUnknown`, `KindTransient` and `Retryable` false. The library never sends that write again, so read the object before you resend it.

An attempt your own attempt hook refused was never sent, and fails with `CodeAttemptRefused` instead, as [Request prices and the budget](request-prices.md#refusing-an-attempt) describes.

A proxy whose name does not resolve, that takes no connection, answers too late or closes the connection reaches you as `CodeUnreachable`, its message naming which, such as `cannot reach the forge: the proxy closed the connection`. A body over the library's bound fails with `CodeResponseTooLarge`, carrying the status the instance answered with.

## Detecting the family

`forgeapi.Open` answers one `*forgeapi.Client` for a connection. Where the connection pins nothing, `Open` detects the family: it asks GitLab's connection read first, then GitHub's, then the one Gitea and Forgejo share, and answers a client for the first family that recognizes the instance, already holding the connection's capabilities.

GitLab and GitHub recognize themselves by a response header, and Gitea and Forgejo by the version the instance reports. Each family asked before the one that answers costs its requests, which no client's budget counts. Detection costs at most 2 requests on GitLab, 3 on GitHub and 5 on Gitea or Forgejo. Every detection read carries the connection's credential and goes only to the instance the connection names, and none follows a redirect.

An instance that no family recognizes is refused with `CodeFamilyUndetected`, which carries the last read's status. Some failures end detection at once, because every family's read would meet them the same way. `Open` then answers the failure's own code, such as `CodeUnreachable` or `CodeTLSRefused`. These are the failures before any of the request reached the instance:

- a failed lookup;
- a dial that failed, such as one refused, unroutable or timed out;
- a TLS verdict, such as a refused handshake;
- an address the connection's policy refused;
- a proxy that could not be looked up, reached or answered in time, or that could not reach the forge.

A connection the instance closed after the request went out still moves on to the next family. So does a read that outlived the connection's operation deadline after its request was written. An operation deadline that ends a read before any of its request was written ends detection too, and `Open` answers the context sentinel, `context.DeadlineExceeded`. A caller that knows its family sets `Connection.Family`, and `Open` spends nothing on detection on GitHub and GitLab. On a pinned Gitea family, `Open` sends the witness exchange that tells Gitea from Forgejo, and refuses an instance that answers as another family with `CodeFamilyMismatch`. Gitea and Forgejo share one driver because they share an API.

Three public instances are known by their web base: `GitHubDotCom` (`https://github.com`), `GitLabDotCom` (`https://gitlab.com`) and `Codeberg` (`https://codeberg.org`, a Forgejo instance). A connection naming one, with no `APIBaseURL` or that instance's own, skips detection as a pinned family does, and `Codeberg` is held to Forgejo's witness. `ConnectionCaps.Instance` names it.

On GitHub, the first REST request of a connection, `Open`'s included, reads `GET /versions` once to decide whether to pin `X-GitHub-Api-Version`. A pinned request the instance answers as a retired version fails with `CodeAPIVersionRetired`.

## Repository identifiers

A `RepoRef` comes from what the forge answered and is never built by hand. It is derived from the family's own canonical selector and carries the family with it. `RepoRef.Encode` and `DecodeRepoRef` round-trip an identifier through a store.

`ParseRemote` reads a git remote, in its URL or scp form, as the `Remote` it names, so every spelling of one repository answers one `Remote.Key`, the host and path joined by `/`. `Owner` and `Name` split the path at its last `/`. `WebOrigin` is the origin an `http` or `https` remote carries, with its port, and is empty for an ssh or scp remote. It answers false for a local path, a remote past 2,048 bytes, git's `<transport>::<address>` helper form, a URL with a query, a fragment or an escaped `/` in its path, a host outside ASCII (name an internationalized host by its punycode form, such as `xn--bcher-kva.example`), and a remote it cannot name canonically. It reads only the string, so it cannot tell which family serves the host. To learn that, pass the instance's web origin to `Open` as `Connection.WebBaseURL`.

## Options

`Option` configures a client, `ListOption` a single list call, `ReadOption` a single read and `GrantOption` a single `GrantCaps` read. `WithReviews` is both a `ListOption` and a `ReadOption`. Every option takes a parameter, and none is signalled by its presence alone. Leaving an option out gives its documented default, which `DefaultBudget` publishes.

- `WithMutations(false)` refuses every write with `CodeMutationsDisabled`. The default is `true`.
- `WithOwner` scopes `ListRepos` to the repositories one owner owns, and `ListMyPRs` and `ListMyIssues` to the open pull requests and issues in them, whoever opened them. The owner is a user or an organization, or a group on GitLab. An owner is one or more segments of ASCII letters, digits, `-`, `_` and `.`, joined by `/` on GitLab alone. The library checks this form rather than escaping it. `ValidateOwner` checks an owner against a family's rule before any request. `ListOwners` refuses it.
- `WithVisibility` holds `ListRepos` to private, public or internal repositories. Internal is GitHub Enterprise's and GitLab's visibility for the instance's own members; GitHub's filter has no internal value, so there the rows are filtered after they are read. Where the forge cannot filter, the rows are dropped after they are read, so a page can hold fewer rows than its bound and still carry `Next`.
- `WithState` holds `ListIssues` to open, closed or all issues. `ListStateMerged` is refused with `CodeListStateInvalid`, since an issue is never merged.
- `WithLabels` holds `ListIssues` to issues carrying the names: every one on GitLab, any one on Gitea and Forgejo, which drop a name the repository lacks, and on GitHub as its `labels` parameter reads them, which its documentation does not say.
- `WithState` holds `ListPRs` to open, closed, merged or all pull requests, open by default.
- `WithMergeState(false)` leaves merge state unread on `ListPRs` and `ListMyPRs`, so every row answers `Mergeable` and `MergeBlocked` as unknown and the GitHub and GitLab documents leave both out. `WithReviews(false)` leaves reviews unread on `ListPRs`, `ListMyPRs` and `ReadPR`, so every pull request answers `Approvals` and `ChangesRequested` as `CountUnknown`; on Gitea and Forgejo it saves a request per row. Both default to `true`, and every other list refuses them at either value, with `CodeListMergeStateInvalid` and `CodeListReviewsInvalid`.
- `WithReviewRequested(true)` lists, on `ListMyPRs`, the open pull requests that ask for the account's review instead of the ones it opened.
- `WithRunState` holds `ListRuns` to queued, in-progress, waiting or completed runs, and `WithSince` to the runs created at or after a time. [Pages and continuations](pagination.md#runs-since-a-time) covers the since walk.
- `WithTagPrefix` holds `ListTags` to the tags whose name starts with a prefix.
- Every list refuses a filter it cannot take with `CodeRequestInvalid` before any request, `WithSince` with `CodeListSinceInvalid`.
- `WithAfter` continues a list from a `Next` cursor, and `WithPageBound` sets how many rows a page asks for. [Pages and continuations](pagination.md) covers both.
- `WithProbe` asks `GrantCaps` whether the credential reaches an owner and holds each named permission.
- `WithWireTransport` replaces the wire under a client's own HTTP stack, which is what a test uses to answer requests without a network. It bypasses the address policy, the trust anchor, the redirect policy and the proxy, because those live in the transport it replaces.

## Capabilities

`ConnectionCaps`, `GrantCaps`, `RepoAffordances` and `ActionState` are four separate scopes: what the instance serves, what the credential may do, what one repository allows, and what one pull request's own controls need, such as whether it can merge, its folded checks and whether the base merges it directly. A capability can be disabled for one repository, refused to one credential, or unknown because no safe probe exists, and each scope answers one of those questions. Each answer is a `Support`, yes, no or unknown, with the `Evidence` behind it, whose `Floor` names the version a capability needs and `Needs` what an unknown answer waits on. `ConnectionCapabilities`, `GrantCapabilities` and `RepoCapabilities` list each scope's keys.

`Client.Caps` answers the `ConnectionCaps` the client holds and never sends a request: on a connection `Open` detected, what its detection read answered; on a pinned family, what the Gitea family's witness exchange read, and on GitHub and GitLab the family's own answers. `ConnectionCaps.Family` names the family, and `ConnectionCaps.Product` the product the instance runs: `ProductGitHubCom` where the API base is github.com's and `ProductGHES` on every other GitHub instance, `ProductGitLab`, and `ProductGitea` or `ProductForgejo`, which one family serves. `ConnectionCaps.Version` and `VersionState` say whether the instance's version was read, and a capability with a version floor answers unknown until it is.

`CapRerunChecks` says whether the instance serves a route that re-runs failed CI jobs, which `RerunFailedChecks` and `RerunFailedRun` need. Gitea 1.26 and later answer yes, and so does Forgejo 17 and later, through a route that re-runs the whole finished run, passed jobs included. Earlier Gitea and Forgejo releases answer no. `ConnectionCaps.RerunScope()` answers what a re-run on the connection starts again: `RerunScopeFailedJobs` on GitHub, GitLab and Gitea, `RerunScopeWholeRun` on a Forgejo whose API document declares only the whole-run route or that serves no document, and `RerunScopeUnknown` where the connection found no re-run route. Its second result is the evidence behind it.

`RerunFailedChecks` starts again the first run on a pull request's head commit that failed or was cancelled, and refuses before any write a head no run carries with `CodeStaleHead` and a head where nothing failed with `CodeRunNotFailed`. `RerunFailedRun` starts again what failed on one finished run, which `RerunScope` names, and refuses a run that neither failed nor was cancelled with `CodeRunNotFailed` before any write where the forge would start it again. `CancelRun` cancels a run on every product, Gitea from 28. `RunCancel.Force`, the force cancel GitHub and Gitea serve, is refused with `CodeRequestInvalid` before any request on GitLab and Forgejo.

`CapLockIssues` says whether the instance serves the issue lock. GitHub and GitLab answer yes. Gitea 1.24 and later and Forgejo 17 and later answer yes, and earlier releases, which have no lock route, answer no.

On Gitea and Forgejo, `CapRerunChecks` and `CapLockIssues` answer what the instance's API document, `/swagger.v1.json`, declares. An instance can serve no document, for example where its administrator turned it off. Both capabilities then answer from the version the connection read, with `EvidenceVersion`, and the connection asks for the document only once. `LockIssue` and `UnlockIssue` are refused with `CodeCapabilityUnsupported` before any write wherever `CapLockIssues` is not yes, and on Gitea and Forgejo `RerunFailedChecks` and `RerunFailedRun` are refused the same way wherever `CapRerunChecks` is not yes.

`CapPacing` answers whether the product publishes its secondary rate limits, which `ConnectionCaps.Pacing` carries. [Request prices and the budget](request-prices.md#counting-writes) covers it.

## Closing a client

A client holds a pool of connections to its instance. Call `Close` when you are done with it, for example when the user disconnects or the connection moves to another address.
