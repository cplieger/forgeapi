# Tested against

This page lists the instances the library's per-product behaviour was measured on and the build each ran then. Each hosted instance also shows what it reported when it was checked on 2026-10-05. Read it to judge how close your own instance is to what was measured.

## Measured instances

| Product | Instance | Build the behaviour was measured on | Reported on the 2026-10-05 check | Source |
| --- | --- | --- | --- | --- |
| GitHub | github.com | REST API version `2026-03-10`, the version the library pins | `2026-03-10` and `2022-11-28` offered, `2026-03-10` selected for a request that asks for it | `GET /versions`, as on [API versions](https://docs.github.com/en/rest/about-the-rest-api/api-versions) |
| GitLab | gitlab.com | `19.5.0-pre`, over REST v4 and the GraphQL endpoint | `19.5.0-pre` | `/api/v4/metadata` on gitlab.com, which refuses an anonymous caller, so it has no link |
| Gitea | gitea.com | `1.27.0+dev-954-g1f3981a301`, `1.27.0+dev-955-g37488799e1` for the owner scope, and a `29.0.0+dev` build, on 2026-10-11, for the conditional reads | `1.27.0+dev-1118-ge629c4fdc2`, newer than the two `1.27.0` builds | [`/api/v1/version`](https://gitea.com/api/v1/version) |
| Forgejo | codeberg.org | `16.0.0-dev-753-6bcc6da0+gitea-1.22.0`, whose `+gitea-` marker is what separates this product from Gitea, a `16.0.0-dev` build, on 2026-10-11, for the conditional reads, and `17.0.0-100-2254cb0+gitea-1.22.0`, on 2026-11-16, for the re-run route the capabilities answer | `16.0.0-dev-753-6bcc6da0+gitea-1.22.0`, the first build named | [`/api/v1/version`](https://codeberg.org/api/v1/version) |

github.com echoes the selected REST API version back as `X-Github-Api-Version-Selected` on every REST response. A GraphQL response carries no API version header.

The hosted instances update on their own schedule, so they can report a newer version than the one checked here.

This table is the one place a measured build appears. The per-product facts in the godoc and in SUPPORT.md name none. A source link there names the release tag whose code it quotes, so a link stays true when the product ships a new release, and a new measurement changes this table and no other line.

## The GitHub App installation token mint

[manade](https://github.com/cplieger/manade), a consumer of `creds.AppSource`, measured the mint on github.com on 2026-12-07. A mint of an installation token, `POST /app/installations/{id}/access_tokens`, took 0.26 to 0.34 s. A mint scoped to a repository the installation cannot reach answered 422, which the source holds as a refusal only a person repairs.

## The weekly live run

A scheduled workflow, [`live.yaml`](../.github/workflows/live.yaml), runs the live cases every week against github.com, gitlab.com and released Gitea and Forgejo images: Gitea 28.0.0 and Forgejo 17.0.1, 16.0.7 and 15.0.9. The images serve the run listing and the writes, which gitea.com and codeberg.org do not serve to an anonymous caller. It runs the github.com cases twice, once with a classic token and then with a fine-grained token. The cases read, and write only to a sandbox repository a variable names, which each run leaves as it found it. The Forgejo 17.0.1 job also reads the re-run route in the capabilities answer, since 17 is the first release line whose API re-runs a finished run. GitHub Enterprise Server and self-managed GitLab are served by the same code, and neither the measurement nor the weekly run reaches them.
