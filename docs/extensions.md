# Extensions

This page gives the rule that puts a capability in the base package or in an extension package, lists the extension packages, and says what every extension guarantees. Read it when a feature you need is not a method on `*forgeapi.Client`, or before you add a route to forgeapi.

## The rule

A capability belongs in the base package, `forgeapi`, when all four forges serve it, GitHub, GitLab, Gitea and Forgejo, and a consumer needs it on more than one of them. It is then a method on `*forgeapi.Client`, answered on every product, with what each product supplies stated as data.

A capability fewer than four forges serve is a package of its own under the directory of each forge that serves it and that a consumer needs it on, such as `github/actions`. It is never a base method that answers "not supported" on the other forges. A capability all four serve that a consumer needs on one forge only stays in that forge's package too.

Gitea and Forgejo count as two forges. github.com and GitHub Enterprise Server are one forge with two products, as are gitlab.com and self-managed GitLab. A forge that serves a capability from a stated version still serves it: older versions answer `SupportNo` with the version floor in the `Evidence`.

## When a capability moves

When the last of the four forges gains a capability and a consumer needs it on more than one, the capability moves: the base gains it as a shared operation, and the extension functions are removed in the same release. A base operation never moves back while all four forges serve it.

Removing an exported function is a breaking change. During the `v3.0.0-dev.N` series a move ships in the next dev tag, and after `v3.0.0` in the next major. Its release note has one step per function, such as "replace `actions.ListJobs(ctx, c, repo, id, attempts)` with `c.ListJobs(ctx, repo, id, attempts)`". No function is kept behind a deprecation marker.

## The packages

| Package | Forge | Covers | Why it is not in the base | Ships |
| --- | --- | --- | --- | --- |
| `github/actions` | GitHub | the runs that have not finished and a run's jobs, self-hosted runners, runner groups and their repositories, workflows | one consumer needs these, on GitHub alone | this tag |
| `github/apps` | GitHub | the App, its installations and their repositories, the manifest conversion | only GitHub has Apps | this tag |
| `github/security` | GitHub | code scanning, Dependabot and secret-scanning alerts | Gitea and Forgejo serve no findings | this tag |
| `gitlab/security` | GitLab | a project's, group's or instance dashboard's vulnerability findings | the same | this tag |
| `github/merge` | GitHub | merge queues and stacked pull requests: a pull request's place on its queue, the stack a merge takes with it, the queue's configuration, and the merge, enqueue, auto-merge, cancel and dequeue through them | Gitea and Forgejo have neither | this tag |
| `gitlab/merge` | GitLab | merge trains: where a merge request stands on its train, the train's finished cars, and the add to the train | the same | this tag |

Each package's functions take the base client as their second argument, `func F(ctx context.Context, c *forgeapi.Client, …)`, and answer base types where one exists, such as `forgeapi.Repository` and `*forgeapi.Error`. A function called on a client of another family, or on a product below its route's version floor, answers `KindUnsupported` with `CodeCapabilityUnsupported` and its `Evidence` before any request. A package whose support can be known before a call exports `Offered(c, f)`, which answers the `Support` and `Evidence` for a `Feature` from what the client holds and sends nothing. Every package listed above exports it except `gitlab/security`, whose findings depend on the tier, the role, the project's setting and a fine-grained token's grants, which only GitLab's answer shows, so `ListFindings` sorts that answer instead.

Where GitHub documents no closed set of values for a member, the package answers it as an open string, never as an enumeration that would guess the members: a runner's `Status` (`Online` is true where it reads `online`) and an installation's `TargetType`. Compare them yourself, and expect a value you have not seen.

## Two packages, one row

Where two forges' packages do one job, the pairs `github/security` with `gitlab/security` and `github/merge` with `gitlab/merge`, each package keeps its own result types, and the pair promises one row: a stable id, the location, the link out, the severity and state scales and every other field a combined table reads, each with its meaning and scale stated once, and which field of each package fills it. You map both packages' records onto that row with no guessing. A test maps each forge's recorded answers onto the row and fails where a promised field cannot be filled or a value maps to no row value. No shared type sits in the base.

## A forge's own merge path

A GitHub merge queue, a GitHub stack and a GitLab merge train each change whether and what a merge merges. The base merge, `Client.MergePR`, and `Client.CancelAutoMerge` read their target first and, where one of these applies, refuses before any write with `KindNotMergeable` and `CodeQueueRequired` or `CodeStackRequired`, naming the extension function that merges or cancels through it. Neither sends a write around a queue, a train or a stack its read found. Each pull request row says the same before any call: `ActionState.DirectMerge` and `DirectCancel` answer whether the base merges or cancels it, and `DirectMergeRefusal` and `DirectCancelRefusal` name the code it would refuse with.

## What every extension guarantees

An extension cannot build a request of its own. It reaches the base through an internal package, and every request it sends is a row of the one table the base's operations use, with its route, its rate-limit pool, its price, its credential and its secret fields. So every request an extension sends has the base's guarantees:

- the address and redirect policy, and the connection's trust material and proxy;
- redaction of every secret out of what it reports, and the bound on every answer it reads;
- the rate-limit pools and the reserve, the read cache, and the attempt hook, which sees each attempt with its `Op` and `Pool`;
- the error contract: nil, a `*forgeapi.Error` or a context error, with every code it answers listed in `forgeapi.Codes()`;
- a published price: each function's godoc ends with its route and price per product, and [SUPPORT.md](../SUPPORT.md) lists each package's operations and pools.

The tests hold this from the source tree: an extension imports from this module only the base and the internal packages it may use, uses no `net/http` client, dialer or TLS configuration, passes only its own table rows, and refuses only with a code the base declares. The base imports no extension.

## Adding a route

A route a consumer needs is added to forgeapi itself, as a row in the table under `internal/spec`, beside the measurement or upstream documentation behind it: to the base when all four forges serve it, otherwise to the package of each forge that does. [CONTRIBUTING.md](../CONTRIBUTING.md) has the rules for changing that table.
