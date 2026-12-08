# forgeapi

[![Go Reference](https://pkg.go.dev/badge/github.com/cplieger/forgeapi/v4.svg)](https://pkg.go.dev/github.com/cplieger/forgeapi/v4) [![Go version](https://img.shields.io/github/go-mod/go-version/cplieger/forgeapi)](https://github.com/cplieger/forgeapi/blob/main/go.mod) [![Mutation](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/cplieger/forgeapi/badges/mutation.json)](https://github.com/cplieger/forgeapi/issues?q=label%3Agremlins-tracker)

forgeapi lets your Go code read and write pull requests, issues, merges, checks, releases and labels on GitHub, GitLab, Gitea and Forgejo through one set of types.

It replaces four API clients and the differences in routes, field names and value shapes you would otherwise handle. It reads no file contents and writes no comments or reviews, only counting them. It is at v3 and is licensed under Apache-2.0. It depends only on filesafe, httpcache, httpclient, jsonx, masked, textsafe, ssrf and urlform, eight modules by the same author.

## Why use it

forgeapi is built for Go tools that span several forges.

- Each operation is one method with the same result types on all four products. A field a product does not supply keeps its zero value, the unknown member for an enumeration.
- Each operation's godoc lists its route, request cost and differing fields per product, and [SUPPORT.md](SUPPORT.md) maps operations to products.
- It serves github.com, gitlab.com, and Gitea and Forgejo instances. GitHub Enterprise Server and self-managed GitLab run the same code but were not [measured](docs/tested-against.md).
- A client [paces itself to the rate limit](docs/request-prices.md), [revalidates what it read before](docs/read-cache.md) where the forge sends validators, so an unchanged REST list on GitHub costs no request when the request carries an `Authorization` header (GraphQL documents are never cached, and a list reaching several organisations is revalidated only on a GitHub App's token), and [reports a repository that moved](docs/renames.md).
- `creds` runs the OAuth device flow on GitHub and GitLab and refreshes tokens, and mints GitHub App installation tokens from the App's key. `gitcred` hands stored tokens to git.

Consider [go-github](https://github.com/google/go-github) if you target GitHub alone and want services that mirror its API documentation. Consider [go-scm](https://github.com/drone/go-scm) if you need Bitbucket, Gitee or Gogs, or comment and file endpoints. Consider [git-pkgs/forge](https://github.com/git-pkgs/forge) if you need reviews, branches, Bitbucket Cloud or Gerrit, or a command-line tool.

## Install

```sh
go get github.com/cplieger/forgeapi/v4@latest
```

## Usage

```go
client, err := forgeapi.Open(ctx, forgeapi.Connection{
    WebBaseURL: "https://github.com",
    Credential: cred,
})
if err != nil {
    return err
}
defer client.Close()

repos, err := client.ListRepos(ctx, forgeapi.WithPageBound(1))
if err != nil {
    return err
}

prs, err := client.ListPRs(ctx, repos.Items[0].Ref, forgeapi.WithState(forgeapi.ListStateOpen))
```

[example_test.go](example_test.go) holds the compiling form, with a credential source and error handling.

The `github`, `gitlab` and `gitea` packages each hold one client, and `gitea` serves Forgejo too. A client asks its `CredentialSource` for a token on every request, so a rotating token and a static one use the same code. Take each `RepoRef` from a call such as `ListRepos` rather than building one, because it carries its family's own spelling of the repository path. Call `Close` when you are done, to release the client's connection pool.

- `families.Open` detects which forge a URL points at and returns a `forgeapi.Core`. [Connecting to a forge](docs/connecting.md) covers what detection costs.
- An instance on a private network or on plain `http` is refused until you pass `forgeapi.WithPrivateAddresses(true)` or `forgeapi.WithPlaintextHTTP(true)`. Plain HTTP sends the token and every request in cleartext.
- `forgeapi.WithMutations(false)` makes a client read-only. In tests, `forgeapi.WithWireTransport` takes an `http.RoundTripper` that answers requests without a network.
- The `creds` package `Example` signs a user in and builds a client on the stored credential. Let only one process refresh tokens from a store, because two can lose a rotated token and force the user to sign in again. [Credentials](docs/credentials.md) covers the store, the git credential helper and GitHub App credentials.

## API

- `Core` is what every client satisfies. It joins nine interfaces, `Identity`, `Repos`, `PullRequests`, `Merges`, `Checks`, `Issues`, `Capabilities`, `Governor` and `Labels`, plus `Close`. Declare the narrowest one your code uses.
- `Releases` sits outside `Core`, and all three clients implement it. Reach it from a `Core` with a type assertion such as `rel, ok := client.(forgeapi.Releases)`.
- The writes are `CreatePR`, `ClosePR`, `ReopenPR`, `MergePR`, `CancelAutoMerge`, `RerunFailedChecks`, `RerunFailedRun`, `CreateIssue`, `CloseIssue`, `ReopenIssue`, `AddLabels`, `RemoveLabels` and `CreateRelease`. Every other operation reads.
- `Checks.CommitStatus` returns a commit's combined check verdict. `Checks.ListRuns` lists GitHub Actions runs, GitLab pipelines, and Gitea and Forgejo Actions runs.
- `Connection` describes an instance, `RepoRef` and `PRRef` address a repository and a pull request, and `Option`, `ListOption` and `ReadOption` configure a client, a list call and a single read.
- Every list answers a `Page` with a `Next` cursor, and [Pages and continuations](docs/pagination.md) covers short pages and resuming.
- `PersonAction` marks a call as a person's action: its writes, and the reads around them, pass the mutation reserve, and a write outside it is held at the reserve. `WithAttemptHook` sees every attempt a client sends, with `Attempt.Write` marking a write and `Attempt.Person` the mark, and may refuse one before it is sent. `BudgetState.Pools` and `Client.PoolOf` report the rate-limit pools a client draws on. [Request prices and the budget](docs/request-prices.md) covers all of these.
- `github.ReadLimit` reads a GitHub answer's rate-limit facts, its figures and whether it is a limit and a secondary one, the same way the `github` client's `Error` and the GitHub App mint read them, for a caller with its own wire. `github/githubtest` holds GitHub's rate-limit answers, on REST and on GraphQL documents, as cases to run a classifier against, each with the `Effect` the classifier should answer. [Request prices and the budget](docs/request-prices.md#reading-a-github-rate-limit) covers both.
- `ParseRemote` reads a git remote, in its URL or scp form, as the `Remote` it names, so every spelling of one repository answers one `Remote.Key`. [Connecting to a forge](docs/connecting.md#repository-identifiers) covers it.
- `creds` holds the device flow, `StoredSource` over the file store or over your own `Backend` through `NewStore`, and `AppKey` and `AppSource` for GitHub App credentials. `gitcred` holds the git credential helper.

Per-symbol detail is on [pkg.go.dev](https://pkg.go.dev/github.com/cplieger/forgeapi/v4).

## Every call answers nil, an Error or a context error

A caller can branch on these three outcomes completely. Every operation of a client, and `families.Open`, returns a forge or library failure as the `*forgeapi.Error` pointer, so recover it with `errors.As` and branch on its code:

```go
var ferr *forgeapi.Error
if errors.As(err, &ferr) && ferr.Code == forgeapi.CodeRepoRefStale { ... }
```

`Error` carries an `ErrorKind` and a `Code`, because one HTTP status means different things per product and per operation. `Error.Retryable` says whether another attempt may succeed: a network failure other than a TLS or address-policy refusal (see [Connecting to a forge](docs/connecting.md)), a throttle, a deferral, and a 408, 429 or 5xx status other than 501, 505, 506, 508, 510 and 511, whose answer repeats. `Error.Message` is the forge's own text, so never branch on it. Every error carrying a `Status` carries its answer's own figures in `Error.Pool`, `Error.Remaining`, `Error.Reset` and `Error.Secondary`, read per product as [SUPPORT.md](SUPPORT.md#rate-limit-figures) lists, and the governor's deferral carries the figures of the pool it held. A GitHub rate limit on a GraphQL document can arrive at `Status` 200, so branch on `Kind` and the figures, never the status. `Error` wraps no other error except `Error.Refusal`: the error your own attempt hook answered in place of sending an attempt, your credential source's own failure, or the context's error that ended a call after its write was sent. The library declares no sentinel errors of its own.

A cancelled or expired context returns Go's own `context.Canceled` or `context.DeadlineExceeded` unchanged, so `errors.Is` works on it. A write is the exception once it was sent: the forge may have acted, so the call answers `CodeOutcomeUnknown` with the context's error in `Error.Refusal`, which `errors.Is` still finds. Each operation also runs under its own deadline, `Budget.OperationTimeout`, 20 seconds by default, which expires as `context.DeadlineExceeded` too. A list that makes a further read per row, the checks and reviews on a Gitea or Forgejo pull-request list or the forks on a GitLab `ListMyPRs`, returns its rows instead when that deadline ends those reads, each row left unread marked `PartialBudget`. To tell whether your own context ended, check `ctx.Err()`. The `creds` file store and the `gitcred` helper return ordinary Go errors when a read or write fails.

## Unsupported by design

forgeapi leaves these out on purpose. [Non-goals](docs/non-goals.md) gives the reason for each.

- A generic request method, or routes you add to a client
- A vendor SDK behind any of the clients
- Receiving webhooks
- Git operations such as clone, fetch and push
- A "partly supported" mark in [SUPPORT.md](SUPPORT.md). A difference between products is stated on the field it affects
- Reading a proxy from the environment
- A polling loop in the API
- Code scanning
- The OAuth authorization-code grant. To use it, implement `CredentialSource` yourself.

## Documentation

- [Connecting to a forge](docs/connecting.md) covers connections, forge detection, options and capabilities.
- [Pages and continuations](docs/pagination.md) explains paging and resuming a list.
- [Lists across repositories](docs/cross-repository-lists.md) covers `ListMyPRs` and `ListMyIssues`.
- [Renamed and moved repositories](docs/renames.md) says what a call answers after a move.
- [Request prices and the budget](docs/request-prices.md) covers call costs and pacing.
- [The read cache](docs/read-cache.md) covers revalidated reads and the memory bound.
- [Credentials](docs/credentials.md) covers sign-in, token refresh, the store, the git credential helper and GitHub App installation tokens.
- [Tested against](docs/tested-against.md) lists the measured instances and versions.
- [Non-goals](docs/non-goals.md) explains what is left out and why.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## Disclaimer

This project is built with care and follows security best practices, but it is intended for personal / self-hosted use. No guarantees of fitness for production environments. Use at your own risk.

This project was built with AI assistance. The human maintainer defines architecture, supervises implementation, and makes all final decisions.

## License

Apache-2.0. See [LICENSE](LICENSE).
