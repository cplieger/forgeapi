# Lists across repositories

This page covers `ListMyIssues`, the list that reads across every repository a credential can reach. Read it before you poll a user's or an owner's open issues.

## Why it exists

Listing open issues one repository at a time costs one request per repository on every poll, so the cost grows with how many repositories the user has. `ListMyIssues` answers the same question with one request per page on GitHub, Gitea and Forgejo. A poll is then `Whoami` plus this call. GitLab under an owner scope that names a user reads that user's projects page by page, as [Pages](#pages) says.

## Scopes

By default the call lists the open issues the credential's account filed. `WithOwner` lists every open issue in the repositories under that owner instead, whoever filed it, with the same rows and the same continuation. The two scopes are exclusive. An owner the instance does not resolve answers `CodeOwnerUnresolved` where the product can say so, and the operation's `Per forge:` block states which products can.

The state is open by construction, so `WithState` is refused with `CodeRequestInvalid` before any request, and so are `WithLabels` and `WithVisibility`.

## Rows

The call names no repository. Each row carries its own, `Issue.Repo`, which is what you act on. `Page.Moved` is never set, because the call addresses no repository that could have moved. A rename shows up as a row whose repository differs from the one you held.

On GitHub, Gitea and Forgejo the call reads a search index, so every page it answers carries `Page.Indexed`. The index can lag a change to a record, so an issue can be missing from a page while it is still open. Before you drop an issue because a page no longer lists it, read it with `ReadIssue`. GitLab's pages never set `Indexed`.

## Pages

The call is paged and continued as the other lists are. On GitHub the search serves at most 1,000 results, so a walk ends at that edge with no continuation, and the page that ends it carries `PartialResultWindow` where the search's own count states more. [Pages and continuations](pagination.md) covers partial pages.

On GitLab, an owner scope first reads the owner's kind by name through GitLab's GraphQL API, which answers for any group or user the token can see, a public group the token is not a member of included. A group's open issues come from one group route. A user's come from its projects: each page reads one page of the user's projects, then each project's open issues, so a page can hold more rows than its bound and states no `Total`. GitLab answers an empty project list both for a user with no projects and for a user whose profile is private, so an empty first page carries `PartialProfileHidden` rather than claiming the user has no issues. The kind read costs one request on every page, as [Request prices and the budget](request-prices.md) explains.
