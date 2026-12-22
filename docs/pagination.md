# Pages and continuations

This page covers what every list shares: how to read a page, how to walk a list whole and how to resume a walk. Read it before you walk a long list or store a cursor between runs. Each list's own documentation names what it reads on each forge, the partial reasons it answers and what its continuation records.

## Pages

Every list answers a `Page`, whose documentation defines its fields. To walk a list by hand, go on with `WithAfter(page.Next)` until `Next` is empty, and read `Partial` on every page, as `Page.Next` says. A page can hold fewer rows than `WithPageBound` asked for, or none, and still carry `Next`. A partial page names its `PartialReason`, whose own documentation says what it means. A row or an answer can carry its own `Partial` where the page has none, and the call's documentation names when.

A list that pages through the forge's `Link` header refuses a page with `CodeAnswerMismatch` where the library cannot parse the header, two links name a next page, or the next link carries an anchor.

A GitLab list that pages by page number reads its next page from two fields GitLab writes from one value: `X-Next-Page` and the `Link` header's next relation. Either one naming the page after the one read continues the walk. A blank `X-Next-Page`, or a `Link` header that names the first, previous or last page and no next one, ends it, unless the answer names a last page after the one read. The walk refuses the page with `CodeAnswerMismatch` where the answer names another page, such a later last page with no next one, a next link with no page number or `X-Next-Page` twice. It refuses it too where the answer holds neither field, a `Link` header that names no page of the list, or the two fields apart. Such an answer cannot say where the list goes on, and ending the list on it could drop rows with no error.

A list read through a GraphQL document, on GitHub or GitLab, reads its next page from the connection's `pageInfo`, and so does a call that walks pages on its own, such as a commit's checks. `hasNextPage` false ends the list. `hasNextPage` true continues it after `endCursor`, which must be neither empty nor a cursor the walk already asked after. A page whose `hasNextPage` is missing, or that says more rows follow with no new cursor, is refused with `CodeAnswerMismatch`, for the same reason. A GitHub check walk's page whose errors end its fold, as `CommitStatus` says, is checked for its commit, then ends the fold with no verdict and keeps the earlier pages' contexts, rather than refusing the page.

## Walking a list whole

`forgeapi.ListAll(ctx, list, key, opts...)` walks a list from its first page and answers the rows its pages returned, or no rows and an error, for a caller that applies a list whole or not at all. `list` is a list method value, such as `client.ListRepos`, and `key` answers a row's own identity, such as a repository's `ForgeID`. Its documentation names each way a walk ends short of the whole list.

A walk is not a snapshot. Its pages are read at different moments, so a row that moves, leaves or joins between two pages can be skipped or repeated with no error, and equal counts and unique keys do not show it. So never decide from a row's absence in one walk, such as "no open pull request" or "not listed, so delete": read the row by its address, or walk the list again, to confirm it is gone.

## Continuations

Store `Next` as it is, and hand it back through `WithAfter` only to the call that produced it; when that call changes, start the walk again from its first page. The godocs hold the rules. [`WithAfter`](https://pkg.go.dev/github.com/cplieger/forgeapi/v3#WithAfter) defines when a cursor resumes a call and what a list refuses. [`WithPageBound`](https://pkg.go.dev/github.com/cplieger/forgeapi/v3#WithPageBound) names the lists that also hold the page bound. [`ValidateCursor`](https://pkg.go.dev/github.com/cplieger/forgeapi/v3#ValidateCursor) checks a stored cursor as untrusted input.

The API base is compared with its scheme and host lowercased, a default port dropped and a trailing slash trimmed. So a continuation survives a restart, and a client that names the same instance by another host name starts the walk again. What a cursor grants, which is nothing, is on `Cursor`.
