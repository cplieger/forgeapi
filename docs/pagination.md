# Pages and continuations

This page covers what every list shares: how to read a page, how to walk a list whole and how to resume a walk. Read it before you walk a long list or store a cursor between runs. Each list's own documentation names what it reads on each forge, the partial reasons it answers and what its continuation records.

## Pages

Every list answers a `Page`. It holds the `Items`, a `Next` cursor to go on from and a `Partial` naming what the list detected as left out. `Total` is the whole list's count where the list supplies one. `Indexed` marks a page read from a search index that can lag the records, which [Lists across repositories](cross-repository-lists.md#rows) covers.

To walk a list by hand, read each page's `Partial`, then go on with `WithAfter(page.Next)` until `Next` is empty. A page can hold fewer rows than `WithPageBound` asked for, or none, and still carry `Next`. A page can also mark rows left out and still carry `Next`. A partial page names its `PartialReason`, whose own documentation says what it means. A row or an answer can carry its own `Partial` where the page has none, and the call's documentation names when.

## Walking a list whole

`forgeapi.ListAll(ctx, list, key, opts...)` walks a list from its first page to its last and answers every row, or no rows and an error, for a caller that applies a list whole or not at all. `list` is a list method value, such as `client.ListRepos`, and `key` answers a row's own identity, such as a repository's `ForgeID`. Its documentation names each way a walk ends short of the whole list.

Equal counts and unique keys do not prove a list whole: a row that left and another that joined between two pages show neither. Before you retire a stored row the walk lacks, read it by its address to confirm it is gone.

## Continuations

Store `Next` as it is; `ValidateCursor` states its size and bytes, and checks one that comes back as untrusted input. Hand it back through `WithAfter` only to the call that produced it: the same method, repository, owner, ref, path and filters, under the same `WithPageBound`, on a client for the same API base. Any other call refuses it with `CodeCursorInvalid`, so a walk whose filters or page bound change starts again from its first page.

The API base is compared with its scheme and host lowercased, a default port dropped and a trailing slash trimmed. So a continuation survives a restart, and a client that names the same instance by another host name starts the walk again. What a cursor grants, which is nothing, is on `Cursor`.
