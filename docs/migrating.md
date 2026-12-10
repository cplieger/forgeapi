# Upgrading

This page lists, newest first, what each breaking release of forgeapi changed and the edits a consumer makes for it. Do the edits of every release between your version and the new one, oldest first.

## Upgrading to the v3 dev tag after v3.0.0-dev.17

This dev tag moves forgeapi's transport to `github.com/cplieger/go/httpclient/v2` and `github.com/cplieger/go/ssrf/v2`, whose errors keep the address dialled, the port and the bytes a peer sent behind accessors, so a transport failure's `Error.Message` no longer carries them, and forgeapi's own words for it no longer name the host. It also takes `jsonx` `v1.2.0-dev.3`, which refuses JSON text that is not Unicode. `Code`, `Kind`, `Retryable` and `Status` are unchanged for every failure that existed before; the API is unchanged.

### Edits, in order

1. Expect `CodeUnreachable` to read `cannot reach the forge: <reason>` in `Error.Message`, and in `Error()` after the code, where `<reason>` is exactly one of `the host name did not resolve`, `nothing accepted the connection`, `the connection was closed or reset`, `the attempt timed out`, `malformed HTTP response`, `malformed response header` or `transport failure`, in place of the network library's text and the host's name. `transport failure` covers every failure the others do not name, a proxy refusing the tunnel included. A version read past its bound reads `cannot reach the forge: the version read outlived its bound of <duration>`. A log or alert rule keyed on the old text, or on the host, a resolver's address, a dialled IP or a peer's bytes in it, keys on `Code` and `Kind` instead; the `forgeapi request` log line still names the instance in its `instance` attribute.
2. Expect `CodeTLSRefused` to read exactly one of `tls: certificate signed by unknown authority`, `tls: certificate is not valid for the host`, `tls: certificate is not valid`, `http: server gave HTTP response to HTTPS client` or `transport failure` (a malformed record, an alert the peer sent or any other handshake failure), never a certificate's names; `CodePrivateAddressRefused` at dial to read `the address dialled is outside this connection's address policy`, `CodeRedirectPortRefused` at dial `the port dialled is outside this connection's allowlist`, and any other address check refusal `the address check refused the address dialled`, none naming the host, the IP or the port.
3. Expect a body read cut short, and a write that was sent and got no answer (`CodeOutcomeUnknown`), to read `lost the answer from the forge: <reason>` with the reasons of step 1, never the socket's addresses, the `forgeapi request` log line's `error` and `retried_on` attributes to carry the same words, and the address check's own debug line through your logger to carry no `error` attribute.
4. Expect an answer whose JSON holds invalid UTF-8 or an escaped surrogate with no partner, such as `"\ud800"`, in a string or a member name, to be refused with `CodeValidation`, `KindUpstream` and `Retryable` false, sent once, where v3.0.0-dev.17 decoded it with the bad text replaced by U+FFFD. A noncharacter such as U+FFFE is valid Unicode and still decodes.
5. If your module also requires `github.com/cplieger/go/httpcache` or `github.com/cplieger/go/jsonx`, your build moves to `httpcache` `v1.2.0-dev.3` and `jsonx` `v1.2.0-dev.3` with this tag: read their upgrade pages, since `httpcache` with a nil next no longer follows `HTTP_PROXY` or `HTTPS_PROXY`, and `jsonx` decoding into a map or an `any` now refuses only an exact repeated key.

## Upgrading to the v3 dev tag that rebuilds the API (from v3.0.0-dev.16)

This dev tag rebuilds forgeapi's API on the same module path, `github.com/cplieger/forgeapi/v3`, with no shim, alias or forwarding package. It carries the transport, the credential interface with a static token source, and the base reads on GitHub, GitLab, Gitea and Forgejo: owners and repositories, `Whoami`, `GrantCaps`, paging with `ListAll`, `ReadLimit` and the attempt hook, plus the `github/owners` extension.

### Check first whether you can take it

One module path means one forgeapi version per build, so a consumer cannot take part of this tag and keep the rest on `v3.0.0-dev.16`. These are removed with no replacement in this tag:

- the `creds` package (App keys, the OAuth device flow, installation tokens and stored sources) and `gitcred`;
- the pull-request, issue, label, check, run, merge and release operations;
- the `families`, `github`, `gitlab` and `gitea` client packages, replaced by `forgeapi.Open`.

If any part of your code uses one of them, stay on `v3.0.0-dev.16`: later dev tags bring the credential track and the work-item operations back, each with its own section here. A consumer on a personal access token, or on a token source of its own, can take this tag now.

### What stays

`CredentialSource` keeps its three methods unchanged, `Token(ctx context.Context) (string, error)`, `Kind() CredKind` and `State() CredState`, with the optional `Discard(token string) (retry bool)` (now the exported `Discarder`) and the new optional `BoundSource` (`Destination() Destination`). A source written against an earlier dev tag keeps its method shape.

### Edits, in order

1. Replace `CredKindStaticPAT` with `CredKindStatic`; its text spelling is `static`.
2. Replace a static token held in a `creds` record with `forgeapi.NewStaticSource(conn, token)`, `token` a `masked.Secret`; it refuses a zero token and a `conn` that already sets `Credential` or `Anonymous` with `CodeConnectionInvalid` before any request, and implements `BoundSource` through `forgeapi.DestinationOf`.
3. Replace `WithCredentialSource(src)` with `Connection.Credential`, and set `Connection.Anonymous: true` on a connection with no credential; neither or both is refused `CodeConnectionInvalid`, and an anonymous connection setting `Headers`, a client certificate or a proxy login is refused the same before any request.
4. Expect `Open` to refuse a `BoundSource` whose `Destination()` names another web base, API base or address containment.
5. Expect a `Connection` printed through fmt or slog, or encoded with `json.Marshal`, to show each URL's userinfo and query as `redacted`, drop its fragment, print a URL with no host, or with userinfo the URL parser does not separate (`user:pass@host`, `http://user:12#rest@host`), as `redacted` whole, and keep only the `CERTIFICATE` blocks of `CABytes` and `ClientCert`; decode no stored connection from that JSON.
6. Expect `CodeReconnectRequired` with nothing sent where a source's `Token` answers an empty token with a nil error, and where it later answers a different token than its first: this tag carries static sources only, so open a new client for a new token.
7. Read `Error.Refusal` with `errors.Is` or `errors.As`: `json.Marshal` of an `*Error` omits it, since it holds a hook's or a source's own error.
8. Expect a source's own error to answer `CodeSourceFailed` with fixed text, a fresh `DiagID` and `Error.Source` true: its text is never rendered, `errors.Is` still matches a sentinel it wraps, and `errors.As` no longer reaches it.
9. Replace `families.Open(ctx, conn, ...)` with `forgeapi.Open(ctx, conn, ...)`, and `github.New`, `gitlab.New` and `gitea.New` with `forgeapi.Open` and `Connection.Family` set; a pinned family whose first answer lacks its witness answers `CodeFamilyMismatch`.
10. Replace `forgeapi.Core`, the role interfaces (`Identity`, `Repos`, `Capabilities`, `Governor` and the rest) and any type assertion on them with `*forgeapi.Client`.
11. Use `forgeapi.GitHubDotCom`, `forgeapi.GitLabDotCom` and `forgeapi.Codeberg` for those instances, and drop any host rule of your own for them.
12. Expect a GitHub web base naming github.com with a port other than 443, a path or plain `http`, and no `APIBaseURL`, to derive `<web base>/api/v3` as an Enterprise Server does, where earlier dev tags sent it to `https://api.github.com`; only an `https` origin of `github.com`, `www.github.com` or `api.github.com` on the default port with no path uses that API.
13. Replace `Client.ConnectionCaps(ctx)` with `Client.Caps()`, which sends nothing, and `ProductGitHub` with `ProductGitHubCom` or `ProductGHES`.
14. Replace reads of `Caps[k]` and `Ev[k]`, and any `range` over them, with `s, ev := x.Support(k)` in each scope, walking `ConnectionCapabilities()`, `GrantCapabilities()` or `RepoCapabilities()`; `Capability` is now `ConnectionCap`, `GrantCap` and `RepoCap`, and `Error.Capability` is a `ConnectionCap`.
15. Replace `RepoAffordances.HasIssues` and `.CanPush` with `a.Support(forgeapi.CapHasIssues)` and `a.Support(forgeapi.CapCanPush)`, and the `ConnectionCaps.RerunScope` and `RerunScopeEv` fields with the method `scope, ev := c.Caps().RerunScope()`.
16. Remove reads of `RepoAffordances.MergeTrain` and `CapMergeTrain`; their replacement arrives with the merge path in a later dev tag.
17. Replace `Successor` on `Error` and `Page` with `Moved` (a `*Move`), and expect `RepoAffordances` on a moved repository to answer `KindMoved`, while `ReadRepo` answers the repository from its new home, which its `Ref` names.
18. Read `Error.Needs` as a `[]string`.
19. Add `KindDeferred`, `KindMoved` and `KindUnsupported` to any exhaustive switch over `ErrorKind`, and compare kinds by name, since the members renumber.
20. Store `ErrorKind`, `Product` and `PartialReason` by their `String` spelling, never their integer, and convert an integer stored by an earlier dev tag by its name there: `Product` 2, 3 and 4 (GitLab, Gitea, Forgejo) now read as `ProductGHES`, `ProductGitLab` and `ProductGitea`, and `PartialReason` 5, 6 and 7 (`PartialLabelsNotApplied`, `PartialResultWindow`, `PartialForbidden`) as `PartialResultWindow`, `PartialSSOWithheld` and `PartialTokenScoped`.
21. Expect `CodeReserveHeld` and `CodePollIntervalHeld` on `KindDeferred`, a request this library chose not to send at status 0, retryable on your own schedule once its `RetryAfter` passes; `KindRateLimited` now means only that an instance answered a throttle, which is not retryable until the instance says so.
22. Expect `CodeCapabilityUnsupported` on `KindUnsupported`, where earlier dev tags answered `KindUnknown`.
23. Expect a list the reserve holds whole to answer `CodeReserveHeld`, where earlier dev tags answered an empty page marked `PartialRateLimited`, and a read held inside a call that already has rows to mark them `PartialReserveHeld` with `Partial.Pool` set.
24. Replace `ActionReads(ctx, n)` with `PersonAction(ctx, reads)`, `reads` from 0 to 20: an app whose background writes succeeded on a low reserve now sees them held, because a write, or a counted preflight, outside `PersonAction` is held at the reserve with `CodeReserveHeld`.
25. Replace `Counters.ReadDeferred` with `Counters.Deferred`, which fires when the governor defers an attempt at the reserve, on a spent pool or on a rate-limit hold an answer stated, a write included, never on a poll-interval hold, with the same family and operation arguments.
26. Replace `WithAttemptObserver`, `WithRequestObserver` and `Mutates(req)` with `WithAttemptHook(AttemptHook{Before, After})`, reading `Attempt.Write`, `Answer.Limit` and `Answer.Cost`, and merge a pending quota into the known one, idempotently, where `Attempt.Joined` names one.
27. Expect a followed redirect hop to be an attempt of its own, with the redirected attempt's `Try`, its own `Seq` and one `After`, and a retry the hook refuses to answer the earlier attempt's error with `Error.Refusal` set.
28. Replace `github.ReadLimit` and `github.RateLimit` with `forgeapi.ReadLimit(product, status, header, body)` and `forgeapi.Limit`, which read every product, and on GitHub read a `graphql` answer whose body carries errors and no data as the client does, so a GraphQL limit answered at 200 reads `Limited`.
29. Replace `PoolOf(req *http.Request)` with `PoolOf(variant string) (pool string, ok bool)`, named from the operation before any answer; the Gitea family answers `forgeapi.PoolService`.
30. Remove `forgeapi.Resolve`, `ResolveList`, `ResolveRead`, `Settings`, `ListSettings` and `ReadSettings`; pass options to `Open` and to each call.
31. Remove `WithRefreshLead`, `DefaultRefreshLead`, `WithRotationCursor`, `BudgetState.RotationCursor`, `WithStatusPages`, `WithStatusReadsPerInterval`, `WithStatusTimePerInterval` and their defaults, and the `Counters` fields `CapabilityContradicted`, `HelperDecline`, `HelperErase`, `NonDurableCredentialWrite` and `RefreshOutcome`.
32. Remove reads of `PartialForbidden`, `PartialLabelsNotApplied` and `Page.Indexed`, which no operation in this tag answers.
33. Read `ListRepos` rows' `ForgeID` and `Owner` (with its kind), `Account.ID` and `Account.Credential`, and `Page.Total` where the forge states it; a row the forge answers without an id or owner fails the page with `CodeValidation`.
34. Expect an answer whose JSON repeats a member name, names matched case-folded as Go's decoder matches them, to be refused with `CodeValidation`, with no knob; the refusal is permanent, because the same body comes again, so a retry cannot succeed and this library sends the request once.
35. Expect a body of more than 100,000 JSON elements, which earlier dev tags decoded up to 500,000, to be refused with the same permanent `CodeValidation`.
36. Expect `CodeResponseTooLarge` with `Retryable` false and its status and figures kept, where earlier dev tags retried it on a 5xx.
37. Expect a connection with a credential, a header or a proxy login to speak HTTP/1 alone, at one TCP and TLS handshake per request with no idle connection kept, on every operating system other than Linux and on Linux where `/proc/self/environ` cannot be read, because Go's HTTP/2 debug log can print request headers.
38. Expect a GitHub connection to read `GET /versions` once before its first REST request and pin `X-GitHub-Api-Version: 2026-03-10` only where the instance serves it; a pinned 400 or 410 without the version echo answers `CodeAPIVersionRetired`.
39. Remove `github.APIVersion` and `github.APIVersionHeader`, which have no replacement: the client chooses the pin, and `X-GitHub-Api-Version` is a header `Connection.Headers` may not set.
40. Remove `Cookie`, `Private-Token`, `Job-Token`, `Sudo`, `Idempotency-Key` and `X-Idempotency-Key` from `Connection.Headers`; they are refused `CodeHeaderReserved` by `Open`, `DestinationOf` and `NewStaticSource`, and a header name with a byte outside HTTP's token characters is refused `CodeConnectionInvalid` by the same three.
41. Give GitLab an `APIBaseURL` ending in `/api/v4`; any other is refused `CodeConnectionInvalid`, and GitLab documents go to `/api/graphql` on the API host.
42. Expect a redirect off the request's own endpoint to be refused `CodeRedirectRefused` before the hop, and a write answered with a redirect to be refused `KindMoved` naming the new home.
43. Expect a write that was sent and got no readable answer to answer `CodeOutcomeUnknown`; it is never sent again, so read the state before writing again.
44. Expect an `https` proxy to be shown no client certificate.
45. Write every host outside ASCII in its punycode form: a web base, an API base or an `https` proxy whose host is not ASCII is refused `CodeConnectionInvalid` at `Open` and by `DestinationOf`, and a redirect hop to one is refused `CodeRedirectRefused` before it is sent.
46. Expect GitLab's `CapCanPush` to answer `SupportYes` only where the project role allows a push and the token states `api` or `write_repository`, `SupportUnknown` for any other token, and `SupportNo` on an archived project; the first such answer on a client reads `GET /personal_access_tokens/self` once.
47. Expect a `RepoRef` whose `Family` names another family than the client's, and a GitLab selector with no namespace, to be refused `CodeRepoRefInvalid` before any request, by `ReadRepo` with `ByRef`, `RepoAffordances` and `ValidateSelector`.
48. Expect a `ReadRepo` or `ListRepos` owner on Forgejo and on Gitea before 28 to be `OwnerUnknown`, its `ForgeID` and `Login` set, where the instance refuses the token the owner read with a 403, as both products refuse a token without the organization or user scope.
