# Pages and continuations

This page covers how a list call pages, how to resume a walk and how to walk a list whole. Read it before you walk a long list or store a cursor between runs.

## Pages

Every list answers a `Page`. It holds the `Items`, a `Next` cursor that `WithAfter` continues the walk from, a `Partial` that is nil when the page holds everything asked for, a `Total` where the forge states the count of the whole list, and `Indexed` where the page was read from a search index that can lag the records, which [Lists across repositories](cross-repository-lists.md#rows) covers.

A page can hold fewer rows than `WithPageBound` asked for and still carry `Next`. A family asks for fewer rows where its instance serves fewer: Gitea and Forgejo ask for at most the page size the instance states, GitHub's `ListReleases` asks for at most 25 rows, and the GitHub documents behind `ListPRs` and `ListMyPRs` ask for at most 30 and 15 rows, sizes measured to answer within GitHub's own limits. `WithVisibility` drops rows after they are read where the forge cannot filter them. So walk until `Next` is empty. On GitHub, a full page of `ListRepos` answered from the [read cache](read-cache.md) always carries `Next`, so such a walk can end on a page with no row.

Some lists read the `Link` header. On GitHub, the lists read over REST page by number, `ListOwners` and `ListRuns` among them, read from it whether a page follows, and a list paged by cursor, such as the Dependabot alerts `github/security`'s `ListFindings` reads, takes its next cursor from it. GitHub's `ListDir` reads none: it reads the directory's tree once and cuts it into pages itself. On GitLab, the repository tree walk behind `ReadFile` and `ListDir` takes its next page from the `Link` header.

The library reads the whole `Link` header of such a page. The page fails with `CodeAnswerMismatch` where the library cannot parse the header, where two links name a next page, or where the next link carries an anchor. Such a header can neither prove the list complete nor show what follows.

A partial page names its `PartialReason`:

- `PartialPaginationCap`: the call reached its page bound, `WithListPages`. It always arrives with `Next`, so ask for the next page.
- `PartialRateLimited`: the instance throttled a read the call needed, and the rows that read would have filled are marked.
- `PartialReserveHeld`: the library held a read inside a call that already had rows, rather than spend the reserve `WithMutationReserve` keeps, and sent nothing for it. `Partial.Pool` names the held pool. A whole call held answers `CodeReserveHeld` instead.
- `PartialSSOWithheld`: GitHub left out the rows of organizations whose SAML single sign-on the token is not authorized for. The rows read and `Next` are kept.
- `PartialTokenScoped`: the credential reaches only part of what the account belongs to, such as a fine-grained token listing owners. A retry does not change it.
- `PartialGraphQLPartial`: a GraphQL document answered rows and errors together, so its own rows are in question.
- `PartialResultWindow`: the route stopped serving rows while its own stated count says more, and no continuation reaches them, so the list holds more rows than the route serves. It arrives without `Next`, on the page where the walk ends. `Partial.Fetched` counts every row the route served over the whole walk, and `Partial.OmittedAtLeast` is a lower bound on the stated rows it did not serve. GitHub serves at most 1,000 workflow runs per status filter ([List workflow runs for a repository](https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository)), so `github/actions`' `ListQueuedRuns`, and `ListWorkflowRuns` under `WithRunState`, answer it. On GitHub, `ListMyPRs` and `ListMyIssues` read a search that serves at most 1,000 results and end a walk this way. On Gitea and Forgejo, `ListRuns` ends a walk this way when a page serves no row while the stated total says more.
- `PartialProfileHidden`: GitLab answered an empty list of a user's projects, which is also its answer for a user whose profile is private, so `ListRepos` and `ListMyIssues` under that user's `WithOwner` cannot prove the user has no projects or no issues. Under `WithVisibility`, `ListRepos` reads one unfiltered project first and marks the page only where that read is empty too.
- `PartialBudget`: a per-operation bound stopped the work. `github/actions`' `ListQueuedRuns`, and `ListWorkflowRuns` under a run state GitHub spells several ways, answer it where `WithListPages` cut one of their walks. On Gitea and Forgejo, a `ListPRs` row whose checks and reviews the client did not read, because `WithStatusReadsPerInterval` or `WithStatusTimePerInterval` ran out or the operation's deadline ended, carries it on the row, as [Request prices and the budget](request-prices.md#pull-request-rows) explains.

A row or an answer can carry its own `Partial` where the page has none. On GitHub, a fine-grained token without the Checks permission cannot read check runs, so `CommitStatus` on a private repository answers the statuses with `PartialForbidden` and its state `CheckUnknown`, and a `ListPRs`, `ListMyPRs` or `ReadPR` row carries `PartialForbidden` with its checks unknown while the page stays whole. `CreateIssue` answers the issue with `PartialLabelsNotApplied` where the forge made it without some of the labels it named.

## Runs since a time

`WithSince` holds `ListRuns` to the runs created at or after a time, read at whole seconds, because every product stamps a run's creation at whole seconds. GitLab filters on its side. GitHub serves a created filter through a result window of 1,000 runs, ending with the whole page that reaches it. A walk that reaches the window goes on under a created range from the bound to the oldest second the walk has reached, so a page can hold no row and still carry `Next`. Where one second holds more runs than the window and neither range serves them all, the walk's last page carries `PartialResultWindow` counting the runs it did not answer.

On Gitea and Forgejo the run route has no time filter, so a bounded walk drops the older rows from each page. Both answer runs newest id first, so the walk ends, complete, at the first page whose every run was created more than a minute before the bound. The minute absorbs a host clock stepped back between two runs. Gitea before 28 sends no creation time, so a bounded walk there fails with `CodeRunUndated`.

## Walking a list whole

`forgeapi.ListAll(ctx, list, key, opts...)` walks a list from its first page to its last and answers every row, or no rows and an error, for a caller that applies a list whole or not at all. `list` is a list method value, such as `client.ListRepos`, and `key` answers a row's own identity, such as a repository's `ForgeID`.

- A nonempty `WithAfter` in `opts` that `ValidateCursor` passes is refused with `CodeRequestInvalid` before any request, since a walk begun past the first page answers only the rest of the list; one it refuses answers `CodeCursorInvalid`.
- A page whose repository moved ends it with `CodeRepoRefStale` and `KindMoved`, carrying the page's `Move`.
- A page that answers an error ends the walk with that error, and a context ended between pages with the context's error.
- A page partial for any reason but `PartialPaginationCap`, or a continuation the walk already asked, ends it with `CodeListIncomplete`. `PartialReserveHeld` ends it with `CodeReserveHeld` and `KindDeferred`, as a held call does.
- A key met twice, pages stating different totals, or a row count other than the stated total ends it with `CodeListChanged`.

Equal counts and unique keys do not prove a list whole: a row that left and another that joined between two pages show neither. Before you retire a stored row the walk lacks, read it by its address to confirm it is gone.

## Continuations

A continuation is at most 4,096 bytes of ASCII letters, digits and `-_.=:`. A URL path segment carries it without escaping; in a query string, encode it with the rest of the query, since `url.Values.Encode` escapes `=` and `:`. `ValidateCursor` checks the length and the bytes without reading it; the call a continuation is handed to checks the rest, as the next paragraphs say. A forge position too long for that, such as GitLab's page token for a page that ends on an entry whose path runs to thousands of bytes, is refused with `CodeAnswerMismatch` on that page.

Pass a `Next` back only to the call that produced it, on a client for the same API base. Every continuation names the call and the connection that produced it, which means the family, the API base URL, the operation, the repository, the owner scope, every filter (visibility, state, labels, review request, run state, since bound and tag prefix) and, on `ListDir`, the ref and the path. Handed to a call that differs in any of them, it is refused with `CodeCursorInvalid` before the list's own requests, as the next paragraph says.

The checks that need no forge answer run before the list's own requests and refuse with `CodeCursorInvalid`: the length and the bytes, the call and connection the continuation names, the page bound of a page-numbered one (below), and each position field's own check. A client that has not yet read what its server is, its version or GitHub's API pin, may read that first, and a failure of that read answers first. A check that needs the forge's answer runs once that answer is known, from the request it reads or from what the client already holds, with the same code: GitHub's `ListDir` holds an offset to the tree it reads, Gitea's and Forgejo's page-numbered lists hold a walk to the page size the instance's settings give, GitLab's `ListMyPRs` and `ListMyIssues` under `WithOwner` hold a walk to the kind of owner the lookup finds, and GitHub's `ListOwners` holds a continuation to the walk the token's kind selects. A position that passes these checks is read as any other, and a forge's own position goes back to the forge. A resumed answer that disagrees with what the continuation records is refused by its own check: a Gitea or Forgejo tree page stating another entry count than the walk's first with `CodeAnswerMismatch`, and a GitHub App user's `ListOwners` whose organizations changed with `CodeListChanged`; a GitLab owner the lookup no longer finds answers `CodeOwnerUnresolved`. `ListAll`, and `ListRuns` and `ListWorkflowRuns` under a run state GitHub spells several ways, take no continuation and refuse a nonempty one that `ValidateCursor` passes with `CodeRequestInvalid`; a fine-grained token's `ListOwners` is one page and refuses any continuation with `CodeCursorInvalid`.

The API base is compared after its scheme and host are lowercased, a default port is dropped and a trailing slash is trimmed. So a continuation survives a restart, on a client built for the same base, which the checks above still hold it to. A continuation names no credential: resume a list of the credential's own account, such as `ListRepos` without `WithOwner`, under that same account. A client that names the same instance by another host name starts the walk again.

A list read over REST by page number, `ListDir` on Gitea and Forgejo included, names the page bound in its continuation too. Resumed under another page bound, it is refused the same way, and the message names the bound the walk began at. On Gitea and Forgejo it also names the page size the walk asked the instance for. A connection that would ask for another size refuses it before any page is requested. To change such a walk's page bound, start it again from the first page.

A few REST lists continue from a position that resumes at any page bound instead: GitHub's `ListDir` from an entry of the tree its first page read, GitLab's `ListDir` from the forge's page token, and a GitHub list paged by cursor, such as the Dependabot alerts, from that cursor.

A list read over GraphQL continues from the forge's own position, which resumes at any page bound. On GitHub, `ListRepos` under `WithOwner`, `ListPRs` and the search behind `ListMyPRs` and `ListMyIssues` are such lists, and so is `ListPRs` on GitLab.
