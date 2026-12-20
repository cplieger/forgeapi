package forgeapi

import (
	"context"
	"strings"
)

// RepoEdit is what [Client.EditRepo] changes on a repository; a nil field is
// left as it is.
type RepoEdit struct {
	// Description is its new description, empty to clear it.
	Description *string
	// Visibility is who may see it, [VisibilityPrivate], [VisibilityPublic]
	// or [VisibilityInternal]. Gitea and Forgejo take no internal, which is
	// their owner's visibility rather than the repository's.
	Visibility *Visibility
	// Topics replaces its topics, an empty list removing every one.
	Topics *[]string
	// DefaultBranch is the branch it names default.
	DefaultBranch *string
}

// checkRepoEdit refuses an edit no forge sends: one changing nothing, a
// visibility no member holds or, where takesInternal is false, internal,
// and an empty default branch.
func checkRepoEdit(req *RepoEdit, takesInternal bool) error {
	switch {
	case req.Description == nil && req.Visibility == nil && req.Topics == nil && req.DefaultBranch == nil:
		return localError(CodeRequestInvalid, "the edit changes nothing")
	case req.Visibility != nil && (*req.Visibility < VisibilityPrivate || *req.Visibility > VisibilityInternal):
		return localError(CodeRequestInvalid, "the visibility is none of private, public or internal")
	case req.Visibility != nil && *req.Visibility == VisibilityInternal && !takesInternal:
		return localError(CodeRequestInvalid, "this forge's repositories take no internal visibility, which is their owner's")
	case req.DefaultBranch != nil && strings.TrimSpace(*req.DefaultBranch) == "":
		return localError(CodeRequestInvalid, "the default branch is empty")
	}
	return nil
}

// editsRecord reports an edit changing a field of the repository record
// itself, which every forge but GitLab writes apart from the topics.
func (req *RepoEdit) editsRecord() bool {
	return req.Description != nil || req.Visibility != nil || req.DefaultBranch != nil
}

// topicsSent is the topic list req replaces the repository's with, never
// nil, since each forge's route requires the list.
func (req *RepoEdit) topicsSent() []string {
	if *req.Topics == nil {
		return []string{}
	}
	return *req.Topics
}

// EditRepo changes a repository's description, visibility, topics or
// default branch, the fields req sets, and answers the repository as the
// forge holds it after. An edit changing nothing is refused
// [CodeRequestInvalid] before any request. Where a forge writes the topics
// apart from the record, each is a write of its own, so a refused second one
// leaves the first written.
//
// Per forge:
//
//	GitHub   for topics, PUT /repos/{owner}/{repo}/topics with names first, which GitHub saves lowercase; then PATCH /repos/{owner}/{repo} with description, visibility and default_branch where the edit sets them, github.com's description listing public and private alone, so internal answers the forge's refusal where the instance has none; an edit of the topics alone reads GET /repos/{owner}/{repo} after; an archived repository refuses every change but its unarchive 403, refused repo_archived; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   PUT /api/v4/projects/{id} with description, visibility, topics and default_branch where the edit sets them (lib/api/projects.rb:780, lib/api/helpers/projects_helpers.rb:71, topics replacing the project's); an archived project takes the edit but a visibility change, which answers 403 (config/authz/permission_groups/internal/project/archived.yml:41); a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    for topics, PUT /api/v1/repos/{owner}/{repo}/topics with topics first, which the instance lowercases and trims, more than 25 answering 422 (routers/api/v1/repo/topic.go); then PATCH /api/v1/repos/{owner}/{repo} with description, private and default_branch where the edit sets them, private false for public, internal refused before any request, being the owner's visibility; a fork's private follows its parent's and a default branch the repository lacks is left as it is, both with no error (routers/api/v1/repo/repo.go updateBasicProperties), the answer carrying what the instance holds; an edit of the topics alone reads GET /api/v1/repos/{owner}/{repo} after; an archived repository takes the edit; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests
//	Forgejo  for topics, PUT /api/v1/repos/{owner}/{repo}/topics with topics first, which the instance lowercases and trims, more than 25 answering 422 (routers/api/v1/repo/topic.go); then PATCH /api/v1/repos/{owner}/{repo} with description, private and default_branch where the edit sets them, private false for public, internal refused before any request, being the owner's visibility; a fork's private follows its parent's and a default branch the repository lacks is left as it is, both with no error (routers/api/v1/repo/repo.go updateBasicProperties), the answer carrying what the instance holds; an edit of the topics alone reads GET /api/v1/repos/{owner}/{repo} after; an archived repository takes the edit; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	EditRepo  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	ArchivedAt  cannot supply  zero: the REST repository record carries no archive time; the owner-scoped list's document reads archivedAt
//	Empty       cannot supply  false: the REST repository record carries no emptiness; the owner-scoped list's document reads isEmpty
//
// GitLab departs from the normalized contract:
//
//	PushedAt                                    cannot supply        zero: the project entities carry no push time; last_activity_at is UpdatedAt
//	ArchivedAt                                  cannot supply        zero: the project entities carry archived and no archive time (lib/api/entities/project.rb:49)
//	IsTemplate                                  cannot supply        false: a GitLab project carries no template flag
//	Ref                                         differs in spelling  namespace path selector
//	Affordances.Support(CapHasIssues).Evidence  cannot supply        no source on the row
//	Affordances.Support(CapCanPush)             cannot supply        SupportUnknown: the write answers the Project entity, which carries no project or group access (lib/api/entities/project_with_access.rb:5-6 adds them on the read)
//
// Gitea departs from the normalized contract:
//
//	PushedAt               cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//	Owner.Kind, before 28  cannot supply  OwnerUnknown before 28, whose repository record states no owner type, where ReadRepo reads the owner; from 28 the record's
//
// Forgejo departs from the normalized contract:
//
//	PushedAt    cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//	Owner.Kind  cannot supply  OwnerUnknown: the repository record states no owner type, where ReadRepo reads the owner
func (c *Client) EditRepo(ctx context.Context, repo RepoRef, req RepoEdit) (Repository, error) {
	v, err := c.d.editRepo(ctx, repo, &req)
	return v, c.errOf(err)
}

// ArchiveRepo archives a repository, which every forge then holds read-only
// until [Client.UnarchiveRepo], and answers it as the forge holds it after.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo} with archived=true; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/archive, which needs the Owner role; an archived project answers 400 (app/services/projects/archive_service.rb:11, lib/api/projects.rb:839); a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo} with archived=true; a mirror answers 422 (routers/api/v1/repo/repo.go updateRepoArchivedState); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo} with archived=true; a mirror answers 422 (routers/api/v1/repo/repo.go updateRepoArchivedState); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ArchiveRepo  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	ArchivedAt  cannot supply  zero: the REST repository record carries no archive time; the owner-scoped list's document reads archivedAt
//	Empty       cannot supply  false: the REST repository record carries no emptiness; the owner-scoped list's document reads isEmpty
//
// GitLab departs from the normalized contract:
//
//	PushedAt                                    cannot supply        zero: the project entities carry no push time; last_activity_at is UpdatedAt
//	ArchivedAt                                  cannot supply        zero: the project entities carry archived and no archive time (lib/api/entities/project.rb:49)
//	IsTemplate                                  cannot supply        false: a GitLab project carries no template flag
//	Ref                                         differs in spelling  namespace path selector
//	Affordances.Support(CapHasIssues).Evidence  cannot supply        no source on the row
//
// Gitea departs from the normalized contract:
//
//	PushedAt               cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//	Owner.Kind, before 28  cannot supply  OwnerUnknown before 28, whose repository record states no owner type, where ReadRepo reads the owner; from 28 the record's
//
// Forgejo departs from the normalized contract:
//
//	PushedAt    cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//	Owner.Kind  cannot supply  OwnerUnknown: the repository record states no owner type, where ReadRepo reads the owner
func (c *Client) ArchiveRepo(ctx context.Context, repo RepoRef) (Repository, error) {
	v, err := c.d.archiveRepo(ctx, repo, true)
	return v, c.errOf(err)
}

// UnarchiveRepo lifts a repository's archive and answers it as the forge
// holds it after. Unarchiving a repository that is not archived is no error.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo} with archived=false; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/unarchive, which needs the Owner role and leaves a project that is not archived as it is (lib/api/projects.rb:843-845); a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo} with archived=false; a mirror answers 422 (routers/api/v1/repo/repo.go updateRepoArchivedState); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo} with archived=false; a mirror answers 422 (routers/api/v1/repo/repo.go updateRepoArchivedState); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	UnarchiveRepo  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	ArchivedAt  cannot supply  zero: the REST repository record carries no archive time; the owner-scoped list's document reads archivedAt
//	Empty       cannot supply  false: the REST repository record carries no emptiness; the owner-scoped list's document reads isEmpty
//
// GitLab departs from the normalized contract:
//
//	PushedAt                                    cannot supply        zero: the project entities carry no push time; last_activity_at is UpdatedAt
//	ArchivedAt                                  cannot supply        zero: the project entities carry archived and no archive time (lib/api/entities/project.rb:49)
//	IsTemplate                                  cannot supply        false: a GitLab project carries no template flag
//	Ref                                         differs in spelling  namespace path selector
//	Affordances.Support(CapHasIssues).Evidence  cannot supply        no source on the row
//	Affordances.Support(CapCanPush)             cannot supply        SupportUnknown: the write answers the Project entity, which carries no project or group access (lib/api/entities/project_with_access.rb:5-6 adds them on the read)
//
// Gitea departs from the normalized contract:
//
//	PushedAt               cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//	Owner.Kind, before 28  cannot supply  OwnerUnknown before 28, whose repository record states no owner type, where ReadRepo reads the owner; from 28 the record's
//
// Forgejo departs from the normalized contract:
//
//	PushedAt    cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//	Owner.Kind  cannot supply  OwnerUnknown: the repository record states no owner type, where ReadRepo reads the owner
func (c *Client) UnarchiveRepo(ctx context.Context, repo RepoRef) (Repository, error) {
	v, err := c.d.archiveRepo(ctx, repo, false)
	return v, c.errOf(err)
}

// archiveOp is the operation that archives a repository where archived is
// set, and lifts its archive otherwise.
func archiveOp(archived bool) string {
	if archived {
		return "ArchiveRepo"
	}
	return "UnarchiveRepo"
}
