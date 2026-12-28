# Lists across repositories

This page covers `ListMyPRs` and `ListMyIssues`, the two lists that read across every repository a credential can reach. Read it before you poll a user's or an owner's pull requests or issues.

## Why it exists

Listing open pull requests or issues one repository at a time costs one request per repository on every poll, so the cost grows with how many repositories the user has. `ListMyPRs` and `ListMyIssues` answer the same question with one request per page on GitHub, Gitea and Forgejo. A poll is then `Whoami` plus this call.

Only GitHub's rows carry each pull request's head commit, checks and merge state, which `FieldMyPRsHead` answers per product. GitLab's list rows carry no head pipeline and no approvals, and Gitea's and Forgejo's search rows carry no head commit, so their rows answer `CheckUnknown` with no count. `ListPRs` and `ReadPR` are the calls that answer a check verdict there. A GitLab row from a fork names its source project with one request per distinct fork. GitLab under an owner scope that names a user reads that user's projects page by page, as [Pages](#pages) says.

## Scopes

By default each call lists the open pull requests or issues the credential's account opened. `WithOwner` lists every one in the repositories under that owner instead, whoever opened it, with the same rows and the same continuation. The two scopes are exclusive. An owner the instance does not resolve answers `CodeOwnerUnresolved` where the product can say so, and the operation's `Per forge:` block states which products can.

`ListMyPRs` under `WithReviewRequested(true)` lists the open pull requests that ask for the account's review instead: on GitHub a direct request, which GitHub drops once the account reviews, on GitLab every merge request the account is a reviewer of, and on Gitea and Forgejo a request the account has not answered.

Both calls under `WithAssigned(true)` list the open items the account is assigned to instead, whoever opened them. `WithOwner` narrows that to one owner. `ListMyPRs` takes one of the two filters at a time.

Both list open items unless `WithState` names another state. `WithLabels` and `WithVisibility` are refused with `CodeRequestInvalid` before any request.

## Only what changed

An app that looks again and again can ask for what changed since its last look, in every state, so that it also learns what was merged or closed:

```go
page, err := c.ListMyPRs(ctx, forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithUpdatedSince(last))
```

On GitHub a page of changes costs as much as any page, and most looks need one. `ListPRs` and `ListIssues` take the option too.

It does not take the place of the whole list. Read that at the start and every quarter of an hour or so:

- An item that left the list for another reason is not in it. Its review may no longer be asked for, somebody may no longer be assigned, or it was deleted or moved.
- A check that ends and a merge state that changes are no update. Read an item whose checks still run with `ReadPR`.
- An item that changes while you read the pages can be passed over, and GitLab and Forgejo let some accounts set the time of an update by hand.

For `last`, take the newest `UpdatedAt` you were given and go back a few minutes from there, because a list can miss a change for a moment. If that time lies in the future, go back from the present time, since some accounts can set it by hand. Do not take your own clock alone, since one that runs ahead loses changes without a word. If nothing has changed, keep the time you have. Move it on only after you have read every page. The rows come in no promised order, and one can come twice.

If the last page carries `PartialResultWindow`, more than GitHub's 1,000 results had changed, so read the whole list of open items. If that ends the same way, read the repositories one by one with `ListPRs` and `ListIssues`.

## Rows

Neither call names a repository. Each row carries its own, `Repo` and `RepoForgeID`, which is what you act on. `Page.Moved` is never set, because the call addresses no repository that could have moved. A rename shows up as a row whose repository differs from the one you held.

On GitHub, Gitea and Forgejo the call reads a search index, so every page it answers carries `Page.Indexed`. The index can lag a change to a record, so an item can be missing from a page while it is still open. Before you drop one because a page no longer lists it, read it with `ReadPR` or `ReadIssue`. GitLab's pages never set `Indexed`.

## Pages

Both calls are paged and continued as the other lists are. On GitHub the search serves at most 1,000 results, so a walk ends at that edge with no continuation, and the page that ends it carries `PartialResultWindow` where the search's own count states more. [Pages and continuations](pagination.md) covers partial pages.

On GitLab, an owner scope first reads the owner's kind by name through GitLab's GraphQL API, which answers for any group or user the token can see, a public group the token is not a member of included. A group's issues come from one group route. A user's come from its projects: each page reads one page of the user's projects, then each project's issues or merge requests, so a page can hold more rows than its bound and states no `Total`. For merge requests, GitLab is asked to leave out the projects that have them switched off or hide them from the token, since it refuses their list. GitLab answers an empty project list both for a user with no projects and for a user whose profile is private, so an empty first page carries `PartialProfileHidden` rather than claiming the user has none. Where only that filter emptied the list, one more request finds the projects it left out, and the page carries no mark. The kind read costs one request on every page, as [Request prices and the budget](request-prices.md) explains.
