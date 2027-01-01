# Connecting to a forge

This page covers how a client reaches an instance, with the connection settings, family detection, the options a client takes and the capability reads. Read it when you connect to a self-hosted instance or let users pick their own.

## The connection

`forgeapi.Connection` describes one instance, and a client is built per connection.

- `WebBaseURL` is required. It is the origin of the web pages the instance serves, which is also the origin a git remote carries. A URL with a username, a query or a fragment is refused with `CodeConnectionInvalid`.
- `APIBaseURL` is optional. When it is empty, each family derives it from `WebBaseURL`, under its mount path, and `Open` keeps the root of the family it detected for every later request. Only github.com's own origin, `https://github.com` with no port or path, uses `https://api.github.com`; a github.com name with a port, a path or plain `http` derives `<web base>/api/v3` as an Enterprise Server does. A GHE.com origin, `https://<subdomain>.ghe.com` with no port or path, uses `https://api.<subdomain>.ghe.com`. A GitLab `APIBaseURL` must end in `/api/v4`: GraphQL documents go to `/api/graphql` beside it, on the API host, never the web host. Another path is refused `CodeConnectionInvalid`, before any request when `Family` is pinned to GitLab, and otherwise as soon as detection's GitLab read answers.
- `CABytes` is an optional PEM bundle for an instance with a private certificate authority. It replaces the system trust store for that connection rather than adding to it.
- `ClientCert` and `ClientKey` are an optional pair for mutual TLS. `ClientKey` is the PEM private key as a `masked.Secret`, built with `masked.NewSecret(pem)`. A pair with only one half is refused. The pair is presented to the forge only. An `https` proxy is verified against the same trust anchors and is shown no client certificate.
- `Proxy` is the proxy this connection's traffic leaves through, as an `http`, `https` or `socks5` URL with a host, an optional port and no path, query or fragment. Any other URL is refused with `CodeConnectionInvalid`, and so is one with a username or password in it. A `socks5h` URL is refused too, because that scheme asks the proxy to resolve the forge's name and so skips the address check: use `socks5`. The host must be an IP address with no zone or a DNS name in its ASCII form (punycode for an internationalized name), whose last label is not a number such as `127.1`. The library never reads `HTTPS_PROXY`, `HTTP_PROXY` or `NO_PROXY`: hand the proxy of the whole machine over with [`WithProxy`](#the-proxy-of-the-whole-machine).
- `ProxyUsername` and `ProxyPassword` are the proxy's credentials, with the password as a `masked.Secret`. They are sent as Basic `Proxy-Authorization` to an `http` or `https` proxy and as a username and password to a SOCKS5 one. A password without a username, or either without a `Proxy`, is refused with `CodeConnectionInvalid`. So is a pair the proxy's protocol cannot carry. For an `http` or `https` proxy, that is a username with a colon, or a control character in either. For a `socks5` proxy, it is either over 255 bytes. An `http` or `socks5` proxy receives them unencrypted. An `https` proxy receives them over TLS.
- `Headers` are extra request headers sent on every request to this connection, for a gateway in front of a self-hosted instance. Each `Header` value is a `masked.Secret`, because a gateway's client secret is the common case. A redirect that leaves the request's origin or API root is refused before it is sent, so they never travel to another endpoint. The names `forgeapi.ReservedHeaders` returns are refused rather than overridden. They include `Cookie`, `Private-Token`, `Job-Token` and `Sudo`, the headers a forge reads as a credential or as acting for another user, so a header never authenticates a connection.

The key, the proxy password and the header values print as `[redacted]` under every `fmt` verb, slog and JSON, so a `Connection`, or a credential source holding one, can be logged whole.

The credential is the `Credential` field, a `CredentialSource`. A connection with no credential sets `Anonymous: true` instead, so a forgotten credential is never read as an anonymous connection: `Open` refuses one setting neither, or both, with `CodeConnectionInvalid`. An anonymous connection carries no `Headers`, `ClientCert` or `ProxyUsername`, since a gateway can map any of them to an account, and `Open` refuses one that sets any of them. Its clients share one rate-limit quota per instance, and an operation the forge does not serve anonymously answers `CodeAnonymousRefused` before any request; each operation's godoc and `SUPPORT.md` mark the ones that are served. A source of kind `CredKindAppInstallation` or `CredKindAppJWT` needs `Family: FamilyGitHub` and HTTPS on both bases whatever `WithPlaintextHTTP` says, and goes only to GitHub's API root for the web base. A `Connection` encodes no `Credential` in JSON and prints it only as the kind it answers, so a source that keeps its token in a field of its own is never printed through the connection.

`Open` copies `CABytes`, `ClientCert` and `Headers` when it is called, so editing those slices afterwards changes nothing the client sends or trusts.

## Private networks and plain HTTP

A self-hosted forge is usually on a private network. A connection refuses a private-range address or a single-label host until you pass `forgeapi.WithPrivateAddresses(true)`. With a `Proxy` set, the library still resolves the forge's name and checks every address, then asks the proxy for a tunnel to a checked address: `CONNECT <address>:<port>` to an `http` or `https` proxy, a SOCKS5 request carrying the address to a `socks5` one. Plain `http` requests travel through such a tunnel too, so the proxy must allow `CONNECT` to every port the connection uses, not only 443. The known instances, github.com, gitlab.com and codeberg.org, are the exception: their tunnel names the host, so a proxy that allows destinations by name can admit them. The proxy itself is your own setting and is outside that rule: a proxy on a private address or a single-label name, such as `http://10.0.0.5:3128` or `http://squid:3128`, needs no opt-in, and the address its name resolves to is not checked. `WithPrivateAddresses` governs the forge's addresses alone. A connection refuses `http` until you pass `forgeapi.WithPlaintextHTTP(true)`. With plain HTTP, the token and every request travel in cleartext on that network. A redirect from `https` down to `http` stays refused whatever you set.

## The proxy of the whole machine

A machine behind a company's proxy reaches everything through it, and says so in `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`, in capital letters or small ones. Your app reads these once at its start and hands them over beside the connection:

```go
proxy, err := envx.Proxy(httpclient.ProxyFunc) // github.com/cplieger/go/core/envx
if err != nil {
	return err // names the variable, never its value
}
client, err := forgeapi.Open(ctx, conn, forgeapi.WithProxy(proxy))
```

- It holds for every connection that has no `Proxy` of its own. Pass the option wherever you pass the others, to `creds` and to `forgewire` as well.
- An `https` proxy is verified against the system's certificates, and not against the connection's `CABytes`.
- A stored credential is not bound to it. Another proxy or another password asks nobody to sign in again, as a change of `Connection.Proxy` does.
- Over `https` the proxy learns the forge's name and nothing else, because the certificate is checked here. A forge over plain `http` is refused with `CodeConnectionInvalid` where the settings name a proxy for it, because that proxy would read the token. Name the forge in `NO_PROXY` then.

## When an instance cannot be reached

A request that never got an answer fails with one of five codes, and `Error.Retryable` says whether trying again can help.

- `CodeUnreachable` is a failed lookup, a refused or unroutable connection, or a dial that timed out. Its message says why in one of the sentences that `cplieger/go` has for every server, such as `cannot reach the forge: Nothing answers at the server's address and port.`, never the host; the `forgeapi.request.ended` log line names the instance. It is retryable, and the library retries it itself where the budget allows, except a dial timeout, which it hands back at once so the caller reads `CodeUnreachable` rather than the operation's own deadline.
- `CodeTLSRefused` is a certificate the forge presented that did not verify, a forge that does not speak TLS, or a fatal alert from the forge during the handshake. It is not retryable. Every fatal alert counts, an `internal_error` from an overloaded peer included, because Go reports alerts only as text.
- `CodePrivateAddressRefused` and `CodeRedirectPortRefused` are a dial whose address or port the connection's policy refused, as they are for a redirect hop. Neither is retryable.
- `CodeProxyRefused` is a `Proxy` answer whose remedy is the proxy setting or the proxy: credentials asked for or refused, a refused tunnel, a malformed answer, an `https` proxy's certificate that did not verify or its fatal alert, or a proxy URL the dialer refused. Its message says which, such as `The proxy refused to connect to the server.`, never the proxy's URL, host or login. It is not retryable, so a wrong proxy password is sent once. A refused tunnel is any answer but 2xx, 407 and 5xx, or a SOCKS5 failure reply other than general failure, network or host unreachable, connection refused and TTL expired (replies 1, 3, 4, 5 and 6). A proxy's 5xx, or one of those five SOCKS5 replies, means the proxy failed on its side or could not reach the forge, so it answers `CodeUnreachable` and is retried.

A write is the exception. Once its request was written, a lost connection, a timeout or a cancellation leaves the forge's side unknown, and so does an answer that can follow an executed write (a 2xx or 5xx, or a status the operation reads as its answer) whose body was cut short, over the bound or undecodable. Each fails with `CodeOutcomeUnknown`, `KindTransient` and `Retryable` false. The library never sends that write again, so read the object before you resend it.

`Error.Describe` is the sentence alone, to show to a person: for a failure of the network what happened, and for an answer what its status means. `Error.CauseWord` is one word for a log line, such as `refused` or `proxy_closed`, and otherwise the code. `httpclient.Describe` and `httpclient.CauseWord` of `github.com/cplieger/go/httpclient/v2` find both, so an app that calls other servers too words all of them alike.

An attempt your own attempt hook refused was never sent, and fails with `CodeAttemptRefused` instead, as [Request prices and the budget](request-prices.md#refusing-an-attempt) describes.

A proxy whose name does not resolve, that takes no connection, answers too late or closes the connection reaches you as `CodeUnreachable`, its message saying which. A body over the library's bound fails with `CodeResponseTooLarge`, carrying the status the instance answered with.

## Supported forges

The library supports each product's released builds: GitHub, GitLab, Gitea and Forgejo, each identified by the release version the instance reports. Every version floor a capability or a field states is written against those releases, and the tests and the weekly live run pin released builds alone. A build whose reported version is no release, a development, pre-release or describe build, or one built with a version of its own, is outside that support: the library answers it by the version it states, and where that version is an unreleased build of the very release a floor names, the capability answers unknown rather than yes. The Gitea and Forgejo lock and re-run checks take a build N commits past a release's tag, in the form `git describe` writes, as that tagged release: Codeberg's `17.0.0-166-9de2751+gitea-1.22.0` and Gitea's `1.26.0+5-g1f3981a301` are such builds.

## Detecting the family

`forgeapi.Open` answers one `*forgeapi.Client` for a connection. Where the connection pins nothing, `Open` detects the family: it asks GitLab's connection read first, then GitHub's, then the one Gitea and Forgejo share, and answers a client for the first family that recognizes the instance, already holding the connection's capabilities.

GitLab and GitHub recognize themselves by a response header, and Gitea and Forgejo by the version the instance reports. A Forgejo release's version names the product with its `+gitea-` mark, and Gitea's does not. So where neither the version nor an `X-Forgejo-Version` or `X-Gitea-Version` header names the product, as on every Gitea and on a Forgejo built with a version of its own, `Open` reads one more route for it:

- On a connection that names the family, `Open` reads Forgejo's own version route, `/api/forgejo/v1/version`, which every Forgejo serves beside `/api/v1` whatever its API document switch says. A release there is Forgejo, and a 404 is Gitea, which mounts no such route. No API document is read, so a Gitea that serves none opens. Any other answer is refused with `CodeFamilyMismatch`, and any other failure is answered as it is. The route is read beside the API base, on its host and with the connection's credential, so an `APIBaseURL` must reach the same forge under `/api/forgejo/v1` as under `/api/v1`. One that does not end in `/api/v1` is refused with `CodeConnectionInvalid` when the route is needed.
- On a connection that names nothing, `Open` reads the API document, `/swagger.v1.json`, once, for the product its title names, and Forgejo's route only where the instance answers the document 404. It refuses a Gitea that serves no document with `CodeFamilyUndetected`: any server answers a path it lacks with 404, so nothing on such an instance names Gitea. Name `FamilyGitea` to open it.

A Gitea release that named itself in an `X-Gitea-Version` header, which no release sends today, would need neither read. Each family asked before the one that answers costs its requests, which no client's budget counts. Detection costs at most 2 requests on GitLab, 3 on GitHub, 5 on Gitea and 6 on Forgejo. Every detection read but the document's carries the connection's credential, the document is read without it, each read goes only to the instance the connection names, and none follows a redirect.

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

A `RepoRef` comes from what the forge answered, or from `RepoAt` for a repository known by its path, such as one a configuration names. `RepoAt` sends nothing, refuses what `ValidateSelector` refuses, keeps the path as given and derives the `ID` from it. A `RepoRef` literal leaves `ID` empty unless the caller sets it, so build one with `RepoAt` instead. The `ID` is derived from the selector with ASCII case folded, so two spellings that differ only in case share it, and the reference carries its family beside it. `RepoRef.Encode` and `DecodeRepoRef` round-trip an identifier through a store, and the decoded reference carries the folded selector.

`ParseRemote` reads a git remote, in its URL or scp form, as the `Remote` it names, so every spelling of one repository answers one `Remote.Key`, the host and path joined by `/`. `Owner` and `Name` split the path at its last `/`. `WebOrigin` is the origin an `http` or `https` remote carries, with its port, and is empty for an ssh or scp remote. It answers false for a local path, a remote past 2,048 bytes, git's `<transport>::<address>` helper form, a URL with a query, a fragment or an escaped `/` in its path, a host outside ASCII (name an internationalized host by its punycode form, such as `xn--bcher-kva.example`), and a remote it cannot name canonically. It reads only the string, so it cannot tell which family serves the host. To learn that, pass the instance's web origin to `Open` as `Connection.WebBaseURL`.

## Repository reads

`ResolveRef` names the commit a ref points at. `ReadFile` reads a file's bytes and `ListDir` a directory's entries in that commit, and `ListCommits` lists the history from it, under `WithPath` the commits that touched a path. `WithMaxBytes` sizes what `ReadFile` reads, and [the read cache](read-cache.md#what-is-never-cached) names the reads it never holds. `DirEntry` names the tree entries a read takes, and each method's documentation names what it reads and refuses on each forge.

## Options

`Option` configures a client, `ListOption` a single list call, `ReadOption` a single read and `GrantOption` a single `GrantCaps` read. `WithReviews` is both a `ListOption` and a `ReadOption`. Every option takes a parameter, and none is signalled by its presence alone. Leaving an option out gives its documented default, which `DefaultBudget` publishes.

- `WithMutations(false)` refuses every write with `CodeMutationsDisabled`. The default is `true`.
- `WithOwner` scopes `ListRepos` to the repositories one owner owns, and `ListMyPRs` and `ListMyIssues` to the open pull requests and issues in them, whoever opened them. The owner is a user or an organization, or a group on GitLab. An owner is one or more segments of ASCII letters, digits, `-`, `_` and `.`, joined by `/` on GitLab alone. The library checks this form rather than escaping it. `ValidateOwner` checks an owner against a family's rule before any request. `ListOwners` refuses it.
- `WithVisibility` holds `ListRepos` to private, public or internal repositories. Internal is GitHub Enterprise's and GitLab's visibility for the instance's own members; GitHub's filter has no internal value, so there the rows are filtered after they are read. Where the forge cannot filter, the rows are dropped after they are read, so a page can hold fewer rows than its bound and still carry `Next`.
- `WithState` holds `ListIssues` and `ListMyIssues` to open, closed or all issues, open by default. `ListStateMerged` is refused with `CodeListStateInvalid`, since an issue is never merged.
- `WithLabels` holds `ListIssues` to issues carrying the names: every one on GitLab, any one on Gitea and Forgejo, which drop a name the repository lacks, and on GitHub as its `labels` parameter reads them, which its documentation does not say.
- `WithState` holds `ListPRs` and `ListMyPRs` to open, closed, merged or all pull requests, open by default.
- `WithMergeState(false)` leaves merge state unread on `ListPRs` and `ListMyPRs`, so every row answers `Mergeable` and `MergeBlocked` as unknown and the GitHub and GitLab documents leave both out. `WithReviews(false)` leaves reviews unread on `ListPRs`, `ListMyPRs` and `ReadPR`, so every pull request answers `Approvals` and `ChangesRequested` as `CountUnknown` and `ChangesAtHead` as unknown; on Gitea and Forgejo it saves a request per row. Both default to `true`, and every other list refuses them at either value, with `CodeListMergeStateInvalid` and `CodeListReviewsInvalid`.
- `WithUpdatedSince` holds `ListPRs`, `ListMyPRs`, `ListIssues` and `ListMyIssues` to the items updated at or after a time. [Only what changed](cross-repository-lists.md#only-what-changed) says how to use it.
- `WithReviewRequested(true)` lists, on `ListMyPRs`, the open pull requests that ask for the account's review instead of the ones it opened.
- `WithLastWords(true)` fills `LastWords` on `ListPRs`, `ListMyPRs`, `ListIssues`, `ListMyIssues`, `ReadPR` and `ReadIssue`: who wrote the ten newest comments and reviews, and when, the newest first. A bot often writes right after a person, so skip the words whose `AuthorKind` is a bot before you ask whose turn it is. An approval without a comment on GitLab is not among them. On Gitea and Forgejo an answer inside a review is read from its ten newest reviews with comments on code, and `LastWordsCut` says when there are more. A list leaves `LastWords` nil on an item whose comments the forge refuses, and goes on. On GitHub it comes with the answer, except for `ListIssues` and `ReadIssue`. Everywhere else it costs more requests for each item, so ask for it on a single read of an item that changed.
- `WithAssigned(true)` lists, on `ListMyPRs` and `ListMyIssues`, the open items the account is assigned to instead of the ones it opened.
- `WithRunState` holds `ListRuns` to queued, in-progress, waiting or completed runs, and `WithSince` to the runs created at or after a time. `ListRuns` names how each forge applies them.
- `WithBranch` holds `ListRuns` to the runs of one branch, and `WithWorkflow` to those of one workflow file, which GitLab has none of. GitHub answers a file without a workflow `CodeRepoOrPRNotVisible`, the same as a repository the credential cannot see. `WithWaitReasons(true)` has it ask, for each GitHub run held on an environment, whether a person has to approve it or only a timer has to run out, which costs one more request for each such run.
- `WithTagPrefix` holds `ListTags` to the tags whose name starts with a prefix.
- Every list refuses a filter it cannot take with `CodeRequestInvalid` before any request, `WithSince` with `CodeListSinceInvalid`.
- `WithAfter` continues a list from a `Next` cursor, and `WithPageBound` sets how many rows a page asks for. [Pages and continuations](pagination.md) covers both.
- `WithProbe` asks `GrantCaps` whether the credential reaches an owner and holds each named permission.
- `WithProxy` is the proxy of the whole machine, for a connection that names none itself. [The proxy of the whole machine](#the-proxy-of-the-whole-machine) says how it differs.
- `WithWireTransport` replaces the wire under a client's own HTTP stack, which is what a test uses to answer requests without a network. The replacement then owns every setting of the wire it replaces: the address and port checks at dial time, the trust anchor, the TLS floor and client certificate, and the proxy. It also owns the dial, handshake and response-header timeouts and the HTTP/2 and idle-connection rules for a request that carries a secret. A write that fails there reads as one that may have run. If your wire has layers of its own over an `*http.Transport`, put `httpclient.WitnessSend` around that transport, send everything through it and keep the request's context. A refused connection then reads as never sent. A bare `*http.Transport` needs nothing. The option's documentation says what still applies.

## Capabilities

`ConnectionCaps`, `GrantCaps`, `RepoAffordances` and `ActionState` are four separate scopes: what the instance serves, what the credential may do, what one repository allows, and what one pull request's own controls need, such as whether it can merge, its folded checks and whether the base merges it directly. A capability can be disabled for one repository, refused to one credential, or unknown because no safe probe exists, and each scope answers one of those questions. Each answer is a `Support`, yes, no or unknown, with the `Evidence` behind it, whose `Floor` names the version a capability needs and `Needs` what an unknown answer waits on. `ConnectionCapabilities`, `GrantCapabilities` and `RepoCapabilities` list each scope's keys.

`Client.Caps` answers the `ConnectionCaps` the client holds and never sends a request: on a connection `Open` detected, what its detection read answered; on a pinned family, what the Gitea family's witness exchange read, and on GitHub and GitLab the family's own answers. `ConnectionCaps.Family` names the family, and `ConnectionCaps.Product` the product the instance runs: `ProductGitHubCom` where the API base is github.com's and `ProductGHES` on every other GitHub instance, `ProductGitLab`, and `ProductGitea` or `ProductForgejo`, which one family serves. `ConnectionCaps.Version` and `VersionState` say whether the instance's version was read, and a capability with a version floor answers unknown until it is.

`CapRerunChecks` says whether the instance serves a route that re-runs failed CI jobs, which `RerunFailedChecks` and `RerunFailedRun` need. Gitea's route re-runs a run's failed jobs. Forgejo's re-runs the whole finished run, passed jobs included. `ConnectionCaps.RerunScope()` answers what a re-run on the connection starts again: `RerunScopeFailedJobs` on GitHub, GitLab and Gitea, `RerunScopeWholeRun` on Forgejo, and `RerunScopeUnknown` where the connection establishes no re-run route, which on Gitea and Forgejo is wherever `CapRerunChecks` is not yes. Its second result is the evidence behind it.

`RerunFailedChecks` starts again the first run on a pull request's head commit that failed or was cancelled, and refuses before any write a head no run carries with `CodeStaleHead` and a head where nothing failed with `CodeRunNotFailed`. `RerunFailedRun` starts again what failed on one finished run, which `RerunScope` names, and refuses a run that neither failed nor was cancelled with `CodeRunNotFailed` before any write where the forge would start it again. `CancelRun` cancels a run on every product, Gitea from 28. `RunCancel.Force`, the force cancel GitHub and Gitea serve, is refused with `CodeRequestInvalid` before any request on GitLab and Forgejo.

`CapLockIssues` says whether the instance serves the issue lock. GitHub and GitLab answer yes.

On Gitea and Forgejo, `CapRerunChecks` and `CapLockIssues` answer from the version the connection holds, with `EvidenceVersion`, and never read the instance's API document, `/swagger.v1.json`. They answer yes from Gitea 1.24 and Forgejo 17 for the lock, and from Gitea 1.26 and Forgejo 17 for the re-run, and no before those releases.

A development, pre-release or other unreleased build of the release a route is first served from can predate the route, so the library cannot place it there and that capability answers unknown, with `EvidenceVersion`: `17.0.0-rc1` answers both unknown, and `1.26.0+dev-12-g1f3981a301` answers the re-run unknown and the lock, served from 1.24, yes. A build N commits past that release's tag, in the form `git describe` writes, is checked against the tagged release: `17.0.0-166-9de2751+gitea-1.22.0` answers both yes, and `1.26.0+5-g1f3981a301` the re-run yes. A build of a later release is placed by its numbers.

A connection that holds no version, because no read has answered one or every read was refused or failed, answers both unknown, with `EvidenceDefault`. A lock or re-run reads the version again once the one held is a day old, so an upgraded instance is picked up. A read that fails then keeps the version held before it, and both answers stay that version's.

A write that the version answers served and that the instance answers 404 returns that 404 and is not sent again. `LockIssue` and `UnlockIssue` are refused with `CodeCapabilityUnsupported` before any write wherever `CapLockIssues` is not yes, and on Gitea and Forgejo `RerunFailedChecks` and `RerunFailedRun` are refused the same way wherever `CapRerunChecks` is not yes.

`CapPacing` answers whether the product publishes its secondary rate limits, which `ConnectionCaps.Pacing` carries. [Request prices and the budget](request-prices.md#counting-writes) covers it.

## Closing a client

A client holds a pool of connections to its instance. Call `Close` when you are done with it, for example when the user disconnects or the connection moves to another address.
