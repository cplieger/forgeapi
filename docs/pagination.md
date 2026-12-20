# Pages and continuations

This page covers what every list shares: how to read a page, how to walk a list whole and how to resume a walk. Read it before you walk a long list or store a cursor between runs. Each list's own documentation names what it reads on each forge, the partial reasons it answers and what its continuation records.

## Pages

Every list answers a `Page`, whose documentation defines its fields. To walk a list by hand, go on with `WithAfter(page.Next)` until `Next` is empty, and read `Partial` on every page, as `Page.Next` says. A page can hold fewer rows than `WithPageBound` asked for, or none, and still carry `Next`. A partial page names its `PartialReason`, whose own documentation says what it means. A row or an answer can carry its own `Partial` where the page has none, and the call's documentation names when.

A list that pages through the forge's `Link` header refuses a page with `CodeAnswerMismatch` where the library cannot parse the header, two links name a next page, or the next link carries an anchor.

## Walking a list whole

`forgeapi.ListAll(ctx, list, key, opts...)` walks a list from its first page and answers the rows its pages returned, or no rows and an error, for a caller that applies a list whole or not at all. `list` is a list method value, such as `client.ListRepos`, and `key` answers a row's own identity, such as a repository's `ForgeID`. Its documentation names each way a walk ends short of the whole list.

Equal counts and unique keys do not prove a list whole: a row that left and another that joined between two pages show neither. Before you retire a stored row the walk lacks, read it by its address to confirm it is gone.

## Continuations

Store `Next` as it is; `ValidateCursor` states its size and bytes, and checks one that comes back as untrusted input. Hand it back through `WithAfter` only to the call that produced it: the same method, repository, owner, ref, path and filters, on a client for the same API base. `WithPageBound` says which lists also hold the page bound. Any other call that pages refuses it with `CodeCursorInvalid`, so a walk whose filters change starts again from its first page.

Every list refuses a continuation that `ValidateCursor` refuses with `CodeCursorInvalid`. A list that answers its rows as one page, such as `actions.ListWorkflowRuns` under a run state GitHub spells several ways, gives no `Next` and refuses any other continuation with the code its documentation names.

The API base is compared with its scheme and host lowercased, a default port dropped and a trailing slash trimmed. So a continuation survives a restart, and a client that names the same instance by another host name starts the walk again. What a cursor grants, which is nothing, is on `Cursor`.
