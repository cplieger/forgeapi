# Testing

forgeapi is tested in two lanes.

## The offline lane

`go test ./...` needs no network and no credential. Each family's tests run against in-process fakes: `github/githubtest`, `gitlab/gitlabtest` and `gitea/giteatest` (which answers as Gitea or Forgejo). Each fake's `New` closes it at the test's end. A binary that drives a fake outside `go test`, such as an app's functional build, starts one with `NewServer` (and `githubtest.NewTLSServer`), which answers an error where no loopback port can be had, and stops it with `Fake.Close`. `Fake.Answer` makes one route answer a status, headers and a body no state produces; on `githubtest` a header it names, such as `Retry-After` or an `X-RateLimit-*` figure, replaces the fake's own of that name. The conformance suite in `conformance/` replays recorded fixtures under `conformance/testdata/<product>/` through every operation's spec row and checks its price, its route and its error contract. Pull-request CI runs this lane.

The GitLab fakes for merge trains and vulnerabilities are built from GitLab's own source at `v19.6.3-ee`, since those features need a Premium or Ultimate project. Each answer they give names the GitLab file and line it reproduces.

## The live lane

`.github/workflows/live.yaml` runs the cases named `TestLive*` against real instances, on a weekly schedule and on a maintainer's dispatch. Every case skips with its reason when the variables it needs are unset, so a local `go test` never reaches the network. A case that writes does so only to the sandbox its product's `SANDBOX` variable names, and leaves it as it found it.

| Job | Instance | Credential | What it covers |
| --- | --- | --- | --- |
| `github-classic` | `cplieger-bot/forgeapi-sandbox` on github.com | classic token | the conformance cases, the two stale-head merge cases, `github/owners`, `github/actions`, `github/security`, `github/attestations` |
| `github-fine-grained` | the same sandbox | fine-grained token | the conformance cases, `github/owners` and `github/attestations` |
| `escarcelle` | `escarcelle/forgeapi-sandbox`, whose `main` a ruleset merge queue guards | the GitHub App installed there | `github/merge`'s queue read, the base merge's refusal of a queued pull request, and a queue turned on after the merge's read |
| `gitlab` | `forgeapi-live/nested/sandbox` on gitlab.com | classic token | the conformance cases, `gitlab/security` below Ultimate, `gitlab/merge` |
| `gitlab-fine-grained` | the same sandbox | fine-grained token granted Project: Read and Merge Request: Read | the version read's refusal, the merge refused at its write, the vulnerability documents |
| `instance` | Gitea 28.0.0, Forgejo 17.0.1, 16.0.7 and 15.0.9 in containers | a throwaway admin token | the conformance cases |

### Cases written and pending

These cases are in the tree and skip, naming the reason, until the setting they need exists:

- **GitLab vulnerabilities on Ultimate** (`gitlab/security`, `TestLiveFindingsOnUltimateAreCountedWhole`): the lane holds no Ultimate project, so GitLab answers its vulnerability documents nothing to read. `FORGEAPI_LIVE_GITLAB_ULTIMATE` names one when it does. Below Ultimate the `gitlab` job records the empty answer with its coverage unknown.
- **GitLab merge trains** (`gitlab/merge`, `TestLiveTrains`): the lane holds no Premium project with merge trains on. `FORGEAPI_LIVE_GITLAB_TRAIN` and `FORGEAPI_LIVE_GITLAB_TRAIN_ID` name one when it does.
- **The escarcelle queue cases** (`github/merge`): they need the GitHub App on `escarcelle` with its client id, installation id and private key as the `live` environment's secrets `FORGEAPI_LIVE_ESCARCELLE_APP_CLIENT_ID`, `FORGEAPI_LIVE_ESCARCELLE_INSTALLATION_ID` and `FORGEAPI_LIVE_ESCARCELLE_APP_KEY`, and an open pull request into `main` named by the repository variable `FORGEAPI_LIVE_ESCARCELLE_PR`. The queue-after-read case turns the ruleset off before the merge's read and on before its write, so the App needs Administration write.
- **A classic branch-protection merge queue turned on after the read**: GitHub's REST "Update branch protection" at API version 2026-03-10 takes no merge-queue setting, so a case cannot turn one on, and only the ruleset form is recorded.

The `gitlab-fine-grained` job needs the `live` environment's secret `FORGEAPI_LIVE_GITLAB_FG_TOKEN`, a fine-grained personal access token on the sandbox granted Project: Read and Merge Request: Read and nothing else.

### Recording the wire

A live case that must show exactly what was sent opens its client with `internal/livetap`. The tap records each request the client's own wire is handed: its method, its escaped path and the answer's status, and nothing else. It sits beneath the attempt hook and the read cache and above the wire, the library's own or a replacement. Over the library's own wire, that wire's settings still apply: the dial-time address and port checks, the trust anchors and the proxy. A wire replaced with `forgeapi.WithWireTransport` owns those settings itself, as [Connecting](connecting.md) lists.
