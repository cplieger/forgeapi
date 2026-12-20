# Pages and continuations

This page covers what every list shares: how a call pages, how to resume a walk and how to walk a list whole. Read it before you walk a long list or store a cursor between runs. Each list's own documentation names, per forge, the routes it reads, the page size it asks for, the rows it drops, the partial reasons it answers and the checks its continuation passes.

## Pages

Every list answers a `Page`. It holds the `Items`, a `Next` cursor that `WithAfter` continues the walk from, a `Partial` that is nil when the page holds everything asked for, a `Total`, set only where the list states the forge's count of the whole list, and `Indexed` where the page was read from a search index that can lag the records, which [Lists across repositories](cross-repository-lists.md#rows) covers.

A page can hold fewer rows than `WithPageBound` asked for, or none, and still carry `Next`: a forge can serve fewer rows a page than the bound, and `WithVisibility` drops rows after they are read where the forge cannot filter them. So walk until `Next` is empty, then read that page's `Partial`: a walk can stop short with an empty `Next`, and only `Partial` tells it from the end of the list. Gitea may ignore the page size under `WithPath` in `ListCommits`; the library still serves pages of up to `WithPageBound`. [The read cache](read-cache.md) says when a page it answers carries `Next`.

A list that pages through the forge's `Link` header reads the whole header. The page fails with `CodeAnswerMismatch` where the library cannot parse the header, where two links name a next page, or where the next link carries an anchor. Such a header can neither prove the list complete nor show what follows.

A partial page names its `PartialReason`, whose own documentation says what it means. One reason holds for every list that takes a continuation: `PartialPaginationCap` says the call reached its page budget, `WithListPages`, so ask again from `Next`. Under a `WithListPages` of zero the call makes no request for a list page, and its `Next` names where the walk stands, empty where it has not begun; resume such a walk under a positive `WithListPages`. A `ListCommits` resume on Gitea may read one extra page to confirm the server's page size; it is billed but not counted against `WithListPages`.

A row or an answer can carry its own `Partial` where the page has none, and the call's documentation names when.

## Runs since a time

`WithSince` holds `ListRuns` to the runs created at or after a time, read at whole seconds. GitHub and GitLab send the bound to the forge as a created filter, and Gitea and Forgejo, whose run route takes none, drop the earlier runs after the read; `ListRuns` names each forge's walk. So a page of such a walk can hold no row and still carry `Next`, and on GitHub the walk can end on `PartialResultWindow`.

## Walking a list whole

`forgeapi.ListAll(ctx, list, key, opts...)` walks a list from its first page to its last and answers every row, or no rows and an error, for a caller that applies a list whole or not at all. `list` is a list method value, such as `client.ListRepos`, and `key` answers a row's own identity, such as a repository's `ForgeID`.

- The walk resolves `opts` first, and an option refused there answers before any request. Where they resolve to a nonempty `WithAfter`, the last one given, that `ValidateCursor` passes, the walk is refused with `CodeRequestInvalid`, since a walk begun past the first page answers only the rest of the list; one it refuses answers `CodeCursorInvalid`.
- A context ended before the first page or between pages ends the walk with the context's error, and a page that answers an error with that error.
- A page whose listed repository has moved ends it with `CodeRepoRefStale` and `KindMoved`, carrying the page's `Move`.
- A page partial for any reason but `PartialPaginationCap` ends it with `CodeListIncomplete`. `PartialReserveHeld` ends it with `CodeReserveHeld` and `KindDeferred`, as a held call does.
- A page whose nonempty `Next` the walk has already used, or a capped page with no `Next`, ends it with `CodeListIncomplete`.
- A key met twice, pages stating different totals, or a row count other than the stated total ends it with `CodeListChanged`.

Equal counts and unique keys do not prove a list whole: a row that left and another that joined between two pages show neither. Before you retire a stored row the walk lacks, read it by its address to confirm it is gone.

## Continuations

A continuation is at most 4,096 bytes of ASCII letters, digits and `-_.=:`. A URL path segment carries it without escaping; in a query string, encode it with the rest of the query, since `url.Values.Encode` escapes `=` and `:`. `ValidateCursor` checks the length and the bytes without reading it; the call a continuation is handed to checks the rest, as the next paragraphs say. A forge position too long for that is refused with `CodeAnswerMismatch` on the page that answers it.

Pass a `Next` back only to the call that produced it, on a client for the same API base. Every continuation names the call and the connection that produced it, which means the family, the API base URL, the operation, the repository, the owner scope, the ref and the path of `ListDir` and `ListCommits` (a ref spelt another way is another call) and every other filter (visibility, state, labels, review request, run state, since bound and tag prefix), each as the call resolves it: the owner with its ASCII case folded, the labels in sorted order and the since bound at its second. Handed to an otherwise valid call that differs in any of them, it is refused with `CodeCursorInvalid` before the list's own requests, as the next paragraph says.

The checks on the continuation and the call alone run before the list's own requests and refuse with `CodeCursorInvalid`: the length and the bytes, the call and connection the continuation names, the page bound it records where it records one (below), and each position field's own check. Under a `WithListPages` of zero the call stops there, makes no request for a list page and hands the walk's position back on a capped page. A check that needs a fact the call learns, such as the kind of token or owner the walk began under, runs once the call holds that fact, from a request or from what the client already holds, and only under a positive `WithListPages`. It refuses with `CodeCursorInvalid` too, though the request that learns the fact can fail on its own, as the list's documentation says. A position that passes these checks is read as any other, and a forge's own position goes back to the forge. A resumed answer that disagrees with what the continuation records is refused by the list's own check. Each list's documentation names the facts it checks and the answers it refuses. A list that takes no continuation, such as `ListAll`, refuses a nonempty one that `ValidateCursor` passes with `CodeRequestInvalid`.

The API base is compared after its scheme and host are lowercased, a default port is dropped and a trailing slash is trimmed. So a continuation survives a restart, on a client built for the same base, which the checks above still hold it to. A continuation names no credential: resume a list of the credential's own account, such as `ListRepos` without `WithOwner`, under that same account. A client that names the same instance by another host name starts the walk again.

A list read over REST by page number records the page bound in its continuation, even where it sends fixed page sizes. Resumed under another page bound, it is refused with `CodeCursorInvalid`, and the message names the bound it records and the call's. On Gitea and Forgejo it also records the page size its pages were sent at, once one was sent, and a connection that would send another size refuses it with `CodeCursorInvalid` too. To change such a walk's page bound, start it again from the first page.

A list that continues from the forge's own position, a cursor or a GraphQL position, or from an offset into an answer its first page read, records no page bound and resumes at any.
