# forgeapi

[![Go Reference](https://pkg.go.dev/badge/github.com/cplieger/forgeapi/v3.svg)](https://pkg.go.dev/github.com/cplieger/forgeapi/v3) [![Go version](https://img.shields.io/github/go-mod/go-version/cplieger/forgeapi)](https://github.com/cplieger/forgeapi/blob/main/go.mod) [![Mutation](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/cplieger/forgeapi/badges/mutation.json)](https://github.com/cplieger/forgeapi/issues?q=label%3Agremlins-tracker)

forgeapi lets your Go code read and change accounts, owners, repositories, pull requests and their merges, issues, labels, commit statuses, runs, releases and tags on GitHub, GitLab, Gitea and Forgejo through one client and one set of types.

It replaces four API clients and the differences in routes, field names and value shapes you would otherwise handle. v3 is in development: its `v3.0.0-dev.N` tags carry the transport, the credentials, the git credential helper, the owner and repository operations, pull requests and the merge, issues, labels, commit statuses, runs, releases and tags, GitHub's Actions, Apps, merge and security packages, GitLab's CI, merge and security packages and Gitea's and Forgejo's Actions package. It is licensed under Apache-2.0. It depends only on filesafe, httpcache, httpclient, jsonx, masked, sealed, ssrf, textsafe and urlform, nine modules by the same author.

## Why use it

forgeapi is built for Go tools that span several forges.

- Each operation is one method on `*forgeapi.Client` with the same result types on all four products. A field a product does not supply keeps its zero value, the unknown member for an enumeration.
- Each operation's godoc lists its route, request cost, rate-limit pool and differing fields per product, and [SUPPORT.md](SUPPORT.md) maps operations to products.
- It serves github.com, gitlab.com, and Gitea and Forgejo instances. GitHub Enterprise Server and self-managed GitLab run the same code but were not [measured](docs/tested-against.md).
- A client [paces itself to the rate limit](docs/request-prices.md), [revalidates what it read before](docs/read-cache.md) where the forge sends validators, so an unchanged REST read on GitHub costs no request when the request carries an `Authorization` header, and [reports a repository that moved](docs/renames.md).
- Every request crosses one transport, which holds the address and redirect policy, redacts every secret out of what it reports, and bounds every answer it reads.

Consider [go-github](https://github.com/google/go-github) if you target GitHub alone and want services that mirror its API documentation. Consider [go-scm](https://github.com/drone/go-scm) if you need Bitbucket, Gitee or Gogs, or comment and file endpoints. Consider [git-pkgs/forge](https://github.com/git-pkgs/forge) if you need reviews, branches, Bitbucket Cloud or Gerrit, or a command-line tool.

## Install

forgeapi supports Linux only.

```sh
go get github.com/cplieger/forgeapi/v3@latest
```

## Usage

```go
conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(token))
if err != nil {
    return err
}
conn.Credential = src

client, err := forgeapi.Open(ctx, conn)
if err != nil {
    return err
}
defer client.Close()

repos, err := client.ListRepos(ctx, forgeapi.WithPageBound(1))
```

[example_test.go](example_test.go) holds the compiling form, with error handling.

`forgeapi.Open` answers one `*forgeapi.Client` for every family, and one driver serves Gitea and Forgejo. Take each `RepoRef` from a call such as `ListRepos` rather than building one, because it carries its family's own spelling of the repository path. Call `Close` when you are done, to release the client's connection pool.

- `Open` detects which forge a URL points at, unless the connection pins `Family` or names a known instance. [Connecting to a forge](docs/connecting.md) covers what detection costs.
- An instance on a private network or on plain `http` is refused until you pass `forgeapi.WithPrivateAddresses(true)` or `forgeapi.WithPlaintextHTTP(true)`. Plain HTTP sends the token and every request in cleartext.
- `forgeapi.WithMutations(false)` makes a client read-only. In tests, `forgeapi.WithWireTransport` takes an `http.RoundTripper` that answers requests without a network, and `github/githubtest`, `gitlab/gitlabtest` and `gitea/giteatest` hold fake GitHub, GitLab, and Gitea and Forgejo instances, which a binary outside `go test` can start with `NewServer`. [Testing](docs/testing.md) covers them.
- A connection carries its credential as a `CredentialSource`, or sets `Anonymous: true`. `NewStaticSource` is the source for a token that never changes, and the `creds` package holds stored, device sign-in and GitHub App sources. [Credentials](docs/credentials.md) covers them.

## API

- `Client` holds every shared operation. Accounts and owners: `Whoami`, `ResolveOwner`, `ListOwners`. Repositories: `ReadRepo`, `ListRepos`, `EditRepo`, `ArchiveRepo`, `UnarchiveRepo`. Pull requests: `ListPRs`, `ListMyPRs`, `ReadPR`, `CreatePR`, `EditPR`, `ClosePR`, `ReopenPR`, `SetDraft`, `SubmitReview`, `RequestReview`, `UpdateBranch`, `RerunFailedChecks`. The merge: `MergePR`, `MergeResult`, `MergeStatus`, `CancelAutoMerge`. Issues: `ListIssues`, `ListMyIssues`, `ReadIssue`, `CreateIssue`, `EditIssue`, `CloseIssue`, `ReopenIssue`, `LockIssue`, `UnlockIssue`, `AddComment`. Labels: `ListLabels`, `AddLabels`, `RemoveLabels`, `CreateLabel`, `EditLabel`, `DeleteLabel`. Checks and runs: `CommitStatus`, `SetCommitStatus`, `ListRuns`, `ReadRun`, `RerunFailedRun`, `CancelRun`. Releases and tags: `ListReleases`, `LatestRelease`, `ReleaseByTag`, `CreateRelease`, `EditRelease`, `DeleteRelease`, `AddReleaseAsset`, `DeleteReleaseAsset`, `ListTags`, `CreateTag`, `DeleteTag`. What a client may do and spend: `GrantCaps`, `RepoAffordances`, `Caps`, `BudgetState` and `PoolOf`. A read-only client, `WithMutations(false)`, refuses every write with `CodeMutationsDisabled` before any request.
- `Connection` describes an instance, `RepoRef` and `RepoSelector` address a repository and `PRRef` a pull request, and `Option`, `ListOption`, `ReadOption` and `GrantOption` configure a client, a list call, a single read and a grant read.
- `MergePR` merges a pull request the person confirmed, by the repository id, head and target branch the confirmed row showed, each compared with the call's own read before any write. It answers a `MergeOutcome`: merged, accepted with a `MergeTicket` that `MergeResult` reads, armed to merge once its checks pass, routed onto a queue or train, or refused with the reason. Where a merge queue, a merge train or a stack decides the merge, it refuses before any write and names the extension function that merges there. `MergeStatus` reads the state a merge, an arm or a cancel left. [Extensions](docs/extensions.md#a-forges-own-merge-path) covers the refusal.
- Every list answers a `Page` with a `Next` cursor, and `ListAll` walks a list whole or answers an error. [Pages and continuations](docs/pagination.md) covers both.
- `Client.Caps`, `GrantCaps` and `RepoAffordances` answer what an instance, a credential and a repository support, each answer as a `Support` with the `Evidence` behind it.
- `PersonAction` marks a call as a person's action: its writes, and the reads around them, pass the mutation reserve. `WithAttemptHook` sees every attempt a client sends, with `Attempt.Write` marking a write and `Attempt.Person` the mark, and may refuse one before it is sent. `BudgetState.Pools` and `Client.PoolOf` report the rate-limit pools a client draws on. [Request prices and the budget](docs/request-prices.md) covers all of these.
- `forgeapi.ReadLimit` reads a forge answer's rate-limit facts the way the client's `Error` reads them, for a caller with its own wire. `LimitCases` in `github/githubtest`, `gitlab/gitlabtest` and `gitea/giteatest` holds each family's rate-limit answers as cases to run a classifier against. [Request prices and the budget](docs/request-prices.md#reading-a-rate-limit) covers both.
- `ParseRemote` reads a git remote, in its URL or scp form, as the `Remote` it names, so every spelling of one repository answers one `Remote.Key`. [Connecting to a forge](docs/connecting.md#repository-identifiers) covers it.
- `creds` renews the credentials your app keeps in its own store, and holds the sources that rotate a token inside one client's life: the stored source, the OAuth device sign-in, and GitHub App installation tokens and JWTs. `gitcred` answers git's credential helper protocol from your app's connections. [Credentials](docs/credentials.md) covers both.
- `github/owners` reads a GitHub owner by its account id and an organization's plan.
- `github/actions` reads a repository's runs that have not finished and a workflow's runs as `forgeapi.Run`, the latter filtered with `forgeapi.WithRunState`, and a run's jobs. It reads, relabels and deletes self-hosted runners, reads and writes runner groups, the self-hosted runner policy and the variables of a repository, an organization and an environment, lists, reads, enables, disables and dispatches workflows and reads their usage, reads the Actions inbound domains a runner host must reach, starts a whole run again, approves a fork's run and reviews a run's pending deployments.
- `gitlab/ci` starts the manual jobs a GitLab pipeline waits on.
- `gitea/actions` starts a whole Gitea or Forgejo run again and approves a Gitea run held for approval.
- `github/merge` reads a pull request's place on its branch's merge queue, the stack a merge would take with it and the queue's configuration, and merges, enqueues, arms, cancels and dequeues through them. `gitlab/merge` reads where a merge request stands on its project's merge train and the train's finished cars, and adds a merge request to the train, now or once its checks pass.
- `github/security` lists a GitHub repository's code-scanning, Dependabot and secret-scanning alerts and their places, confirms one before you record it gone, and sets an alert's state, its assignees and a secret's validity. `gitlab/security` lists a GitLab project's, group's or instance dashboard's vulnerability findings, confirms one and sets its state. The secret a secret-scanning alert holds is never read.
- `github/attestations` reads the signed statements GitHub holds about a file, such as which workflow of which repository built it. Each is a Sigstore bundle, and your tool verifies it.
- `github/apps` reads the authenticated GitHub App and its installations, deletes, suspends and unsuspends an installation, reads an installation's repositories, lists a user's installations and their repositories and adds or removes a repository on one, and converts an App manifest into the App and its key. [Extensions](docs/extensions.md) lists the extension packages.

Per-symbol detail is on [pkg.go.dev](https://pkg.go.dev/github.com/cplieger/forgeapi/v3).

## Base and extensions

The base package, `forgeapi`, holds credentials, the transport, rate limits, errors, and the operations that GitHub, GitLab, Gitea and Forgejo all serve, each answered on every product with what each product supplies stated as data. A feature fewer than all four forges have is a package of its own under each forge's directory that has it, such as `github/actions`, `github/security` or `gitlab/merge`. Where two forges' packages do one job, such as security findings or merge queues, each keeps its own types and the pair promises one row: each field's meaning and scale, and which field of each package fills it, so you can show both in one list. An extension sends every request through the base's transport, so it carries the same address policy, redaction, rate-limit handling and published prices. A feature moves into the base when all four forges have it. [Extensions](docs/extensions.md) gives the rule and the packages.

## Every call answers nil, an Error or a context error

A caller can branch on these three outcomes completely. Every operation of a client, `Open` and every extension function return a forge or library failure as the `*forgeapi.Error` pointer, so recover it with `errors.As` and branch on its code:

```go
var ferr *forgeapi.Error
if errors.As(err, &ferr) && ferr.Code == forgeapi.CodeRepoRefStale { ... }
```

`Error` carries an `ErrorKind` and a `Code`, because one HTTP status means different things per product and per operation. `Error.Retryable` says whether another attempt may succeed: a network failure other than a TLS, address-policy or proxy refusal (`CodeProxyRefused`; see [Connecting to a forge](docs/connecting.md)), a throttle, a deferral, a merge refused while the forge is still working out whether it can merge or while another merge is pending, a merge ticket not yet visible, a list that changed under its walk, and a 408, 429 or 5xx status other than 501, 505, 506, 508, 510 and 511, whose answer repeats. A credential source's refusal that ended its credential is never retryable, whatever its status: a refresh answered 429 or 5xx may have rotated the pair. `KindDeferred` is a request the library itself chose not to send, `CodeReserveHeld` or `CodePollIntervalHeld`, which you may retry on your own schedule. `KindRateLimited` is a throttle the instance answered, which you retry only once the instance's stated wait has passed. `Error.Message` is always this library's words, never the forge's own text, so never branch on it. Every error carrying a `Status` carries its answer's own figures in `Error.Pool`, `Error.Remaining`, `Error.Reset` and `Error.Secondary`, read per product as [SUPPORT.md](SUPPORT.md) lists, and a deferral carries the figures of the pool it held. On a `CodeReserveHeld` deferral, `Error.Secondary` says that a GitHub secondary limit set the end of the hold its `Reset` reads. A GitHub rate limit on a GraphQL document can arrive at `Status` 200, so branch on `Kind` and the figures, never the status. `Error.Anonymous` says the client that built the error was opened with `Connection.Anonymous`, so its limits are the instance's anonymous ones: word a throttle's hint from the `KindRateLimited` or `KindDeferred` error it describes. It is false on an error no client built, such as `ListAll`'s own, so false alone does not prove a credential. `Error.Source` marks a failure your credential source answered, with the operation not sent; its `Status` is that of the forge's answer to the source's own request, 0 where none came. A call inside a `creds` source's hold of a refusal answers that refusal again, with its `Status` and figures. Where the hold passes, its `RetryAfter` is the time it has left. Those figures are as they stood when the refusal came, so pace requests from `Client.BudgetState`, not from a repeated error. `Error` wraps no other error except `Error.Refusal`: the error your own attempt hook answered in place of sending an attempt or your credential source's own failure, each of which `errors.Is` reaches and `errors.As` does not, and which prints only as the library's fixed text, or the context's error that ended a call after its write was sent. The library declares no sentinel errors of its own.

A cancelled or expired context returns Go's own `context.Canceled` or `context.DeadlineExceeded` unchanged, so `errors.Is` works on it. A write is the exception once it was sent: the forge may have acted, so the call answers `CodeOutcomeUnknown` with the context's error in `Error.Refusal`, which `errors.Is` still finds. Each operation also runs under its own deadline, `Budget.OperationTimeout`, 20 seconds by default, which expires as `context.DeadlineExceeded` too. A Gitea or Forgejo `ListPRs`, which reads each row's checks and reviews with requests of their own, answers its rows instead when that deadline ends those reads, each row left unread marked `PartialBudget`. To tell whether your own context ended, check `ctx.Err()`.

## Unsupported by design

forgeapi leaves these out on purpose. [Non-goals](docs/non-goals.md) gives the reason for each.

- A generic request method, or routes added from outside this module
- A vendor SDK behind any of the clients
- Receiving webhooks
- Git operations such as clone, fetch and push
- A "partly supported" mark in [SUPPORT.md](SUPPORT.md). A difference between products is stated on the field it affects
- Reading a proxy from the environment
- A polling loop in the API
- The OAuth authorization-code grant. To use it, implement `CredentialSource` yourself.
- An OAuth issuer's free text, its `error_description` and `error_uri` ([RFC 6749 §5.2](https://www.rfc-editor.org/rfc/rfc6749#section-5.2)), in an error or a log line
- Revoking a GitHub device sign-in, which GitHub serves only to a client holding the OAuth application's secret
- GitHub Actions runner registration and remove tokens and just-in-time runner configurations, each a credential that registers a runner
- Uploading security analysis results or configuring a scanner
- Creating, transferring or deleting a repository
- Reading whether a Gitea or Forgejo pull request is scheduled to merge when its checks pass, so `ActionState.AutoMergeArmed` and `MergeStatus.AutoMergeArmed` answer unknown there

## Documentation

- [Connecting to a forge](docs/connecting.md) covers connections, forge detection, options and capabilities.
- [Credentials](docs/credentials.md) covers the credential interface, the static source, the credentials your app stores, the stored, device sign-in and GitHub App sources, and the git credential helper.
- [Pages and continuations](docs/pagination.md) explains paging, resuming a list and walking one whole.
- [Lists across repositories](docs/cross-repository-lists.md) covers `ListMyPRs` and `ListMyIssues`.
- [Renamed and moved repositories](docs/renames.md) says what a call answers after a move.
- [Request prices and the budget](docs/request-prices.md) covers call costs and pacing.
- [The read cache](docs/read-cache.md) covers revalidated reads and the memory bound.
- [Log lines](docs/logs.md) lists every line with its level and fields.
- [Extensions](docs/extensions.md) gives the rule between the base and the extension packages, and lists them.
- [Tested against](docs/tested-against.md) lists the measured instances and versions.
- [Testing](docs/testing.md) covers the offline and live test lanes and the live cases still pending.
- [Upgrading](docs/migrating.md) lists, for each breaking release, what changed and the edits a consumer makes.
- [Non-goals](docs/non-goals.md) explains what is left out and why.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## Disclaimer

This project is built with care and follows security best practices, but it is intended for personal / self-hosted use. No guarantees of fitness for production environments. Use at your own risk.

This project was built with AI assistance. The human maintainer defines architecture, supervises implementation, and makes all final decisions.

## License

Apache-2.0. See [LICENSE](LICENSE).
