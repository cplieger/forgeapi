package forgeapi

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Release is one release of a repository. A field only some forges send is
// zero on the others, its godoc naming the ones that send it.
type Release struct {
	// TagName is the tag it points at.
	TagName string
	// Name is its title.
	Name string
	// Body is its notes.
	Body string
	// WebURL is its page on the instance.
	WebURL string
	// Target is what its tag was created at: the branch or commit the
	// release names on GitHub, Gitea and Forgejo, and on GitLab the commit
	// its tag points to.
	Target string
	// Author is the login of the account that published it, and AuthorKind
	// that account's kind where the forge says.
	Author     string
	AuthorKind AccountKind
	// CreatedAt is when it was created.
	CreatedAt time.Time
	// PublishedAt is when it was published, zero for a draft; on GitLab
	// its released_at, which may lie ahead.
	PublishedAt time.Time
	// UpdatedAt is its last change. Only GitHub sends it.
	UpdatedAt time.Time
	// Draft reports an unpublished release. GitLab has none.
	Draft bool
	// Prerelease reports a prerelease. GitLab has none.
	Prerelease bool
	// Kind is when it is released against when it was created. Only GitLab
	// sends it.
	Kind ReleaseKind
	// Immutable reports a release whose tag and assets can no longer
	// change. Only GitHub sends it.
	Immutable bool
	// HideArchiveLinks reports a release whose source archives its page
	// hides. Only Forgejo sends it.
	HideArchiveLinks bool
	// ZipDownloads and TarDownloads are how often its source archives were
	// downloaded, [CountUnknown] where the forge counts none. Only Forgejo
	// sends them.
	ZipDownloads int
	TarDownloads int
	// Assets are the files and links it carries.
	Assets []Asset
}

// ReleaseKind is when a release is released against when it was created,
// GitLab's upcoming and historical releases.
type ReleaseKind int

// The ReleaseKind members.
const (
	// ReleaseKindUnknown is the zero value: the forge has no such kind.
	ReleaseKindUnknown ReleaseKind = iota
	// ReleaseKindCurrent is a release released when it was created, or
	// later, and not ahead of now.
	ReleaseKindCurrent
	// ReleaseKindUpcoming is a release whose release time lies ahead.
	ReleaseKindUpcoming
	// ReleaseKindHistorical is a release released before it was created.
	ReleaseKindHistorical
)

// String returns the member's spelling: "unknown", "current", "upcoming" or
// "historical".
func (k ReleaseKind) String() string {
	return nameOf([]string{nameUnknown, "current", "upcoming", "historical"}, k)
}

var _ fmt.Stringer = ReleaseKind(0)

// Asset is one file or link a release carries. A field only some forges send
// is zero on the others, its godoc naming the ones that send it.
type Asset struct {
	// Name is its file name, or a link's name.
	Name string
	// DownloadURL is the forge's own address of its bytes: GitHub's, Gitea's
	// and Forgejo's browser_download_url, a GitLab link's url.
	DownloadURL string
	// ContentType is its media type. Only GitHub sends it.
	ContentType string
	// Digest is what the forge computed over its bytes when it was uploaded, as
	// "sha256:" and lower-case hex, empty for a file GitHub holds without one.
	// It tells a damaged file, not a forged release: whoever can replace the
	// file gets a new digest with it. Only GitHub sends it.
	Digest string
	// Size is its size in bytes. GitLab sends none.
	Size int64
	// Downloads is how often it was downloaded, [CountUnknown] where the
	// forge counts none.
	Downloads int
	// CreatedAt is when it was uploaded. GitLab sends none.
	CreatedAt time.Time
	// UpdatedAt is its last change. Only GitHub sends it.
	UpdatedAt time.Time
	// LinkType is a GitLab link's kind. Only GitLab sends it.
	LinkType AssetLinkType
	// External reports a link to bytes another server holds. Only Forgejo
	// sends it.
	External bool
}

// AssetLinkType is the kind of a GitLab release link.
type AssetLinkType int

// The AssetLinkType members, GitLab's link_type values
// (app/models/releases/link.rb:34-39).
const (
	// AssetLinkUnknown is the zero value: the forge names no kind, or one
	// outside the mapping table, which is counted and logged.
	AssetLinkUnknown AssetLinkType = iota
	// AssetLinkOther is any other file.
	AssetLinkOther
	// AssetLinkRunbook is a runbook.
	AssetLinkRunbook
	// AssetLinkImage is an image.
	AssetLinkImage
	// AssetLinkPackage is a package.
	AssetLinkPackage
)

// String returns the member's spelling, GitLab's own: "unknown", "other",
// "runbook", "image" or "package".
func (t AssetLinkType) String() string {
	return nameOf(assetLinkNames, t)
}

// assetLinkNames is each AssetLinkType member's spelling, in member order.
var assetLinkNames = []string{nameUnknown, memberOther, "runbook", "image", memberPackage}

var _ fmt.Stringer = AssetLinkType(0)

// LatestMark is whether [Client.CreateRelease] marks the release the
// repository's latest.
type LatestMark int

// The LatestMark members, GitHub's make_latest values.
const (
	// LatestUnknown is the zero value: no mark is sent, so the forge's
	// default applies.
	LatestUnknown LatestMark = iota
	// LatestYes marks it the latest.
	LatestYes
	// LatestNo leaves the latest as it is.
	LatestNo
	// LatestLegacy leaves GitHub to pick the latest by creation date and
	// semantic version.
	LatestLegacy
)

// String returns the member's spelling: "unknown", "true", "false" or
// "legacy", GitHub's own.
func (m LatestMark) String() string {
	return nameOf([]string{nameUnknown, memberTrue, memberFalse, "legacy"}, m)
}

var _ fmt.Stringer = LatestMark(0)

// AssetLink is one link [Client.CreateRelease] adds to a GitLab release.
type AssetLink struct {
	// Name is its name, unique within the release.
	Name string
	// URL is the address of its bytes, unique within the release.
	URL string
	// DirectPath is the path, below the release's own downloads address,
	// that redirects to URL; empty sends none.
	DirectPath string
	// LinkType is its kind; [AssetLinkUnknown] sends none, which GitLab
	// reads as other.
	LinkType AssetLinkType
}

// NewRelease describes a release to cut. An input the forge does not take
// is refused [CodeRequestInvalid] before any request, its godoc naming the
// forges that take it.
type NewRelease struct {
	// TagName is the tag it points at, created where it does not exist;
	// required.
	TagName string
	// Name is its title.
	Name string
	// Body is its notes.
	Body string
	// Target is the commit or branch a tag that does not exist yet is
	// created at; empty is the default branch.
	Target string
	// TagMessage makes a tag that does not exist yet an annotated tag with
	// this message. Only GitLab and Gitea take it.
	TagMessage string
	// Draft creates it unpublished. GitLab takes none.
	Draft bool
	// Prerelease marks it a prerelease. GitLab takes none.
	Prerelease bool
	// MakeLatest is whether it becomes the latest. Only GitHub takes it.
	MakeLatest LatestMark
	// GenerateNotes has GitHub write notes from the changes since the last
	// release, after Body. Only GitHub takes it.
	GenerateNotes bool
	// DiscussionCategory opens a discussion of it in this category. Only
	// GitHub takes it.
	DiscussionCategory string
	// Milestones are the titles of the milestones it closes. Only GitLab
	// takes them.
	Milestones []string
	// AssetLinks are links it carries from the start. Only GitLab takes
	// them.
	AssetLinks []AssetLink
	// ReleasedAt is its release time, ahead of now for an upcoming release
	// or before it for a historical one; zero is now. Only GitLab takes it.
	ReleasedAt time.Time
	// HideArchiveLinks hides its source archives from its page. Only
	// Forgejo takes it.
	HideArchiveLinks bool
}

// releaseTakes is which [NewRelease] inputs a forge takes beside TagName,
// Name, Body and Target.
type releaseTakes struct {
	tagMessage, draft, latest, githubNotes, gitlabInputs, hideArchives, retag bool
}

// checkNewRelease refuses a release a forge cannot cut: no tag name, a tag
// name or link the forge cannot carry, or an input the forge does not take.
func checkNewRelease(req *NewRelease, takes releaseTakes) error {
	if err := checkTagName(req.TagName); err != nil {
		return err
	}
	if req.MakeLatest < LatestUnknown || req.MakeLatest > LatestLegacy {
		return localError(CodeRequestInvalid, "the latest mark is none of yes, no or legacy")
	}
	if err := takes.refuse(req); err != nil {
		return err
	}
	return checkAssetLinks(req.AssetLinks)
}

// refuse refuses an input of req the forge does not take.
func (t releaseTakes) refuse(req *NewRelease) error {
	return t.refuseAsked(releaseAsks(req))
}

// refuseAsked refuses an input asked names the forge does not take.
func (t releaseTakes) refuseAsked(asked releaseTakes) error {
	switch {
	case asked.tagMessage && !t.tagMessage:
		return localError(CodeRequestInvalid, "this forge's release creation takes no tag message")
	case asked.draft && !t.draft:
		return localError(CodeRequestInvalid, "this forge's release has no draft and no prerelease")
	case asked.latest && !t.latest:
		return localError(CodeRequestInvalid, "this forge's release creation takes no latest mark")
	case asked.githubNotes && !t.githubNotes:
		return localError(CodeRequestInvalid, "only GitHub's release creation generates notes or opens a discussion")
	case asked.gitlabInputs && !t.gitlabInputs:
		return localError(CodeRequestInvalid, "only GitLab's release creation takes milestones, asset links or a release time")
	case asked.hideArchives && !t.hideArchives:
		return localError(CodeRequestInvalid, "only Forgejo's release creation hides its archive links")
	}
	return nil
}

// releaseAsks is which of the inputs [releaseTakes] names req sets.
func releaseAsks(req *NewRelease) releaseTakes {
	return releaseTakes{
		tagMessage:   req.TagMessage != "",
		draft:        req.Draft || req.Prerelease,
		latest:       req.MakeLatest != LatestUnknown,
		githubNotes:  req.GenerateNotes || req.DiscussionCategory != "",
		gitlabInputs: len(req.Milestones) > 0 || len(req.AssetLinks) > 0 || !req.ReleasedAt.IsZero(),
		hideArchives: req.HideArchiveLinks,
	}
}

// checkAssetLinks refuses a link with no name, no URL or a type outside
// [AssetLinkType]'s members.
func checkAssetLinks(links []AssetLink) error {
	for _, l := range links {
		if l.Name == "" || l.URL == "" || l.LinkType < AssetLinkUnknown || l.LinkType > AssetLinkPackage {
			return localError(CodeRequestInvalid, "an asset link has no name, no URL or a type outside other, runbook, image and package")
		}
	}
	return nil
}

// ReleaseEdit is what [Client.EditRelease] changes on a release; a nil
// field, and LatestUnknown, is left as it is. An edit changing nothing, or
// an input the forge does not take, is refused [CodeRequestInvalid] before
// any request, each field's godoc naming the forges that take it.
type ReleaseEdit struct {
	// TagName moves it to another tag. GitLab takes none: its tag keys it.
	TagName *string
	// Target is what a tag that does not exist yet is created at. GitLab
	// takes none.
	Target *string
	// Name is its new title.
	Name *string
	// Body is its new notes.
	Body *string
	// Draft and Prerelease change its marks. GitLab takes neither.
	Draft      *bool
	Prerelease *bool
	// DiscussionCategory opens a discussion of it in this category. Only
	// GitHub takes it.
	DiscussionCategory *string
	// Milestones are the titles of the milestones it closes, every one in
	// place of the ones it had. Only GitLab takes them.
	Milestones *[]string
	// ReleasedAt is its new release time. Only GitLab takes it.
	ReleasedAt *time.Time
	// HideArchiveLinks changes whether its page hides its source archives.
	// Only Forgejo takes it.
	HideArchiveLinks *bool
	// MakeLatest is whether it becomes the latest. Only GitHub takes it.
	MakeLatest LatestMark
}

// checkReleaseEdit refuses an edit of tag's release a forge cannot send:
// one changing nothing, a tag name outside the ref form, and an input the
// forge does not take.
func checkReleaseEdit(tag string, req *ReleaseEdit, takes releaseTakes) error {
	if err := checkTagName(tag); err != nil {
		return err
	}
	if req.TagName != nil {
		if err := checkTagName(*req.TagName); err != nil {
			return err
		}
	}
	asked := releaseTakes{
		retag:        req.TagName != nil || req.Target != nil,
		draft:        req.Draft != nil || req.Prerelease != nil,
		latest:       req.MakeLatest != LatestUnknown,
		githubNotes:  req.DiscussionCategory != nil,
		gitlabInputs: req.Milestones != nil || req.ReleasedAt != nil,
		hideArchives: req.HideArchiveLinks != nil,
	}
	switch {
	case asked == releaseTakes{} && req.Name == nil && req.Body == nil:
		return localError(CodeRequestInvalid, "the edit changes nothing")
	case req.MakeLatest < LatestUnknown || req.MakeLatest > LatestLegacy:
		return localError(CodeRequestInvalid, "the latest mark is none of yes, no or legacy")
	case asked.retag && !takes.retag:
		return localError(CodeRequestInvalid, "this forge keys a release by its tag and takes no new tag or target")
	}
	return takes.refuseAsked(asked)
}

// checkTagName refuses a tag name a release or tag route cannot address:
// [transport.Ref]'s rule, which every route's path carries it by.
func checkTagName(name string) error {
	if fe := transport.CheckRef(name); fe != nil {
		return fe
	}
	return nil
}

// Tag is one tag of a repository. A field only some forges send is zero on
// the others, its godoc naming the ones that send it.
type Tag struct {
	// CreatedAt is when an annotated tag was made, zero for a lightweight
	// one. Only GitLab sends it.
	CreatedAt time.Time
	// Name is its short name, "v1.2.0".
	Name string
	// Commit is the full id of the commit it points to.
	Commit string
	// Message is an annotated tag's message. GitHub sends none.
	Message string
	// Protected reports a tag a protection rule covers. Only GitLab sends
	// it.
	Protected bool
}

// NewTag is the tag [Client.CreateTag] creates.
type NewTag struct {
	// Name is its short name, "v1.2.0"; required.
	Name string
	// Target is the commit id, branch or tag it is created at; empty is the
	// default branch.
	Target string
	// Message makes it an annotated tag with this message; empty creates a
	// lightweight tag.
	Message string
}

// checkNewTag refuses a tag no route can carry: a name or target outside
// [transport.Ref]'s rule.
func checkNewTag(req *NewTag) error {
	if err := checkTagName(req.Name); err != nil {
		return err
	}
	if req.Target != "" {
		return checkTagName(req.Target)
	}
	return nil
}

// tagSegments is name's route parts for a route taking it as path
// segments, its "/" kept, after the literal prefix under.
func tagSegments(under, name string) []transport.Part {
	parts := []transport.Part{transport.Literal(under)}
	for i, component := range strings.Split(name, "/") {
		if i > 0 {
			parts = append(parts, transport.Literal("/"))
		}
		parts = append(parts, transport.Name(component))
	}
	return parts
}

// WithTagPrefix holds a tag list to the tags whose name starts with prefix,
// compared byte for byte. A nonempty prefix must pass [ValidateRef] once one
// trailing "/" is dropped, else it is refused with [CodeRefInvalid]; every
// other list refuses a nonempty prefix with [CodeRequestInvalid].
//
// Default: every tag, which an empty prefix also sets.
func WithTagPrefix(prefix string) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.TagPrefix = prefix
		ls.TagPrefixSet = prefix != ""
	})
}

// takesNoTagFilter refuses a tag prefix on list, a list of something other
// than tags.
func takesNoTagFilter(set *transport.ListSettings, list string) error {
	if set.TagPrefixSet {
		return localError(CodeRequestInvalid, list+" lists no tags and takes no WithTagPrefix")
	}
	return nil
}

// tagListing resolves one tag list's options: every option but the page
// bound, the continuation and the prefix refused, and a prefix
// [WithTagPrefix] refuses.
func tagListing(set *transport.ListSettings) error {
	prefix := set.TagPrefix
	set.TagPrefixSet = false
	err := fixedListing(set, "ListTags")
	set.TagPrefixSet = prefix != ""
	if err != nil || !set.TagPrefixSet {
		return err
	}
	return checkTagName(tagPrefixSent(prefix))
}

// tagPrefixSent is the prefix a forge's filter is sent, its one trailing
// "/" dropped, which no route's path or search carries; every answer is
// held to the whole prefix after.
func tagPrefixSent(prefix string) string {
	return strings.TrimSuffix(prefix, "/")
}

// prefixed is tags with every tag whose name lacks prefix dropped.
func prefixed(tags []Tag, prefix string) []Tag {
	out := tags[:0]
	for _, t := range tags {
		if strings.HasPrefix(t.Name, prefix) {
			out = append(out, t)
		}
	}
	return out
}

// ListReleases lists one page of repo's releases, newest first. It takes
// [WithPageBound] and [WithAfter].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases with the smaller of the page bound and 25 as its page size, since a release carries its assets inline; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests per page
//	GitLab   GET /api/v4/projects/{id}/releases with the page bound as its page size, newest release time first; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home; X-Total states the page's Total, 1 to 2 requests per page
//	Gitea    GET /api/v1/repos/{owner}/{repo}/releases at the smaller of the page bound and the instance's max_response_items; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/releases at the smaller of the page bound and the instance's max_response_items; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListReleases  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Items[].Kind                                cannot supply  ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Items[].Assets[].LinkType                   cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	Items[].HideArchiveLinks                    cannot supply  false: only Forgejo hides a release's source archives
//	Items[].ZipDownloads, Items[].TarDownloads  cannot supply  CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Items[].Assets[].External                   cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//	Total                                       cannot supply  nil: the route states no total
//
// GitLab departs from the normalized contract:
//
//	Items[].UpdatedAt                           cannot supply        zero: only GitHub's release record carries updated_at
//	Items[].Immutable                           cannot supply        false: only GitHub makes a release immutable
//	Items[].Assets[].ContentType                cannot supply        empty: only GitHub's asset record carries content_type
//	Items[].Assets[].Digest                     cannot supply        empty: only GitHub's asset record carries digest
//	Items[].Assets[].UpdatedAt                  cannot supply        zero: only GitHub's asset record carries updated_at
//	Items[].HideArchiveLinks                    cannot supply        false: only Forgejo hides a release's source archives
//	Items[].ZipDownloads, Items[].TarDownloads  cannot supply        CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Items[].Assets[].External                   cannot supply        false: only Forgejo's assets link to bytes another server holds (type external)
//	Items[].AuthorKind                          cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/release.rb:11)
//	Items[].Draft                               cannot supply        false: GitLab has no draft release (lib/api/entities/basic_release_details.rb)
//	Items[].Prerelease                          cannot supply        false: GitLab has no prerelease (lib/api/entities/basic_release_details.rb)
//	Items[].Assets[].Size                       cannot supply        zero: a release link carries no size (lib/api/entities/releases/link.rb)
//	Items[].Assets[].Downloads                  cannot supply        CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)
//	Items[].Assets[].CreatedAt                  cannot supply        zero: a release link carries no time (lib/api/entities/releases/link.rb)
//	Items[].Target                              differs in shape     commit.id, the commit the tag points to (lib/api/entities/release.rb:12), which a reader without code access is not sent, where the others answer the branch or commit the release was created at
//	Items[].PublishedAt                         differs in spelling  released_at, which lies ahead of now on an upcoming release
//
// Gitea departs from the normalized contract:
//
//	Items[].UpdatedAt                           cannot supply     zero: only GitHub's release record carries updated_at
//	Items[].Immutable                           cannot supply     false: only GitHub makes a release immutable
//	Items[].Assets[].ContentType                cannot supply     empty: only GitHub's asset record carries content_type
//	Items[].Assets[].Digest                     cannot supply     empty: only GitHub's asset record carries digest
//	Items[].Assets[].UpdatedAt                  cannot supply     zero: only GitHub's asset record carries updated_at
//	Items[].Kind                                cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Items[].Assets[].LinkType                   cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	Items[].HideArchiveLinks                    cannot supply     false: only Forgejo hides a release's source archives
//	Items[].ZipDownloads, Items[].TarDownloads  cannot supply     CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Items[].Assets[].External                   cannot supply     false: only Forgejo's assets link to bytes another server holds (type external)
//	Items[].AuthorKind, before 28               cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Items[].PublishedAt                         differs in shape  before 28 the creation time, the release record holding no publication time (services/convert/release.go:29 at v1.27.3); from 28 the publication time; zero for a draft
//
// Forgejo departs from the normalized contract:
//
//	Items[].UpdatedAt             cannot supply     zero: only GitHub's release record carries updated_at
//	Items[].Immutable             cannot supply     false: only GitHub makes a release immutable
//	Items[].Assets[].ContentType  cannot supply     empty: only GitHub's asset record carries content_type
//	Items[].Assets[].Digest       cannot supply     empty: only GitHub's asset record carries digest
//	Items[].Assets[].UpdatedAt    cannot supply     zero: only GitHub's asset record carries updated_at
//	Items[].Kind                  cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Items[].Assets[].LinkType     cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	Items[].AuthorKind            cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3)
//	Items[].PublishedAt           differs in shape  the creation time, the release record holding no publication time (services/convert/release.go:30 at v17.0.3); zero for a draft
func (c *Client) ListReleases(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Release], error) {
	v, err := c.d.listReleases(ctx, repo, opts...)
	return v, c.errOf(err)
}

// LatestRelease is the release the forge names repo's latest: GitHub's,
// Gitea's and Forgejo's newest published release that is no prerelease, or
// the one GitHub was told is, and GitLab's newest by release time. A
// repository with none answers [KindNotFound].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases/latest, the release marked latest, else the newest that is neither a draft nor a prerelease; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home, which the stale refusal carries; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests
//	GitLab   GET /api/v4/projects/{id}/releases with order_by=released_at, sort=desc and per_page=1, the finder permalink/latest reads (lib/api/releases.rb:449-451), whose own answer is a redirect to /projects/{id}/releases/{tag} that a moved project's cannot be told from; an empty page is no release only where it states the list ends, one naming a page after it refused answer_mismatch; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, which the stale refusal carries, 1 to 2 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/releases/latest, served from 1.19, the newest release that is neither a draft nor a prerelease; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 1 to 2 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/releases/latest, served from 1.19, its numbering before 7.0, the newest release that is neither a draft nor a prerelease; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	LatestRelease  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Kind                        cannot supply  ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply  false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply  CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//
// GitLab departs from the normalized contract:
//
//	UpdatedAt                   cannot supply        zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply        false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply        empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply        empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply        zero: only GitHub's asset record carries updated_at
//	HideArchiveLinks            cannot supply        false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply        CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply        false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind                  cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/release.rb:11)
//	Draft                       cannot supply        false: GitLab has no draft release (lib/api/entities/basic_release_details.rb)
//	Prerelease                  cannot supply        false: GitLab has no prerelease (lib/api/entities/basic_release_details.rb)
//	Assets[].Size               cannot supply        zero: a release link carries no size (lib/api/entities/releases/link.rb)
//	Assets[].Downloads          cannot supply        CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)
//	Assets[].CreatedAt          cannot supply        zero: a release link carries no time (lib/api/entities/releases/link.rb)
//	Target                      differs in shape     commit.id, the commit the tag points to (lib/api/entities/release.rb:12), which a reader without code access is not sent, where the others answer the branch or commit the release was created at
//	PublishedAt                 differs in spelling  released_at, which lies ahead of now on an upcoming release
//
// Gitea departs from the normalized contract:
//
//	UpdatedAt                   cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                        cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply     false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply     CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply     false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind, before 28       cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	PublishedAt                 differs in shape  before 28 the creation time, the release record holding no publication time (services/convert/release.go:29 at v1.27.3); from 28 the publication time; zero for a draft
//
// Forgejo departs from the normalized contract:
//
//	UpdatedAt             cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable             cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType  cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest       cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt    cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                  cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType     cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	AuthorKind            cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3)
//	PublishedAt           differs in shape  the creation time, the release record holding no publication time (services/convert/release.go:30 at v17.0.3); zero for a draft
func (c *Client) LatestRelease(ctx context.Context, repo RepoRef) (Release, error) {
	v, err := c.d.latestRelease(ctx, repo)
	return v, c.errOf(err)
}

// ReleaseByTag is repo's release of tag, [KindNotFound] where the tag has
// none. A tag name outside [WithTagPrefix]'s form is refused
// [CodeRefInvalid] before any request.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases/tags/{tag}, the tag sent as one argument; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home, which the stale refusal carries; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests
//	GitLab   GET /api/v4/projects/{id}/releases/{tag}, the tag sent as one argument with its / encoded; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, which the stale refusal carries, 1 to 2 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag}, the tag sent as one argument; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 1 to 2 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag}, the tag sent as one argument; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReleaseByTag  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Kind                        cannot supply  ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply  false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply  CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//
// GitLab departs from the normalized contract:
//
//	UpdatedAt                   cannot supply        zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply        false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply        empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply        empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply        zero: only GitHub's asset record carries updated_at
//	HideArchiveLinks            cannot supply        false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply        CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply        false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind                  cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/release.rb:11)
//	Draft                       cannot supply        false: GitLab has no draft release (lib/api/entities/basic_release_details.rb)
//	Prerelease                  cannot supply        false: GitLab has no prerelease (lib/api/entities/basic_release_details.rb)
//	Assets[].Size               cannot supply        zero: a release link carries no size (lib/api/entities/releases/link.rb)
//	Assets[].Downloads          cannot supply        CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)
//	Assets[].CreatedAt          cannot supply        zero: a release link carries no time (lib/api/entities/releases/link.rb)
//	Target                      differs in shape     commit.id, the commit the tag points to (lib/api/entities/release.rb:12), which a reader without code access is not sent, where the others answer the branch or commit the release was created at
//	PublishedAt                 differs in spelling  released_at, which lies ahead of now on an upcoming release
//
// Gitea departs from the normalized contract:
//
//	UpdatedAt                   cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                        cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply     false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply     CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply     false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind, before 28       cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	PublishedAt                 differs in shape  before 28 the creation time, the release record holding no publication time (services/convert/release.go:29 at v1.27.3); from 28 the publication time; zero for a draft
//
// Forgejo departs from the normalized contract:
//
//	UpdatedAt             cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable             cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType  cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest       cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt    cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                  cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType     cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	AuthorKind            cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3)
//	PublishedAt           differs in shape  the creation time, the release record holding no publication time (services/convert/release.go:30 at v17.0.3); zero for a draft
func (c *Client) ReleaseByTag(ctx context.Context, repo RepoRef, tag string) (Release, error) {
	v, err := c.d.releaseByTag(ctx, repo, tag)
	return v, c.errOf(err)
}

// CreateRelease cuts a release and answers it as the forge created it.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/releases with tag_name, target_commitish, name, body, draft, prerelease, make_latest, generate_release_notes and discussion_category_name; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/releases with tag_name, name, description, ref, tag_message, milestones, assets.links and released_at (lib/api/releases.rb:262-302); a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/releases with tag_name, target_commitish, name, body, draft and prerelease, and tag_message on Gitea, hide_archive_links on Forgejo; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/releases with tag_name, target_commitish, name, body, draft and prerelease, and tag_message on Gitea, hide_archive_links on Forgejo; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CreateRelease  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Kind                        cannot supply  ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply  false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply  CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//
// GitLab departs from the normalized contract:
//
//	UpdatedAt                   cannot supply        zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply        false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply        empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply        empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply        zero: only GitHub's asset record carries updated_at
//	HideArchiveLinks            cannot supply        false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply        CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply        false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind                  cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/release.rb:11)
//	Draft                       cannot supply        false: GitLab has no draft release (lib/api/entities/basic_release_details.rb)
//	Prerelease                  cannot supply        false: GitLab has no prerelease (lib/api/entities/basic_release_details.rb)
//	Assets[].Size               cannot supply        zero: a release link carries no size (lib/api/entities/releases/link.rb)
//	Assets[].Downloads          cannot supply        CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)
//	Assets[].CreatedAt          cannot supply        zero: a release link carries no time (lib/api/entities/releases/link.rb)
//	Target                      differs in shape     commit.id, the commit the tag points to (lib/api/entities/release.rb:12), which a reader without code access is not sent, where the others answer the branch or commit the release was created at
//	PublishedAt                 differs in spelling  released_at, which lies ahead of now on an upcoming release
//
// Gitea departs from the normalized contract:
//
//	UpdatedAt                   cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                        cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply     false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply     CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply     false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind, before 28       cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	PublishedAt                 differs in shape  before 28 the creation time, the release record holding no publication time (services/convert/release.go:29 at v1.27.3); from 28 the publication time; zero for a draft
//
// Forgejo departs from the normalized contract:
//
//	UpdatedAt             cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable             cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType  cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest       cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt    cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                  cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType     cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	AuthorKind            cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3)
//	PublishedAt           differs in shape  the creation time, the release record holding no publication time (services/convert/release.go:30 at v17.0.3); zero for a draft
func (c *Client) CreateRelease(ctx context.Context, repo RepoRef, req NewRelease) (Release, error) {
	v, err := c.d.createRelease(ctx, repo, &req)
	return v, c.errOf(err)
}

// ListTags lists one page of repo's tags, whether or not a release names
// them. It takes [WithTagPrefix], [WithPageBound] and [WithAfter].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/tags with the page bound as its page size; under WithTagPrefix GET /repos/{owner}/{repo}/git/matching-refs/tags/{prefix}, the prefix without its one trailing /, which answers every tag under it in one page whatever the page bound, the rows whose name lacks the whole prefix dropped; its one continuation records the page bound as a page-numbered list's does; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests per page
//	GitLab   GET /api/v4/projects/{id}/repository/tags with the page bound as its page size; under WithTagPrefix search=^ and the prefix without its one trailing /, the rows whose name lacks the whole prefix dropped; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, 1 to 2 requests per page
//	Gitea    GET /api/v1/repos/{owner}/{repo}/tags at the smaller of the page bound and the instance's max_response_items; under WithTagPrefix the same pages, the route taking no filter, the rows whose name lacks the prefix dropped, so a page can hold fewer rows than its bound; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/tags at the smaller of the page bound and the instance's max_response_items; under WithTagPrefix the same pages, the route taking no filter, the rows whose name lacks the prefix dropped, so a page can hold fewer rows than its bound; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListTags:all  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously (without WithTagPrefix)
//	ListTags:prefix  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously (WithTagPrefix)
//
// GitHub departs from the normalized contract:
//
//	Items[].CreatedAt                    cannot supply     zero: only GitLab's tag record carries the tag's time (lib/api/entities/tag.rb:30)
//	Items[].Protected                    cannot supply     false: only GitLab's tag record says whether a protection rule covers it
//	Items[].Message                      cannot supply     empty: the tag row carries no message (REST tag: commit, name, node_id, tarball_url, zipball_url)
//	Total                                cannot supply     nil: the route states no total
//	Items[].Commit, under WithTagPrefix  differs in shape  empty for an annotated tag, whose ref names its tag object rather than a commit (REST git-ref object.type tag), where the list without a prefix names the commit
//	Next, under WithTagPrefix            differs in shape  empty after the matching-refs read, which takes no page and answers every matching tag at once, whatever the page bound; only a zero page budget, which sends no read, hands back the continuation
//
// GitLab departs from the normalized contract:
//
//	Total  cannot supply  nil: the route states no total
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Items[].CreatedAt           cannot supply  zero: only GitLab's tag record carries the tag's time (lib/api/entities/tag.rb:30)
//	Items[].Protected           cannot supply  false: only GitLab's tag record says whether a protection rule covers it
//	Total, under WithTagPrefix  cannot supply  nil: X-Total-Count counts every tag, the route taking no filter
func (c *Client) ListTags(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Tag], error) {
	v, err := c.d.listTags(ctx, repo, opts...)
	return v, c.errOf(err)
}

// EditRelease changes repo's release of tag, the fields req sets, and
// answers it as the forge holds it after. A tag with no release answers
// [KindNotFound].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases/tags/{tag} for the id the write routes take; where the repository moved, the redirect that read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; where that read answers 404, as it does for a draft, GET /repos/{owner}/{repo}/releases at 25 a page up to the list page budget for the one release of the tag, refused list_incomplete where the budget ends the list before any release of the tag and request_invalid where two drafts the lookup read carry the tag, nothing written; then PATCH /repos/{owner}/{repo}/releases/{id} with tag_name, target_commitish, name, body, draft, prerelease, make_latest and discussion_category_name where the edit sets them; on the connection's first REST request, GET /versions first, which decides the API version pin, 2 to 4 requests plus up to one per release list page a draft's lookup reads
//	GitLab   PUT /api/v4/projects/{id}/releases/{tag} with name, description, released_at and milestones where the edit sets them (lib/api/releases.rb:337-358), the tag sent as one argument; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the id the edit route takes, then PATCH /api/v1/repos/{owner}/{repo}/releases/{id} with tag_name, target_commitish, name, body, draft and prerelease where the edit sets them, and hide_archive_links on Forgejo; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 2 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the id the edit route takes, then PATCH /api/v1/repos/{owner}/{repo}/releases/{id} with tag_name, target_commitish, name, body, draft and prerelease where the edit sets them, and hide_archive_links on Forgejo; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 2 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	EditRelease  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Kind                        cannot supply  ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply  false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply  CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//
// GitLab departs from the normalized contract:
//
//	UpdatedAt                   cannot supply        zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply        false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply        empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply        empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply        zero: only GitHub's asset record carries updated_at
//	HideArchiveLinks            cannot supply        false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply        CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply        false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind                  cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/release.rb:11)
//	Draft                       cannot supply        false: GitLab has no draft release (lib/api/entities/basic_release_details.rb)
//	Prerelease                  cannot supply        false: GitLab has no prerelease (lib/api/entities/basic_release_details.rb)
//	Assets[].Size               cannot supply        zero: a release link carries no size (lib/api/entities/releases/link.rb)
//	Assets[].Downloads          cannot supply        CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)
//	Assets[].CreatedAt          cannot supply        zero: a release link carries no time (lib/api/entities/releases/link.rb)
//	Target                      differs in shape     commit.id, the commit the tag points to (lib/api/entities/release.rb:12), which a reader without code access is not sent, where the others answer the branch or commit the release was created at
//	PublishedAt                 differs in spelling  released_at, which lies ahead of now on an upcoming release
//
// Gitea departs from the normalized contract:
//
//	UpdatedAt                   cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable                   cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType        cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest             cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt          cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                        cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType           cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	HideArchiveLinks            cannot supply     false: only Forgejo hides a release's source archives
//	ZipDownloads, TarDownloads  cannot supply     CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)
//	Assets[].External           cannot supply     false: only Forgejo's assets link to bytes another server holds (type external)
//	AuthorKind, before 28       cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	PublishedAt                 differs in shape  before 28 the creation time, the release record holding no publication time (services/convert/release.go:29 at v1.27.3); from 28 the publication time; zero for a draft
//
// Forgejo departs from the normalized contract:
//
//	UpdatedAt             cannot supply     zero: only GitHub's release record carries updated_at
//	Immutable             cannot supply     false: only GitHub makes a release immutable
//	Assets[].ContentType  cannot supply     empty: only GitHub's asset record carries content_type
//	Assets[].Digest       cannot supply     empty: only GitHub's asset record carries digest
//	Assets[].UpdatedAt    cannot supply     zero: only GitHub's asset record carries updated_at
//	Kind                  cannot supply     ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)
//	Assets[].LinkType     cannot supply     AssetLinkUnknown: only GitLab's release assets are typed links
//	AuthorKind            cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3)
//	PublishedAt           differs in shape  the creation time, the release record holding no publication time (services/convert/release.go:30 at v17.0.3); zero for a draft
func (c *Client) EditRelease(ctx context.Context, repo RepoRef, tag string, req ReleaseEdit) (Release, error) {
	v, err := c.d.editRelease(ctx, repo, tag, &req)
	return v, c.errOf(err)
}

// DeleteRelease deletes repo's release of tag and keeps the tag. A tag with
// no release answers [KindNotFound].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases/tags/{tag} for the id the write routes take; where the repository moved, the redirect that read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; where that read answers 404, as it does for a draft, GET /repos/{owner}/{repo}/releases at 25 a page up to the list page budget for the one release of the tag, refused list_incomplete where the budget ends the list before any release of the tag and request_invalid where two drafts the lookup read carry the tag, nothing written; then DELETE /repos/{owner}/{repo}/releases/{id}, which keeps the tag; on the connection's first REST request, GET /versions first, which decides the API version pin, 2 to 4 requests plus up to one per release list page a draft's lookup reads
//	GitLab   DELETE /api/v4/projects/{id}/releases/{tag}, which keeps the tag (lib/api/releases.rb:373); a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    DELETE /api/v1/repos/{owner}/{repo}/releases/tags/{tag}, which keeps the tag (routers/api/v1/repo/release_tags.go:122); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  DELETE /api/v1/repos/{owner}/{repo}/releases/tags/{tag}, which keeps the tag (routers/api/v1/repo/release_tags.go:122); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	DeleteRelease  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) DeleteRelease(ctx context.Context, repo RepoRef, tag string) error {
	return c.errOf(c.d.deleteRelease(ctx, repo, tag))
}

// CreateTag creates a tag in repo and answers it as the forge created it. A
// name or target outside [WithTagPrefix]'s form is refused [CodeRefInvalid]
// before any request, and a name the repository already carries answers the
// forge's refusal.
//
// Per forge:
//
//	GitHub   where the target is not a full commit id, GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type for the id of the commit it names, the ref sent as one argument, an answer over 128 bytes refused response_too_large and one naming no full commit id answer_mismatch, after GET /repos/{owner}/{repo} for the default branch where it is empty, since the routes below take a commit id alone; for an annotated tag POST /repos/{owner}/{repo}/git/tags with tag, message, object and type commit, then POST /repos/{owner}/{repo}/git/refs with refs/tags/ and the name and the tag object's id or the commit's; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 5 requests
//	GitLab   POST /api/v4/projects/{id}/repository/tags with tag_name, ref and message (lib/api/tags.rb:127-129), after GET /api/v4/projects/{id} for the default branch where the target is empty, ref being required; a name the project carries answers 400; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 to 2 requests
//	Gitea    POST /api/v1/repos/{owner}/{repo}/tags with tag_name, message and target, which the instance resolves, the default branch where empty; a name the repository carries answers 409; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/tags with tag_name, message and target, which the instance resolves, the default branch where empty; a name the repository carries answers 409; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CreateTag  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	CreatedAt  cannot supply  zero: only GitLab's tag record carries the tag's time (lib/api/entities/tag.rb:30)
//	Protected  cannot supply  false: only GitLab's tag record says whether a protection rule covers it
//
// Gitea and Forgejo depart from the normalized contract:
//
//	CreatedAt  cannot supply  zero: only GitLab's tag record carries the tag's time (lib/api/entities/tag.rb:30)
//	Protected  cannot supply  false: only GitLab's tag record says whether a protection rule covers it
func (c *Client) CreateTag(ctx context.Context, repo RepoRef, req NewTag) (Tag, error) {
	v, err := c.d.createTag(ctx, repo, &req)
	return v, c.errOf(err)
}

// DeleteTag deletes repo's tag named name. What becomes of a release of the
// tag is each forge's own, as its block below states.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/git/refs/tags/{tag}, the tag's / kept, which deletes the ref alone; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   DELETE /api/v4/projects/{id}/repository/tags/{tag}, the tag sent as one argument with its / encoded, which deletes the tag's releases with it (app/services/tags/destroy_service.rb:19-21); a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    DELETE /api/v1/repos/{owner}/{repo}/tags/{tag}, the tag's / kept; a tag a release names answers 409, a release's tag being deleted with the release alone (routers/api/v1/repo/tag.go); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  DELETE /api/v1/repos/{owner}/{repo}/tags/{tag}, the tag's / kept; a tag a release names answers 409, a release's tag being deleted with the release alone (routers/api/v1/repo/tag.go); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	DeleteTag  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) DeleteTag(ctx context.Context, repo RepoRef, name string) error {
	return c.errOf(c.d.deleteTag(ctx, repo, name))
}

// NewAsset is the file or link [Client.AddReleaseAsset] adds to a release:
// its bytes in Content or a link in URL, exactly one of the two. An input
// the forge does not take is refused [CodeRequestInvalid] before any
// request, its godoc naming the forges that take it.
type NewAsset struct {
	// Name is its file name, or a link's name; required.
	Name string
	// Content is its bytes, sent as they are. GitLab takes none: its
	// release assets are links.
	Content []byte
	// ContentType is the media type the bytes are sent under, which GitHub
	// records as the asset's; empty sends application/octet-stream.
	ContentType string
	// Label is its label on the release page. Only GitHub takes it.
	Label string
	// URL is the address of bytes another server holds, added as a link.
	// Only GitLab and Forgejo take it.
	URL string
	// DirectPath and LinkType are a link's, as [AssetLink]'s. Only GitLab
	// takes them.
	DirectPath string
	LinkType   AssetLinkType
}

// assetTakes is which [NewAsset] inputs a forge takes beside Name.
type assetTakes struct {
	content, label, link, linkDetail bool
}

// assetContentType is the media type an asset's bytes are sent under where
// [NewAsset.ContentType] names none.
const assetContentType = "application/octet-stream"

// checkNewAsset refuses an asset of tag's release a forge cannot add: no
// name, neither or both of bytes and a link, a media type that does not
// parse, or an input the forge does not take.
func checkNewAsset(tag string, req *NewAsset, takes assetTakes) error {
	if err := checkTagName(tag); err != nil {
		return err
	}
	why := assetShape(req)
	if why == "" {
		why = takes.refuse(req)
	}
	if why != "" {
		return localError(CodeRequestInvalid, why)
	}
	return nil
}

// assetShape is why no forge can add req, empty where one can.
func assetShape(req *NewAsset) string {
	switch {
	case req.Name == "":
		return "the asset has no name"
	case (req.Content == nil) == (req.URL == ""):
		return "an asset is its bytes or a link: set exactly one of Content and URL"
	case req.LinkType < AssetLinkUnknown || req.LinkType > AssetLinkPackage:
		return "the link type is none of other, runbook, image and package"
	case req.ContentType == "":
		return ""
	case req.Content == nil:
		return "a link is sent with no media type"
	}
	if _, _, err := mime.ParseMediaType(req.ContentType); err != nil {
		return "the content type is not a media type"
	}
	return ""
}

// refuse is why a forge taking t cannot add req, empty where it can.
func (t assetTakes) refuse(req *NewAsset) string {
	switch {
	case req.Content != nil && !t.content:
		return "this forge's release assets are links and take no bytes"
	case req.URL != "" && !t.link:
		return "this forge's release assets are files and take no link"
	case req.Label != "" && !t.label:
		return "only GitHub labels a release asset"
	case (req.DirectPath != "" || req.LinkType != AssetLinkUnknown) && !t.linkDetail:
		return "only GitLab's release links take a direct path or a link type"
	}
	return ""
}

// checkAssetDelete refuses an asset delete no route can address: a tag
// outside the ref form or no asset name.
func checkAssetDelete(tag, name string) error {
	if err := checkTagName(tag); err != nil {
		return err
	}
	if name == "" {
		return localError(CodeRequestInvalid, "the asset delete names no asset")
	}
	return nil
}

// sentContentType is the media type req's bytes are sent under.
func sentContentType(req *NewAsset) string {
	if req.ContentType == "" {
		return assetContentType
	}
	return req.ContentType
}

// assetNamed is the index in names of the one asset named name, a release's
// asset names in its order: none answers [KindNotFound] and several, which
// a name cannot tell apart, [CodeRequestInvalid], both with nothing deleted.
func assetNamed(ctx context.Context, core *transport.Conn, op string, names []string, name string) (int, error) {
	at, count := -1, 0
	for i, n := range names {
		if n == name {
			at, count = i, count+1
		}
	}
	switch {
	case count == 0:
		return 0, core.Fail(ctx, op, transport.REST(http.MethodGet), nil, "", codes.KindNotFound, "the release carries no asset of that name")
	case count > 1:
		return 0, localError(CodeRequestInvalid, "the release carries several assets of that name, which a name cannot tell apart; nothing was deleted")
	}
	return at, nil
}

// AddReleaseAsset adds a file or a link to repo's release of tag and
// answers the asset as the forge recorded it. A tag with no release answers
// [KindNotFound], and a name the release already carries answers the
// forge's refusal on GitHub and GitLab.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases/tags/{tag} for the release's id, its upload_url and its assets; where the repository moved, the redirect that read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; where that read answers 404, as it does for a draft, GET /repos/{owner}/{repo}/releases at 25 a page up to the list page budget for the one release of the tag, refused list_incomplete where the budget ends the list before any release of the tag and request_invalid where two drafts the lookup read carry the tag, nothing written; then POST /repos/{owner}/{repo}/releases/{id}/assets with name and label in the query and the bytes as the body under their media type, sent to the connection's upload root, never to the upload_url the answer names: https://uploads.github.com on github.com, https://uploads.SUBDOMAIN.ghe.com on GHE.com and the instance's /api/uploads on Enterprise Server; an upload_url on another origin refused answer_mismatch with nothing uploaded; on the connection's first REST request, GET /versions first, which decides the API version pin, 2 to 4 requests plus up to one per release list page a draft's lookup reads
//	GitLab   POST /api/v4/projects/{id}/releases/{tag}/assets/links with name, url, direct_asset_path and link_type (lib/api/release/links.rb:58-85), the tag sent as one argument, a release's assets being links: bytes are refused request_invalid before any request; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the release's id and its assets; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; then POST /api/v1/repos/{owner}/{repo}/releases/{id}/assets?name= with the bytes as the body under their media type (routers/api/v1/repo/release_attachment.go), answered 201 with the attachment, 2 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the release's id and its assets; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; then POST /api/v1/repos/{owner}/{repo}/releases/{id}/assets?name= with the bytes as the body under their media type, or a link as a multipart form holding external_url and no attachment part (routers/api/v1/repo/release_attachment.go), answered 201 with the attachment, 2 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	AddReleaseAsset  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	LinkType  cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	External  cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//
// GitLab departs from the normalized contract:
//
//	ContentType  cannot supply  empty: only GitHub's asset record carries content_type
//	Digest       cannot supply  empty: only GitHub's asset record carries digest
//	UpdatedAt    cannot supply  zero: only GitHub's asset record carries updated_at
//	External     cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//	Size         cannot supply  zero: a release link carries no size (lib/api/entities/releases/link.rb)
//	Downloads    cannot supply  CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)
//	CreatedAt    cannot supply  zero: a release link carries no time (lib/api/entities/releases/link.rb)
//
// Gitea departs from the normalized contract:
//
//	ContentType  cannot supply  empty: only GitHub's asset record carries content_type
//	Digest       cannot supply  empty: only GitHub's asset record carries digest
//	UpdatedAt    cannot supply  zero: only GitHub's asset record carries updated_at
//	LinkType     cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
//	External     cannot supply  false: only Forgejo's assets link to bytes another server holds (type external)
//
// Forgejo departs from the normalized contract:
//
//	ContentType  cannot supply  empty: only GitHub's asset record carries content_type
//	Digest       cannot supply  empty: only GitHub's asset record carries digest
//	UpdatedAt    cannot supply  zero: only GitHub's asset record carries updated_at
//	LinkType     cannot supply  AssetLinkUnknown: only GitLab's release assets are typed links
func (c *Client) AddReleaseAsset(ctx context.Context, repo RepoRef, tag string, req NewAsset) (Asset, error) {
	v, err := c.d.addReleaseAsset(ctx, repo, tag, &req)
	return v, c.errOf(err)
}

// DeleteReleaseAsset deletes the asset named name from repo's release of
// tag. A tag with no release, or a release with no asset of the name,
// answers [KindNotFound]; a release carrying several of the name is refused
// [CodeRequestInvalid] with nothing deleted.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/releases/tags/{tag} for the release's id, its upload_url and its assets; where the repository moved, the redirect that read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; where that read answers 404, as it does for a draft, GET /repos/{owner}/{repo}/releases at 25 a page up to the list page budget for the one release of the tag, refused list_incomplete where the budget ends the list before any release of the tag and request_invalid where two drafts the lookup read carry the tag, nothing written; then DELETE /repos/{owner}/{repo}/releases/assets/{id} for the asset of the name; an asset name the release lacks answers not found, and one it carries twice is refused request_invalid, with nothing deleted; on the connection's first REST request, GET /versions first, which decides the API version pin, 2 to 4 requests plus up to one per release list page a draft's lookup reads
//	GitLab   GET /api/v4/projects/{id}/releases/{tag} for its links' ids, then DELETE /api/v4/projects/{id}/releases/{tag}/assets/links/{link_id} for the link of the name (lib/api/release/links.rb:150-174); an asset name the release lacks answers not found, and one it carries twice is refused request_invalid, with nothing deleted; where the project moved, the read's 301, followed, then GET /api/v4/projects/{id} once, refused repo_ref_stale with its new home and nothing written, 2 to 3 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the release's id and its assets; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; then DELETE /api/v1/repos/{owner}/{repo}/releases/{id}/assets/{attachment_id} for the attachment of the name, answered 204; an asset name the release lacks answers not found, and one it carries twice is refused request_invalid, with nothing deleted, 2 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the release's id and its assets; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; then DELETE /api/v1/repos/{owner}/{repo}/releases/{id}/assets/{attachment_id} for the attachment of the name, answered 204; an asset name the release lacks answers not found, and one it carries twice is refused request_invalid, with nothing deleted, 2 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	DeleteReleaseAsset  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) DeleteReleaseAsset(ctx context.Context, repo RepoRef, tag, name string) error {
	return c.errOf(c.d.deleteReleaseAsset(ctx, repo, tag, name))
}
