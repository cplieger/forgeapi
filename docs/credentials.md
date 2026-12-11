# Credentials

This page covers how a client gets its token: the `CredentialSource` interface, the static source the library ships, and what a source of your own must do. Read it before you connect a client to an account.

## What the dev tags provide

The current dev tags offer no GitHub App key, OAuth device flow, installation token or stored-source authentication until its credential track lands in a later dev tag. A tool on a personal access token, a group or project token, or an OAuth token it obtains itself can build on them now with `NewStaticSource` or a source of its own. A tool that needs the library to sign a user in, refresh a token, mint an App installation token or keep credentials in a store stays on `v3.0.0-dev.16` for that part until the credential track's tag.

## The interface

A `Connection` carries its credential in `Connection.Credential`, a `CredentialSource`:

- `Token(ctx)` answers the token to send. The client calls it for each request whose route needs a credential and sends only the first token it answers ([the first token](#what-the-client-holds-a-source-to)). It must be safe for concurrent use.
- `Kind()` answers the `CredKind`: `CredKindStatic` for a token that never rotates, `CredKindRotatingOAuth` for an OAuth grant with an expiry, which your source refreshes and a new client takes, `CredKindAppInstallation` for a GitHub App installation token, `CredKindAppJWT` for a GitHub App's own JWT.
- `State()` answers the `CredState`, so you can show a connection that needs reconnecting before a request fails.

A connection with no credential sets `Anonymous: true` instead. `Open` refuses a connection that sets neither, or both, with `CodeConnectionInvalid`. [Connecting to a forge](connecting.md#the-connection) covers what an anonymous connection may call.

A source may also have either or both of two optional methods, which the client finds by type assertion:

- `Discard(token string) (retry bool)`, the `Discarder` interface. The client calls it when the instance answers 401 to a request that carried `token`. While it answers true, the client sends the request again within the operation's deadline: a read after 1 second and then 2 seconds, three sends at most, and a write whose operation permits it once, after 1 second. Every other write is sent once and answers the 401.
- `Destination() Destination`, the `BoundSource` interface. `Open` compares it with the connection's own destination before any request and refuses a difference with `CodeConnectionInvalid`, so a source built for one instance is never sent to another.

A source of kind `CredKindAppInstallation` or `CredKindAppJWT` needs `Family: FamilyGitHub` and HTTPS on both bases, whatever `WithPlaintextHTTP` says, and goes only to GitHub's API root for the web base.

## The static source

`forgeapi.NewStaticSource(conn, token, opts...)` builds the source of one token that never changes, for the connection and options the client will be opened with. The token is a `masked.Secret` from [`github.com/cplieger/go/masked`](https://pkg.go.dev/github.com/cplieger/go/masked), built with `masked.NewSecret(token)`.

- It refuses a zero token, and a `conn` that already sets `Credential` or `Anonymous`, with `CodeConnectionInvalid` and nothing sent. It refuses what `DestinationOf` refuses for the connection.
- Its kind is `CredKindStatic` and its state `CredValid`. It has no `Discard`, so a 401 answers after one send.
- It is a `BoundSource`: a client opened on another web base, API base or containment than the one it was built for is refused.
- It prints, logs and encodes as its kind and web base, never its token.
- The client sends its token as `Authorization: Bearer`.

[example_test.go](../example_test.go) builds one and opens a client on it.

## The destination

`forgeapi.DestinationOf(conn, opts...)` answers the `Destination` a connection's requests go to: the canonical web base, the API base, and a digest of what reaches them, the CA bundle, the client certificate and key, the proxy and its login, each connection header, and the private-address and plaintext options. `Credential` is not part of it. A source of your own that holds a token for one instance builds its destination this way when it is created and answers it from `Destination`.

The API base is explicit where the connection names `APIBaseURL`, pins `Family` or names a known instance, and derived otherwise. A derived destination never equals an explicit one, so build the source from the same connection the client is opened with. The digest is keyed per process, so two destinations compare equal only inside one process.

## What the client holds a source to

- **The first token.** A client keeps the first non-empty token its source answers. A later call answering another token fails with `CodeReconnectRequired` and `KindUnauthorized`, and the client sends nothing more with that source: open a new client to take the new token. This keeps one client on one account, so its read cache and rate-limit figures never mix two credentials.
- **No empty token.** A source answering an empty token with no error fails with `CodeReconnectRequired`, nothing sent, so an authenticated call never goes out as an anonymous one.
- **No raw source error.** A source's own failure answers with `Error.Source` true, `Status` 0 and nothing sent. A plain error answers `CodeSourceFailed`, retryable, with the library's fixed text "the credential source failed". A `*forgeapi.Error` keeps its kind, a code `Codes()` lists, its retry facts and its rate-limit figures, with the fixed text "the credential source refused". Either way the source's error is kept behind `Error.Refusal` for `errors.Is` only, and it prints, logs and encodes as the fixed text, because its own text can hold a secret the library never saw. A forge's refusal of the token is the only `KindUnauthorized` with `Source` false, and it carries the forge's `Status`.
- **The caller's context.** A source answering the operation's own context error after that context ended returns it unchanged, as every operation does.
- **A write after its preflight.** A write that read its target first is not sent while the source's `State` answers `CredRefreshing` or `CredReconnectRequired`, so a refresh never sits between the read and the write: it answers `CodeSourceFailed` with nothing sent.

## The GitHub API version

A GitHub connection reads `GET /versions` once before its first REST request and pins `X-GitHub-Api-Version` where the instance serves the version the library uses. That read carries the connection's credential like any other.
