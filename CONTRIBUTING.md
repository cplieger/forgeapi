# Contributing to forgeapi

The [shared rules](https://github.com/cplieger/.github/blob/main/CONTRIBUTING.md) for commits, releases, synced files and checks apply here.

## Scope

A change that removes, renames or changes the signature of an entry in `api/forgeapi.txt` needs an issue first. Regenerating that file with `UPDATE_GOLDEN=1` turns the surface test green on the next run, and every consumer of the name still breaks.

## Rules

- `internal/spec/spec.go` states what each operation does on each forge. Change an entry only together with the measurement or upstream documentation behind it, and cite that source in the pull request.
- A row whose answer carries a credential member at any depth, such as GitHub's `temp_clone_token` or GitLab's `runners_token`, names it in `Dropped`, and `TestADroppedMemberOfAnAnswerReachesNoOutput` needs a case that plants it. The transport then refuses any answer type that can decode that member, so read the route's response schema before adding a row.
- `SUPPORT.md` and the `Per forge:` block ending each operation's doc comment, on a `Client` method, `Open` or an extension function, are generated from `spec.go`. Write above the marker, because `go generate ./...` rewrites from it to the comment's end.
- A comment states a per-product route, price or departure only inside a generated block, because a second copy can disagree with `spec.go`.
- The JSON files under `conformance/testdata` and `testdata` are trimmed recordings of real responses. Never edit one to make a case pass, or the offline case asserts an answer no forge sent. Report a stale one in an issue.
- A new option in `options.go` with a `Default:` line needs a row in `TestRuledDefaultsAreStated`. The golden file omits doc comments, so without that row nothing checks the default.
- A route goes to the base only when GitHub, GitLab, Gitea and Forgejo all serve it, and otherwise to an extension package of each forge that does, as [Extensions](docs/extensions.md) states. An extension reaches the base only through `internal/seam`, and `go generate ./...` writes its `zz_ops.go` from its rows.
- Every error an operation answers carries its client's posture in `Error.Anonymous`. A `Client` method answers each through `c.errOf`, and the refusals a `MergeOutcome` holds through `c.outcome`. An extension function starts with `x := seam.Of(c)` and defers `err = x.Answer(err)`, and stamps each refusal its result holds with `x.Refusal`. `TestEveryOperationsErrorCarriesItsClientsPosture` needs a case for each new operation.
- Never reorder the fields of an exported struct to satisfy `fieldalignment`, because that changes the reading order the type documents and the field order `api/forgeapi.txt` records. Put `//nolint:govet // fieldalignment: <reason>` on the type instead.

## Checks

The pull request gate runs the conformance suite offline only, so after a change to a family's requests or parsing, run the live read cases. A public instance needs no token:

```sh
FORGEAPI_LIVE_GITEA_URL=https://gitea.com go test -count=1 -run TestLive ./conformance/
```

Each product-specific variable is `FORGEAPI_LIVE_<PRODUCT>_<NAME>`, with `<PRODUCT>` one of `GITHUB`, `GITLAB`, `GITEA` or `FORGEJO`. `_URL` opts a product in and `_TOKEN` adds the credentialed cases.

With your own `_REPO`, also set `_REF`, whose default belongs to the default project.

The path reads, `ReadFile`, `ListDir` and `ListCommits` under `WithPath`, read on `_REPO` at `_REF` the file `_FILE` names and the directory `_DIR` names. Set both or neither. Where neither is set, they read the default project at a pinned commit. `_DIR` must not be empty. The reads walk each directory on the way to either path, and each of those must fit one listing page: 100 entries on GitLab, and the instance's tree page size on Gitea and Forgejo. GitHub reads each tree whole, so any size fits there.

`TestLiveAPathHistoryReadsInOrderAcrossPages` reads the file's history one commit a page. For your own file it reads the history `_HISTORY` names, and it skips where `_HISTORY` is unset. List the file's whole history at `_REF` in it, newest first and comma-separated, each commit once. Give two commit ids or more, all of 40 or all of 64 lowercase hex digits. Set `_HISTORY` only beside `_FILE` and `_DIR`, since it names their file's history.

The case that reads one issue reads the one `_ISSUE` names and skips where it is unset, since no default project vouches for an issue number. On GitHub, the issues-off cases use the repository `FORGEAPI_LIVE_GITHUB_NO_ISSUES` names, one made with its issues turned off, and skip where it is unset: its issue list answers an empty page, and an issue create there is refused 410 with nothing written, tried only with a classic token.

The conformance write cases run only where `_SANDBOX` names the same repository as `_REPO`. Use one from an account that owns nothing else. On GitLab, keep it under a group, because the owner-scoped cases read a group route. That repository needs the label `_LABEL` names, which the cases apply to the issues they open. Start no name or title there with `forgeapi-live-` or `forgeapi-ci-live-`, because the run closes or deletes everything that does; it also puts back the description and archive state it changed. The pull request cases open their own pull requests from `forgeapi-live-` branches one commit ahead of the default branch, and the history case pushes two more commits to a branch of its own. The review request case also needs `_REVIEWER`, an account the sandbox can ask for a review, and skips where it is unset. Set `_RUN_WAIT=0` unless the sandbox's CI gives one passing and one failing job on a push to a `forgeapi-ci-*` branch, or the re-run case waits five minutes to skip.

The write cases need a GitLab token with `api`, or a GitHub token of either kind. A classic GitHub token needs `repo`, `read:org` and `workflow`. A fine-grained one needs access to the sandbox repository only, with read and write on Actions, Administration, Commit statuses, Contents, Issues and Pull requests, and read on Metadata. Administration covers the repository edit and archive cases.

The `github/owners` live cases only read, and `github/owners` runs its own with the GitHub URL and token. `github/actions` runs its own only with `FORGEAPI_LIVE_GITHUB_SANDBOX` too, naming a repository of yours as `owner/name`: it reads that repository's workflows, runs and jobs, and creates, changes and deletes one repository variable there, named `FORGEAPI_LIVE_` and `FORGEAPI_LIVE_RUN` upper-cased, or `FORGEAPI_LIVE_LOCAL` when that is unset. Its token needs the Actions read and Variables write permissions on that repository:

```sh
FORGEAPI_LIVE_GITHUB_URL=https://github.com \
FORGEAPI_LIVE_GITHUB_TOKEN=... \
FORGEAPI_LIVE_GITHUB_SANDBOX=you/sandbox \
go test -count=1 -run TestLive ./conformance/ ./github/owners/ ./github/actions/
```

The live cases of `github/merge`, `gitlab/merge`, `github/security` and `gitlab/security`, the jobs that run them and the cases still pending are in [Testing](docs/testing.md).
