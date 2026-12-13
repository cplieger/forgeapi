# Renamed and moved repositories

This page covers what a call answers when the repository it addresses has a new name or a new owner. Read it if you store `RepoRef` values between runs.

## What a call answers

GitHub's REST API, GitLab, Gitea and Forgejo answer the old address of a renamed or transferred repository with a redirect. The library reads that redirect as the move rather than following it silently.

- `ReadRepo` follows the redirect and answers the repository from its new home, by `ByRef` and by `ByForgeID`; its `Ref` names the new address.
- `RepoAffordances` refuses with `CodeRepoRefStale` under `KindMoved` and describes the move in `Error.Moved`. It never answers `KindNotFound` for a move it detected.
- A write follows no redirect. Answered 301, 302, 303, 307 or 308, whatever its method and wherever the `Location` points, it refuses with `CodeRepoRefStale` under `KindMoved` before anything is sent to the new address. The write did not land there, so sending it once to the new home is safe.
- A list (`ListPRs`, `ListIssues`, `ListLabels`, `ListRuns`, `ListReleases`, `ListTags`) and `CommitStatus` follow the redirect and answer from the new home, naming the move in `Page.Moved` or `CommitChecks.Moved`.
- A read of one item, `ReadPR`, `ReadIssue`, `ReadRun`, `LatestRelease` and `ReleaseByTag`, refuses with `CodeRepoRefStale` under `KindMoved` with `Error.Moved`, since an item number read at the new home could name another item than the one you held.
- Any read whose redirect leads to a refusal is refused the same way too.
- `MergePR`, `CancelAutoMerge`, `MergeStatus` and `MergeResult` compare the repository they read with the forge id the caller confirmed. Another repository at the address, one created after the confirmed one was moved or deleted, refuses with `CodeRepoRefStale` under `KindMoved` and nothing written, so a merge never lands on a replacement. A rename or transfer of the confirmed repository itself refuses a merge or a cancel the same way, with `Error.Moved` naming the new home, while `MergeStatus` and `MergeResult` answer from the new home and name it in `Moved`. `github/merge` and `gitlab/merge` compare the same way. `ListMyPRs`, like `ListMyIssues`, addresses no repository and never sets `Page.Moved`.

Forgejo answers the old address with a 404 when the credential cannot read the new home, and that stays `KindNotFound`.

## What `Move` holds

- `ForgeID` is the repository's own forge id, which a rename and a transfer keep. On GitHub and GitLab it comes from the redirect's `Location` (`/repositories/{id}`, `/projects/{id}` under the API root), so it is known even where the new home cannot be read. On Gitea and Forgejo it comes from the followed read. It is 0 where the answer named none.
- `To` is the new home as a `Repository`. It is nil where the credential cannot read it.

## What to do

Point the stored `RepoRef` at `Move.To.Ref`. If `To` is nil, reconnect and list the repositories again instead.

## What it costs

Over GitHub's REST API, the new home costs the redirect's hop and one further read of `/repositories/{id}`. On GitLab, Gitea and Forgejo, the new home is the followed read, so the move costs the hop alone.
