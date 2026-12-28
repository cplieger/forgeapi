# Support matrix

<!-- Generated from internal/spec by internal/gen. Edit the table, then run go generate ./... -->

This table has one row per operation and one column per forge product. Each operation returns the same types on every product, and what those types promise is the normalized contract.

`unsupported` says the product has no such operation, and no implementation can change that.

Where a product departs from the normalized contract, the operation's own godoc on [pkg.go.dev](https://pkg.go.dev/github.com/cplieger/forgeapi/v3) lists each departure, so this table holds only the status.

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `Client.Whoami` | supported | supported | supported | supported |
| `Client.ResolveOwner` | supported | supported | supported | supported |
| `Client.ListOwners` | supported | supported | supported | supported |
| `Client.ReadRepo` | supported | supported | supported | supported |
| `Client.ListRepos` | supported | supported | supported | supported |
| `Open` | supported | supported | supported | supported |
| `Client.GrantCaps` | supported | supported | supported | supported |
| `Client.RepoAffordances` | supported | supported | supported | supported |
| `Client.BudgetState` | supported | supported | supported | supported |
| `Client.ListIssues` | supported | supported | supported | supported |
| `Client.ReadIssue` | supported | supported | supported | supported |
| `Client.ListMyIssues` | supported | supported | supported | supported |
| `Client.CreateIssue` | supported | supported | supported | supported |
| `Client.CloseIssue` | supported | supported | supported | supported |
| `Client.ReopenIssue` | supported | supported | supported | supported |
| `Client.EditIssue` | supported | supported | supported | supported |
| `Client.LockIssue` | supported | supported | supported | supported |
| `Client.UnlockIssue` | supported | supported | supported | supported |
| `Client.AddComment` | supported | supported | supported | supported |
| `Client.ListLabels` | supported | supported | supported | supported |
| `Client.AddLabels` | supported | supported | supported | supported |
| `Client.RemoveLabels` | supported | supported | supported | supported |
| `Client.CreateLabel` | supported | supported | supported | supported |
| `Client.EditLabel` | supported | supported | supported | supported |
| `Client.DeleteLabel` | supported | supported | supported | supported |
| `Client.CommitStatus` | supported | supported | supported | supported |
| `Client.SetCommitStatus` | supported | supported | supported | supported |
| `Client.ListPRs` | supported | supported | supported | supported |
| `Client.ReadPR` | supported | supported | supported | supported |
| `Client.ListMyPRs` | supported | supported | supported | supported |
| `Client.CreatePR` | supported | supported | supported | supported |
| `Client.ClosePR` | supported | supported | supported | supported |
| `Client.ReopenPR` | supported | supported | supported | supported |
| `Client.RerunFailedChecks` | supported | supported | supported | supported |
| `Client.EditPR` | supported | supported | supported | supported |
| `Client.SetDraft` | supported | supported | supported | supported |
| `Client.SubmitReview` | supported | supported | supported | supported |
| `Client.RequestReview` | supported | supported | supported | supported |
| `Client.UpdateBranch` | supported | supported | supported | supported |
| `Client.MergePR` | supported | supported | supported | supported |
| `Client.MergeResult` | supported | unsupported | unsupported | unsupported |
| `Client.MergeStatus` | supported | supported | supported | supported |
| `Client.CancelAutoMerge` | supported | supported | supported | supported |
| `Client.ListRuns` | supported | supported | supported | supported |
| `Client.ReadRun` | supported | supported | supported | supported |
| `Client.RerunFailedRun` | supported | supported | supported | supported |
| `Client.CancelRun` | supported | supported | supported | supported |
| `Client.ListReleases` | supported | supported | supported | supported |
| `Client.LatestRelease` | supported | supported | supported | supported |
| `Client.ReleaseByTag` | supported | supported | supported | supported |
| `Client.CreateRelease` | supported | supported | supported | supported |
| `Client.ListTags` | supported | supported | supported | supported |
| `Client.EditRelease` | supported | supported | supported | supported |
| `Client.DeleteRelease` | supported | supported | supported | supported |
| `Client.CreateTag` | supported | supported | supported | supported |
| `Client.DeleteTag` | supported | supported | supported | supported |
| `Client.AddReleaseAsset` | supported | supported | supported | supported |
| `Client.DeleteReleaseAsset` | supported | supported | supported | supported |
| `Client.ReadFile` | supported | supported | supported | supported |
| `Client.ListDir` | supported | supported | supported | supported |
| `Client.ListCommits` | supported | supported | supported | supported |
| `Client.ResolveRef` | supported | supported | supported | supported |
| `Client.EditRepo` | supported | supported | supported | supported |
| `Client.ArchiveRepo` | supported | supported | supported | supported |
| `Client.UnarchiveRepo` | supported | supported | supported | supported |

## Extension `github/owners`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `owners.ReadByID` | supported | unsupported | unsupported | unsupported |
| `owners.ReadPlan` | supported | unsupported | unsupported | unsupported |

## Extension `github/actions`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `actions.ListQueuedRuns` | supported | unsupported | unsupported | unsupported |
| `actions.ListJobs` | supported | unsupported | unsupported | unsupported |
| `actions.ReadRunner` | supported | unsupported | unsupported | unsupported |
| `actions.ListRunners` | supported | unsupported | unsupported | unsupported |
| `actions.DeleteRunner` | supported | unsupported | unsupported | unsupported |
| `actions.AddRunnerLabels` | supported | unsupported | unsupported | unsupported |
| `actions.SetRunnerLabels` | supported | unsupported | unsupported | unsupported |
| `actions.RemoveCustomRunnerLabels` | supported | unsupported | unsupported | unsupported |
| `actions.RemoveRunnerLabel` | supported | unsupported | unsupported | unsupported |
| `actions.ListRunnerGroups` | supported | unsupported | unsupported | unsupported |
| `actions.ReadRunnerGroup` | supported | unsupported | unsupported | unsupported |
| `actions.CreateRunnerGroup` | supported | unsupported | unsupported | unsupported |
| `actions.UpdateRunnerGroup` | supported | unsupported | unsupported | unsupported |
| `actions.DeleteRunnerGroup` | supported | unsupported | unsupported | unsupported |
| `actions.ListRunnerGroupRepos` | supported | unsupported | unsupported | unsupported |
| `actions.SetRunnerGroupRepos` | supported | unsupported | unsupported | unsupported |
| `actions.ListRunnerGroupRunners` | supported | unsupported | unsupported | unsupported |
| `actions.SetRunnerGroupRunners` | supported | unsupported | unsupported | unsupported |
| `actions.AddRunnerGroupRunner` | supported | unsupported | unsupported | unsupported |
| `actions.RemoveRunnerGroupRunner` | supported | unsupported | unsupported | unsupported |
| `actions.SelfHostedPolicy` | supported | unsupported | unsupported | unsupported |
| `actions.SetSelfHostedPolicy` | supported | unsupported | unsupported | unsupported |
| `actions.ListSelfHostedRepos` | supported | unsupported | unsupported | unsupported |
| `actions.SetSelfHostedRepos` | supported | unsupported | unsupported | unsupported |
| `actions.AddSelfHostedRepo` | supported | unsupported | unsupported | unsupported |
| `actions.RemoveSelfHostedRepo` | supported | unsupported | unsupported | unsupported |
| `actions.InboundDomains` | supported | unsupported | unsupported | unsupported |
| `actions.ListVariables` | supported | unsupported | unsupported | unsupported |
| `actions.ReadVariable` | supported | unsupported | unsupported | unsupported |
| `actions.SetVariable` | supported | unsupported | unsupported | unsupported |
| `actions.DeleteVariable` | supported | unsupported | unsupported | unsupported |
| `actions.ListVariableRepos` | supported | unsupported | unsupported | unsupported |
| `actions.SetVariableRepos` | supported | unsupported | unsupported | unsupported |
| `actions.ListWorkflows` | supported | unsupported | unsupported | unsupported |
| `actions.ReadWorkflow` | supported | unsupported | unsupported | unsupported |
| `actions.EnableWorkflow` | supported | unsupported | unsupported | unsupported |
| `actions.DisableWorkflow` | supported | unsupported | unsupported | unsupported |
| `actions.DispatchWorkflow` | supported | unsupported | unsupported | unsupported |
| `actions.WorkflowUsage` | supported | unsupported | unsupported | unsupported |
| `actions.ListWorkflowRuns` | supported | unsupported | unsupported | unsupported |
| `actions.RerunRun` | supported | unsupported | unsupported | unsupported |
| `actions.ApproveRun` | supported | unsupported | unsupported | unsupported |
| `actions.PendingDeployments` | supported | unsupported | unsupported | unsupported |
| `actions.ReviewDeployments` | supported | unsupported | unsupported | unsupported |

## Extension `github/apps`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `apps.ReadApp` | supported | unsupported | unsupported | unsupported |
| `apps.ListInstallations` | supported | unsupported | unsupported | unsupported |
| `apps.ReadInstallation` | supported | unsupported | unsupported | unsupported |
| `apps.DeleteInstallation` | supported | unsupported | unsupported | unsupported |
| `apps.SuspendInstallation` | supported | unsupported | unsupported | unsupported |
| `apps.UnsuspendInstallation` | supported | unsupported | unsupported | unsupported |
| `apps.ListInstallationRepos` | supported | unsupported | unsupported | unsupported |
| `apps.ReadInstallationRepo` | supported | unsupported | unsupported | unsupported |
| `apps.ListUserInstallations` | supported | unsupported | unsupported | unsupported |
| `apps.ListUserInstallationRepos` | supported | unsupported | unsupported | unsupported |
| `apps.AddUserInstallationRepo` | supported | unsupported | unsupported | unsupported |
| `apps.RemoveUserInstallationRepo` | supported | unsupported | unsupported | unsupported |
| `apps.ConvertManifest` | supported | unsupported | unsupported | unsupported |

## Extension `github/merge`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `merge.ListTargets` | supported | unsupported | unsupported | unsupported |
| `merge.ReadTarget` | supported | unsupported | unsupported | unsupported |
| `merge.ReadQueue` | supported | unsupported | unsupported | unsupported |
| `merge.Merge` | supported | unsupported | unsupported | unsupported |
| `merge.Status` | supported | unsupported | unsupported | unsupported |
| `merge.CancelAutoMerge` | supported | unsupported | unsupported | unsupported |
| `merge.Dequeue` | supported | unsupported | unsupported | unsupported |

## Extension `github/security`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `security.ListFindings` | supported | unsupported | unsupported | unsupported |
| `security.ConfirmFinding` | supported | unsupported | unsupported | unsupported |
| `security.SetState` | supported | unsupported | unsupported | unsupported |
| `security.Assign` | supported | unsupported | unsupported | unsupported |
| `security.SetValidity` | supported | unsupported | unsupported | unsupported |
| `security.ClearValidity` | supported | unsupported | unsupported | unsupported |
| `security.ListInstances` | supported | unsupported | unsupported | unsupported |
| `security.ListLocations` | supported | unsupported | unsupported | unsupported |

## Extension `github/attestations`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `attestations.List` | supported | unsupported | unsupported | unsupported |

## Extension `gitlab/ci`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `ci.PlayManualJobs` | unsupported | supported | unsupported | unsupported |

## Extension `gitlab/merge`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `merge.ListTargets` | unsupported | supported | unsupported | unsupported |
| `merge.ReadTarget` | unsupported | supported | unsupported | unsupported |
| `merge.Merge` | unsupported | supported | unsupported | unsupported |
| `merge.Status` | unsupported | supported | unsupported | unsupported |
| `merge.ListCompleted` | unsupported | supported | unsupported | unsupported |

## Extension `gitlab/security`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `security.ListFindings` | unsupported | supported | unsupported | unsupported |
| `security.ConfirmFinding` | unsupported | supported | unsupported | unsupported |
| `security.SetState` | unsupported | supported | unsupported | unsupported |

## Extension `gitea/actions`

| Operation | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- |
| `actions.RerunRun` | unsupported | unsupported | supported | supported |
| `actions.ApproveRun` | unsupported | unsupported | supported | unsupported |

## Rate-limit pools

Every exchange is charged from its first send to the pool its row names for the product, which `Attempt.Pool` carries and `Client.PoolOf` answers before any answer. An operation whose inputs choose between first exchanges has one variant per alternative, named as `Attempt.Variant` and `PoolOf` name it. Each cell is the variant's first row; an answer naming another of the product's known pools moves that row onto it until an answer names the row's own again. Each cell also states the estimate, the units one exchange reserves in its pool before it is sent (`Attempt.Estimate`: 1 for a request, a GitHub document's predicted points), and on GitHub the secondary points GitHub publishes for the exchange's kind of request (`Attempt.Points`), an estimate on GitHub's own terms. A cell marked served anonymously is one an `Anonymous` connection may call; on such a connection every other answers `CodeAnonymousRefused` before any request.

| Variant | Selected by | GitHub | GitLab | Gitea | Forgejo |
| --- | --- | --- | --- | --- | --- |
| `Whoami` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ResolveOwner:login` | a login with a character other than a digit | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ResolveOwner:digits` | a login of digits alone | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ListOwners` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReadRepo:path` | a ByRef selector | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ReadRepo:id` | a ByForgeID selector | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1 | `service`, estimate 1 |
| `ListRepos:credential` | without WithOwner | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListRepos:owner` | WithOwner naming a login with a character other than a digit | `graphql`, estimate 2, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListRepos:digitowner` | WithOwner naming a login of digits alone | `graphql`, estimate 2, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `Open` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `GrantCaps` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `RepoAffordances` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `owners.ReadByID` | every call | `core`, estimate 1, 1 point, served anonymously | sends nothing | sends nothing | sends nothing |
| `owners.ReadPlan` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `ListIssues` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReadIssue` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListMyIssues:credential` | without WithOwner | `graphql`, estimate 4, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListMyIssues:owner` | WithOwner naming a login with a character other than a digit | `graphql`, estimate 4, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListMyIssues:digitowner` | WithOwner naming a login of digits alone | `graphql`, estimate 4, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CreateIssue:nolabels` | with no Labels | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CreateIssue:labels` | with Labels | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CloseIssue` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReopenIssue` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `EditIssue` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `LockIssue` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `UnlockIssue` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `AddComment` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListLabels` | every call | `graphql`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `AddLabels` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `RemoveLabels` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CreateLabel` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `EditLabel` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `DeleteLabel` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CommitStatus` | every call | `graphql`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `SetCommitStatus` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListPRs` | every call | `graphql`, estimate 9, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReadPR` | every call | `graphql`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListMyPRs:credential` | without WithOwner | `graphql`, estimate 9, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListMyPRs:owner` | WithOwner naming a login with a character other than a digit | `graphql`, estimate 9, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListMyPRs:digitowner` | WithOwner naming a login of digits alone | `graphql`, estimate 9, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CreatePR:nolabels` | with no Labels | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CreatePR:labels` | with Labels | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ClosePR` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReopenPR` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `RerunFailedChecks` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `EditPR` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `SetDraft` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `SubmitReview:approve` | with ReviewApprove | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `SubmitReview:request_changes` | with ReviewRequestChanges | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `SubmitReview:comment` | with ReviewComment | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `RequestReview` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `UpdateBranch:merge` | with Rebase false | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `UpdateBranch:rebase` | with Rebase | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `MergePR` | every call | `graphql`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `MergeResult` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `MergeStatus` | every call | `graphql`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CancelAutoMerge` | every call | `graphql`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListRuns` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReadRun` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `RerunFailedRun` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CancelRun:cancel` | with Force false | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CancelRun:force-cancel` | with Force | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListReleases` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `LatestRelease` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ReleaseByTag` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `CreateRelease` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ListTags:all` | without WithTagPrefix | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ListTags:prefix` | WithTagPrefix | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `EditRelease` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `DeleteRelease` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `CreateTag` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `DeleteTag` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `AddReleaseAsset` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `DeleteReleaseAsset` | every call | `core`, estimate 1, 1 point | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ReadFile` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ListDir` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ListCommits` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `ResolveRef` | every call | `core`, estimate 1, 1 point, served anonymously | `throttle_authenticated_api`, estimate 1, served anonymously | `service`, estimate 1, served anonymously | `service`, estimate 1, served anonymously |
| `EditRepo` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `ArchiveRepo` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `UnarchiveRepo` | every call | `core`, estimate 1, 5 points | `throttle_authenticated_api`, estimate 1 | `service`, estimate 1 | `service`, estimate 1 |
| `actions.ListQueuedRuns` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ListJobs` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadRunner:repo` | a RepoScope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadRunner:org` | an OrgScope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ListRunners:repo` | a RepoScope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ListRunners:org` | an OrgScope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.DeleteRunner:repo` | a RepoScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DeleteRunner:org` | an OrgScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.AddRunnerLabels:repo` | a RepoScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.AddRunnerLabels:org` | an OrgScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.SetRunnerLabels:repo` | a RepoScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.SetRunnerLabels:org` | an OrgScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.RemoveCustomRunnerLabels:repo` | a RepoScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.RemoveCustomRunnerLabels:org` | an OrgScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.RemoveRunnerLabel:repo` | a RepoScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.RemoveRunnerLabel:org` | an OrgScope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ListRunnerGroups` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadRunnerGroup` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.CreateRunnerGroup` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.UpdateRunnerGroup` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DeleteRunnerGroup` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ListRunnerGroupRepos` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.SetRunnerGroupRepos` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ListRunnerGroupRunners` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.SetRunnerGroupRunners` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.AddRunnerGroupRunner` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.RemoveRunnerGroupRunner` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.SelfHostedPolicy` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.SetSelfHostedPolicy` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ListSelfHostedRepos` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.SetSelfHostedRepos` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.AddSelfHostedRepo` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.RemoveSelfHostedRepo` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.InboundDomains` | every call | `core`, estimate 1, 1 point, served anonymously | sends nothing | sends nothing | sends nothing |
| `actions.ListVariables:repo` | a RepoVariables scope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ListVariables:org` | an OrgVariables scope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ListVariables:env` | an EnvVariables scope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadVariable:repo` | a RepoVariables scope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadVariable:org` | an OrgVariables scope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadVariable:env` | an EnvVariables scope | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.SetVariable:repo` | a RepoVariables scope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.SetVariable:org` | an OrgVariables scope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.SetVariable:env` | an EnvVariables scope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DeleteVariable:repo` | a RepoVariables scope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DeleteVariable:org` | an OrgVariables scope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DeleteVariable:env` | an EnvVariables scope | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ListVariableRepos` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.SetVariableRepos` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ListWorkflows` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReadWorkflow` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.EnableWorkflow` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DisableWorkflow` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.DispatchWorkflow` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.WorkflowUsage` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ListWorkflowRuns` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.RerunRun` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.ApproveRun` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `actions.PendingDeployments` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `actions.ReviewDeployments` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `apps.ReadApp` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.ListInstallations` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.ReadInstallation` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.DeleteInstallation` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `apps.SuspendInstallation` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `apps.UnsuspendInstallation` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `apps.ListInstallationRepos` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.ReadInstallationRepo` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.ListUserInstallations` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.ListUserInstallationRepos` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `apps.AddUserInstallationRepo` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `apps.RemoveUserInstallationRepo` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `apps.ConvertManifest` | every call | `integration_manifest`, estimate 1, 5 points, served anonymously | sends nothing | sends nothing | sends nothing |
| `merge.ListTargets` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `merge.ReadTarget` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `merge.ReadQueue` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `merge.Merge` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `merge.Status` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `merge.CancelAutoMerge` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `merge.Dequeue` | every call | `graphql`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ListFindings:code` | ClassCode | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ListFindings:dependency` | ClassDependency | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ListFindings:secret` | ClassSecret | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ConfirmFinding:code` | ClassCode | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ConfirmFinding:dependency` | ClassDependency | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ConfirmFinding:secret` | ClassSecret | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.SetState:code` | ClassCode | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.SetState:dependency` | ClassDependency | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.SetState:secret` | ClassSecret | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.Assign:code` | ClassCode | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.Assign:dependency` | ClassDependency | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.Assign:secret` | ClassSecret | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.SetValidity` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.ClearValidity` | every call | `core`, estimate 1, 5 points | sends nothing | sends nothing | sends nothing |
| `security.ListInstances` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `security.ListLocations` | every call | `core`, estimate 1, 1 point | sends nothing | sends nothing | sends nothing |
| `attestations.List` | every call | `core`, estimate 1, 1 point, served anonymously | sends nothing | sends nothing | sends nothing |
| `ci.PlayManualJobs` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `merge.ListTargets` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `merge.ReadTarget` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `merge.Merge` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `merge.Status` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `merge.ListCompleted` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.ListFindings:code` | ClassCode | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.ListFindings:dependency` | ClassDependency | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.ListFindings:secret` | ClassSecret | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.ListFindings:other` | ClassOther | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.ConfirmFinding` | every call | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.SetState:confirm` | StateConfirmed | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.SetState:resolve` | StateResolved | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.SetState:dismiss` | StateDismissed | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `security.SetState:revert` | StateOpen | sends nothing | `throttle_authenticated_api`, estimate 1 | sends nothing | sends nothing |
| `actions.RerunRun` | every call | sends nothing | sends nothing | `service`, estimate 1 | `service`, estimate 1 |
| `actions.ApproveRun` | every call | sends nothing | sends nothing | `service`, estimate 1 | sends nothing |

## Published pacing

`ConnectionCaps.Pacing` carries the secondary limits a product publishes, and `Support(CapPacing)` answers their standing: `yes` where they are published, `unknown` where the instance's administrator sets them, `no` where the product publishes none. Set a cap only from figures answered `yes`, and elsewhere pace from the holds and the answers' figures.

| Product | Instances | Standing | Evidence |
| --- | --- | --- | --- |
| GitHub | `github.com` | the product publishes these secondary limits | the figures GitHub lists under "About secondary rate limits" ([REST rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits)): 80 content-generating requests a minute and 500 an hour, 90 seconds of CPU time per 60 seconds of which 60 for GraphQL, 900 points a minute on REST and 2,000 on GraphQL, and 100 concurrent requests across both |
| GitHub | every other | set by the instance's administrator | rate limits are disabled by default on Enterprise Server, and its administrator may set primary and secondary limits ([Enterprise Server rate limits](https://docs.github.com/en/enterprise-server@3.19/rest/using-the-rest-api/rate-limits-for-the-rest-api)) |
| GitLab | every | the product publishes no secondary limits of this kind | an instance's throttles are request counts its administrator sets, with no table of secondary limits ([rate limits](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/)) |
| Gitea | every | the product publishes no secondary limits of this kind | its API documentation states no secondary limits ([API usage](https://docs.gitea.com/development/api-usage)) |
| Forgejo | every | the product publishes no secondary limits of this kind | its API documentation states no secondary limits ([API usage](https://forgejo.org/docs/latest/user/api-usage/)) |

## Rate-limit answers

Every operation reports these answers as `KindRateLimited`, with `RetryAfter` set from the `Retry-After` header where the answer carries one.

| Product | Status | Header | Answer |
| --- | --- | --- | --- |
| GitHub | 403 | `X-RateLimit-Remaining: 0` | the primary or a secondary limit spent, with no budget left in the window |
| GitHub | 403 | `Retry-After`, any value | a secondary limit, whatever X-RateLimit-Remaining reads, as [GitHub documents it](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) |
| GitHub | 403 | none: a message carrying "secondary rate limit" | a secondary limit, whatever X-RateLimit-Remaining reads, where the answer carries no Retry-After |
| GitHub | 429 | none: the status alone | a primary or a secondary limit |
| GitHub | 200, a document's errors and no data | `X-RateLimit-Remaining: 0` | a document's primary or secondary limit spent, with no budget left in the window ([GraphQL rate limits](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#exceeding-the-rate-limit)) |
| GitHub | 200, a document's errors and no data | `Retry-After`, any value | a document's secondary limit, whatever X-RateLimit-Remaining reads |
| GitHub | 200, a document's errors and no data | none: a message carrying "secondary rate limit" | a document's secondary limit, whatever X-RateLimit-Remaining reads |
| GitHub | 403, a document's errors and no data | none: a message carrying "secondary rate limit" | a document's secondary limit, its message in the envelope's errors |
| GitHub | 403, a document's errors and no data | `X-RateLimit-Remaining: 0` and a message carrying "secondary rate limit" | a document's secondary limit with no budget left in the window, its message in the envelope's errors |
| GitHub | 429, a document's errors and no data | `X-RateLimit-Remaining: 0` and a message carrying "secondary rate limit" | a document's secondary limit with no budget left in the window, its message in the envelope's errors |
| GitLab | 429 | none: the status alone | a rate limit |
| Gitea | 403 | `RateLimit: r=0` | a rate limit with no budget left in the window, the structured header's r parameter at 0 |
| Gitea | 429 | none: the status alone | a rate limit |
| Forgejo | 403 | `RateLimit: r=0` | a rate limit with no budget left in the window, the structured header's r parameter at 0 |
| Forgejo | 429 | none: the status alone | a rate limit |

## Rate-limit figures

A failed answer's `Error` carries the figures its answer states: `Pool`, `Remaining`, `Reset` and `Secondary`. Where the answer states none, `Pool` is empty (on the Gitea family a stated figure names `service`, the whole service), `Remaining` reads `BudgetRemainingUnknown` and `Reset` is the zero time. `Pool` is always one of the product's own pool names: an answer naming a pool the library does not list reads as naming none, and its figures are not kept. `BudgetState().Pools` and each client's `PoolOf` read the pool and its figures from every answer.

| Product | Figure | Header | Answer |
| --- | --- | --- | --- |
| GitHub | `Pool` | `X-RateLimit-Resource` | the pool the answer drew on, `core` for REST, `graphql` for documents and `search` for searches, named on a secondary limit too, which holds every pool ([rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#checking-the-status-of-your-rate-limit)) |
| GitHub | `Remaining` | `X-RateLimit-Remaining` | the units left in that pool's window: requests on REST, points on documents |
| GitHub | `Reset` | `X-RateLimit-Reset` | the instant that window renews, in epoch seconds |
| GitHub | `Secondary` | `Retry-After`, or a message carrying "secondary rate limit" | a secondary limit, set on a 403 or 429 carrying either signal whatever X-RateLimit-Remaining reads, and on a document's errors-only answer at 200 carrying either, its message in the envelope's errors ([rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits)) |
| GitLab | `Pool` | `RateLimit-Name` | the throttle the request counted against, the most restrictive one: on gitlab.com `throttle_authenticated_api` for most routes ([response headers](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/#response-headers)) |
| GitLab | `Remaining` | `RateLimit-Remaining` | the requests left in that throttle's window |
| GitLab | `Reset` | `RateLimit-Reset` | the instant that window renews, in epoch seconds |
| GitLab | `Secondary` | none | never set: every limit this product answers names its throttle |
| Gitea | `Pool` | none | empty: the product sends no budget signal (measured on gitea.com); `service`, the whole service, where an instance's proxy states a figure |
| Gitea | `Remaining` | none | `BudgetRemainingUnknown`, since the product sends no budget signal |
| Gitea | `Reset` | none | the zero time, since the product sends no budget signal |
| Gitea | `Secondary` | none | never set: the product has no secondary limit |
| Forgejo | `Pool` | none | `service`: the header's one figure is the whole service's, reported under no name, though the header names its policy (`baseline` on codeberg.org, measured) |
| Forgejo | `Remaining` | `RateLimit`, its `r` parameter | the requests left in the window ([RateLimit header fields](https://datatracker.ietf.org/doc/draft-ietf-httpapi-ratelimit-headers/)) |
| Forgejo | `Reset` | `RateLimit`, its `t` parameter | the instant the window renews, counted in seconds after the answer, and the zero time where the header has no `t` |
| Forgejo | `Secondary` | none | never set: the product has no secondary limit |

## Conditional reads

The read cache revalidates a REST read whose earlier answer it holds, outside the reads [the read cache](docs/read-cache.md#what-is-never-cached) leaves out, and serves that answer only where the instance answers `304 Not Modified`. A product that sends no validator is never revalidated. The price is what one not-modified answer bills.

| Product | Validators | Price of a 304 | Documents | Answer |
| --- | --- | --- | --- | --- |
| GitHub | `ETag` on most REST routes, weak on the lists measured, and `Last-Modified` on many ([best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests-if-appropriate)) | 0 | not revalidated: a document is a POST ([forming calls](https://docs.github.com/en/graphql/guides/forming-calls-with-graphql#communicating-with-graphql)), and conditional requests for unsafe methods are unsupported (best practices) | a not-modified answer to a conditional request made with an `Authorization` header does not count against the primary rate limit ([best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests-if-appropriate)); measured with an authorized request, the answer carries `ETag`, `Vary`, `Cache-Control` and the `x-ratelimit-*` headers but no `Link` and no `X-OAuth-Scopes`, and two answers with one body and different `Link` headers carried one `ETag`, which therefore covers the body alone: a revalidated page of a list whose body states no total continues wherever it is full, and the identity read, whose scopes ride that header, is never revalidated; nor is a list page that can reach several organisations on a token that is not an App's, since a 304 cannot say whether SAML SSO still withholds an organisation ([SAML SSO](https://docs.github.com/en/rest/authentication/authenticating-to-the-rest-api#personal-access-tokens-and-saml-sso)) |
| GitLab | a weak `ETag` on every REST read answered 200 with a body that sets no validator of its own, computed by Rack's ETag middleware over the body ([rack/etag.rb](https://github.com/rack/rack/blob/v2.2.23/lib/rack/etag.rb#L26-L63)), and no `Last-Modified` on the routes measured | 1 | not revalidated: a document is a POST; the ETag polling GitLab documents serves its own frontend routes ([polling](https://docs.gitlab.com/ee/development/polling.html)) | a not-modified answer is billed like any request ([rate limits](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/)); measured with an authenticated request, `ratelimit-observed` rose across a 304 that carried `link`, `x-next-page`, `x-total` and `x-total-pages` as the 200 did, so revalidation saves the body's transfer, not the request |
| Gitea | none on the JSON API: its writer sets only `Content-Type` ([services/context/base.go](https://github.com/go-gitea/gitea/blob/v28.1.0/services/context/base.go#L114-L120)); the raw, media and archive download routes send them ([routers/common/serve.go](https://github.com/go-gitea/gitea/blob/v28.1.0/routers/common/serve.go#L20-L21), [routers/api/v1/repo/file.go](https://github.com/go-gitea/gitea/blob/v28.1.0/routers/api/v1/repo/file.go#L141), [services/repository/archiver/archiver.go](https://github.com/go-gitea/gitea/blob/v28.1.0/services/repository/archiver/archiver.go#L355-L408)), and this library reads none of them; measured on gitea.com | 1 | no GraphQL API: the API is the REST surface its swagger describes ([API usage](https://docs.gitea.com/development/api-usage)), mounted at `/api/v1` with no GraphQL route beside it ([routers/init.go](https://github.com/go-gitea/gitea/blob/v28.1.0/routers/init.go#L183-L185)) | no validator rides a JSON answer, so no read is revalidated, no not-modified answer arises, and the cache stays inert; the price of 1 is this library's own for a product whose API documentation states no exemption ([API usage](https://docs.gitea.com/development/api-usage)), and the product sends no budget signal (measured) |
| Forgejo | none on the JSON API: its writer sets only `Content-Type` ([services/context/base.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/services/context/base.go#L137-L148)); the raw, media and archive download routes send them ([routers/common/serve.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/common/serve.go#L18-L19), [routers/api/v1/repo/file.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/api/v1/repo/file.go#L147) and [#L371-L374](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/api/v1/repo/file.go#L371-L374)), and this library reads none of them; measured on codeberg.org | 1 | no GraphQL API: the API is the REST surface its swagger describes ([API usage](https://forgejo.org/docs/latest/user/api-usage/)), mounted at `/api/v1` and `/api/forgejo/v1`, both REST ([routers/init.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/init.go#L180-L181)) | no validator rides a JSON answer, so no read is revalidated, no not-modified answer arises, and the cache stays inert; the price of 1 is this library's own for a product whose API documentation states no exemption ([API usage](https://forgejo.org/docs/latest/user/api-usage/)), and codeberg.org meters every request (`ratelimit: "baseline";r=1999;t=600`, measured) |
