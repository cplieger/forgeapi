package forgeapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Expected values are each forge's routes at its pin: GitHub's release,
// release-asset, tag and git-ref schemas and create-release body at API
// version 2026-03-10; GitLab v19.6.3-ee lib/api/releases.rb (:86-113 list
// order, :262-302 create inputs, :449-451 latest), tags.rb (search ^) and
// app/models/release.rb:141-147; Gitea v1.27.3 and Forgejo v17.0.3
// modules/structs/release.go and services/convert/release.go; and the
// decoder's 100,000-element bound, every array element and object member
// at every depth (cplieger/go/core/jsonx Limits.MaxElements).

const githubReleases = "GET /api/v3/repos/example/example/releases"

// githubReleaseJSON is one release record of the release schema carrying
// assets copies of asset.
func githubReleaseJSON(tag string, assets int, asset string) string {
	list := make([]string, assets)
	for i := range list {
		list[i] = asset
	}
	return `{"tag_name":"` + tag + `","name":"r","created_at":"2026-01-01T00:00:00Z","published_at":null,"draft":true,"assets":[` + strings.Join(list, ",") + `]}`
}

// githubAssetJSON is a release asset as the release-asset schema shapes it,
// its uploader a simple-user, as a busy release list carries it.
const githubAssetJSON = `{"url":"https://forge.example/api/v3/repos/example/example/releases/assets/1","browser_download_url":"https://forge.example/example/example/releases/download/v1/a.tar.gz","id":1,"node_id":"RA_1","name":"a.tar.gz","label":"","state":"uploaded","content_type":"application/gzip","size":1024,"digest":"sha256:0","download_count":5,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","uploader":{"login":"example-user","id":1,"node_id":"U_1","avatar_url":"https://forge.example/a","gravatar_id":"","url":"https://forge.example/api/v3/users/example-user","html_url":"https://forge.example/example-user","followers_url":"f","following_url":"f","gists_url":"g","starred_url":"s","subscriptions_url":"s","organizations_url":"o","repos_url":"r","events_url":"e","received_events_url":"r","type":"User","site_admin":false}}`

// elements counts a JSON value's elements as the decoder's bound does:
// every array element and object member at every depth.
func elements(t *testing.T, body string) int {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("Setup: the page is not JSON: %v", err)
	}
	var count func(any) int
	count = func(v any) int {
		n := 0
		switch x := v.(type) {
		case map[string]any:
			for _, m := range x {
				n += 1 + count(m)
			}
		case []any:
			for _, e := range x {
				n += 1 + count(e)
			}
		}
		return n
	}
	return count(v)
}

// releasePage is a page of rows releases of assets assets each, padded with
// empty assets on its last release to want elements where want is set.
func releasePage(t *testing.T, rows, assets, want int) string {
	t.Helper()
	list := make([]string, rows)
	for i := range list {
		list[i] = githubReleaseJSON("v"+strconv.Itoa(i), assets, githubAssetJSON)
	}
	page := "[" + strings.Join(list, ",") + "]"
	if want == 0 {
		return page
	}
	pad := want - elements(t, page)
	if pad < 0 {
		t.Fatalf("Setup: the page holds %d elements, over the %d wanted", elements(t, page), want)
	}
	page = strings.TrimSuffix(page, "]}]") + strings.Repeat(",{}", pad) + "]}]"
	if got := elements(t, page); got != want {
		t.Fatalf("Setup: the page holds %d elements, want %d", got, want)
	}
	return page
}

func TestGitHubAReleasePageAtTheElementBoundDecodesAndOnePastItIsRefused(t *testing.T) {
	for _, test := range []struct {
		name     string
		elements int
		code     string
	}{
		{name: "at_the_bound", elements: 100_000},
		{name: "past_the_bound", elements: 100_001, code: CodeValidation},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubReleases: releasePage(t, 25, 60, test.elements)})
			page, err := h.client.ListReleases(t.Context(), githubTestRef())
			var fe *Error
			switch {
			case test.code == "" && (err != nil || len(page.Items) != 25):
				t.Errorf("ListReleases of %d elements = (%d rows, %v), want 25 rows", test.elements, len(page.Items), err)
			case test.code != "" && (!githubAsError(err, &fe) || fe.Code != test.code):
				t.Errorf("ListReleases of %d elements = %v, want %s", test.elements, err, test.code)
			}
			sent := 0
			for _, route := range h.instance.arrived() {
				if route == githubReleases {
					sent++
				}
			}
			if sent != 1 {
				t.Errorf("ListReleases sent the release read %d times, want one attempt", sent)
			}
		})
	}
}

func TestGitHubAReleasePageShapedAsABusyListDecodes(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubReleases: releasePage(t, 25, 68, 0)})
	page, err := h.client.ListReleases(t.Context(), githubTestRef(), WithPageBound(100))
	if err != nil || len(page.Items) != 25 || len(page.Items[0].Assets) != 68 {
		t.Fatalf("ListReleases of 25 releases of 68 assets = (%d rows, %v), want every row and asset", len(page.Items), err)
	}
	a := page.Items[0].Assets[0]
	if a.Name != "a.tar.gz" || a.Size != 1024 || a.Downloads != 5 || a.ContentType != "application/gzip" || a.DownloadURL == "" {
		t.Errorf("the first asset = %+v, want the asset record's fields", a)
	}
	if q := h.instance.queries[githubReleases]; q.Get("per_page") != "25" {
		t.Errorf("WithPageBound(100) sent %v, want per_page=25", q)
	}
}

func TestGitHubOneReleaseOfAThousandAssetsDecodesUnderABoundOfOne(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubReleases: "[" + githubReleaseJSON("v1", 1000, githubAssetJSON) + "]"})
	page, err := h.client.ListReleases(t.Context(), githubTestRef(), WithPageBound(1))
	if err != nil || len(page.Items) != 1 || len(page.Items[0].Assets) != 1000 {
		t.Fatalf("ListReleases(WithPageBound(1)) = (%d rows, %v), want one release of 1,000 assets", len(page.Items), err)
	}
	if q := h.instance.queries[githubReleases]; q.Get("per_page") != "1" {
		t.Errorf("WithPageBound(1) sent %v, want per_page=1", q)
	}
	if !page.Items[0].Draft || !page.Items[0].PublishedAt.IsZero() {
		t.Errorf("a draft with published_at null = %+v, want a draft with no publication time", page.Items[0])
	}
}

func TestGitHubCreateReleaseSendsEachInput(t *testing.T) {
	const create = "POST /api/v3/repos/example/example/releases"
	h := githubNewHarness(t, map[string]string{create: githubReleaseJSON("v1", 0, "")})
	_, err := h.client.CreateRelease(t.Context(), githubTestRef(), NewRelease{
		TagName: "v1", Target: "main", Name: "One", Body: "Notes.", Prerelease: true,
		MakeLatest: LatestLegacy, GenerateNotes: true, DiscussionCategory: "Announcements",
	})
	if err != nil {
		t.Fatalf("CreateRelease = %v, want nil", err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[create])
	h.instance.mu.Unlock()
	want := map[string]any{
		"tag_name": "v1", "target_commitish": "main", "name": "One", "body": "Notes.", "draft": false, "prerelease": true,
		"make_latest": "legacy", "generate_release_notes": true, "discussion_category_name": "Announcements",
	}
	for k, v := range want {
		if sent[k] != v {
			t.Errorf("CreateRelease sent %s = %v, want %v", k, sent[k], v)
		}
	}
	if len(sent) != len(want) {
		t.Errorf("CreateRelease sent %v, want the inputs alone", sent)
	}
}

func TestGitLabCreateReleaseSendsItsInputs(t *testing.T) {
	const create = "POST /api/v4/projects/example%2Fexample/releases"
	h := gitlabNewHarness(t, map[string]string{create: `{"tag_name":"v1","created_at":"2026-01-01T00:00:00Z","released_at":"2025-06-01T00:00:00Z"}`})
	got, err := h.client.CreateRelease(t.Context(), gitlabRepoRef("example/example"), NewRelease{
		TagName: "v1", Target: "main", TagMessage: "Tagged.", Milestones: []string{"m1"},
		AssetLinks: []AssetLink{{Name: "bin", URL: "https://forge.example/bin", DirectPath: "/bin", LinkType: AssetLinkPackage}, {Name: "doc", URL: "https://forge.example/doc"}},
		ReleasedAt: time.Date(2025, 6, 1, 2, 0, 0, 0, time.FixedZone("x", 2*3600)),
	})
	if err != nil || got.Kind != ReleaseKindHistorical {
		t.Fatalf("CreateRelease = (%+v, %v), want the historical release it answered", got, err)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[create]
	h.instance.mu.Unlock()
	const want = `{"released_at":"2025-06-01T00:00:00Z","assets":{"links":[{"name":"bin","url":"https://forge.example/bin","direct_asset_path":"/bin","link_type":"package"},{"name":"doc","url":"https://forge.example/doc"}]},"tag_name":"v1","ref":"main","tag_message":"Tagged.","milestones":["m1"]}`
	if body != want {
		t.Errorf("CreateRelease sent %s, want %s", body, want)
	}
}

func TestAReleaseInputItsForgeCannotTakeIsRefusedBeforeAnyRequest(t *testing.T) {
	github := githubNewHarness(t, nil)
	gitlab := gitlabNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	forgejo := giteaNewHarness(t, nil)
	forgejo.named(true)
	clients := map[string]*Client{"github": github.client, "gitlab": gitlab.client, "gitea": gitea.client, "forgejo": forgejo.client}
	refs := map[string]RepoRef{"github": githubTestRef(), "gitlab": gitlabRepoRef("example/example"), "gitea": giteaTestRef(), "forgejo": giteaTestRef()}
	inputs := map[string]NewRelease{
		"tag_message":    {TagMessage: "m"},
		"draft":          {Draft: true},
		"prerelease":     {Prerelease: true},
		"make_latest":    {MakeLatest: LatestYes},
		"generate_notes": {GenerateNotes: true},
		"discussion":     {DiscussionCategory: "c"},
		"milestones":     {Milestones: []string{"m"}},
		"asset_links":    {AssetLinks: []AssetLink{{Name: "n", URL: "https://forge.example/n"}}},
		"released_at":    {ReleasedAt: time.Unix(1, 0)},
		"hide_archives":  {HideArchiveLinks: true},
	}
	refused := map[string][]string{
		"github":  {"tag_message", "milestones", "asset_links", "released_at", "hide_archives"},
		"gitlab":  {"draft", "prerelease", "make_latest", "generate_notes", "discussion", "hide_archives"},
		"gitea":   {"make_latest", "generate_notes", "discussion", "milestones", "asset_links", "released_at", "hide_archives"},
		"forgejo": {"tag_message", "make_latest", "generate_notes", "discussion", "milestones", "asset_links", "released_at"},
	}
	for forge, names := range refused {
		for _, name := range names {
			t.Run(forge+"_"+name, func(t *testing.T) {
				req := inputs[name]
				req.TagName = "v1"
				_, err := clients[forge].CreateRelease(t.Context(), refs[forge], req)
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid {
					t.Errorf("CreateRelease with %s on %s = %v, want %s", name, forge, err, CodeRequestInvalid)
				}
			})
		}
	}
	for name, bad := range map[string]NewRelease{
		"no_tag":            {},
		"tag_with_a_space":  {TagName: "v 1"},
		"mark_past_the_set": {TagName: "v1", MakeLatest: LatestLegacy + 1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := github.client.CreateRelease(t.Context(), githubTestRef(), bad); err == nil {
				t.Errorf("CreateRelease(%+v) = nil, want a refusal", bad)
			}
		})
	}
	for _, sent := range [][]string{github.instance.arrived(), gitlab.instance.arrived(), gitea.instance.arrived(), forgejo.instance.arrived()} {
		if len(sent) != 0 {
			t.Errorf("a refused creation sent %v, want nothing", sent)
		}
	}
}

func TestGitLabReleaseKindFollowsItsModel(t *testing.T) {
	const byTag = "GET /api/v4/projects/example%2Fexample/releases/v1"
	for _, test := range []struct {
		name, body string
		want       ReleaseKind
	}{
		{"released_at_creation", `{"created_at":"2026-01-01T00:00:00.900Z","released_at":"2026-01-01T00:00:00.100Z","upcoming_release":false}`, ReleaseKindCurrent},
		{"released_later", `{"created_at":"2026-01-01T00:00:00Z","released_at":"2026-01-05T00:00:00Z","upcoming_release":false}`, ReleaseKindCurrent},
		{"released_before_creation", `{"created_at":"2026-01-01T00:00:00Z","released_at":"2025-12-31T23:59:59Z","upcoming_release":false}`, ReleaseKindHistorical},
		{"upcoming", `{"created_at":"2026-01-01T00:00:00Z","released_at":"2099-01-01T00:00:00Z","upcoming_release":true}`, ReleaseKindUpcoming},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{byTag: test.body})
			got, err := h.client.ReleaseByTag(t.Context(), gitlabRepoRef("example/example"), "v1")
			if err != nil || got.Kind != test.want {
				t.Errorf("ReleaseByTag = (%v, %v), want %v", got.Kind, err, test.want)
			}
		})
	}
}

func TestGitLabLatestReleaseReadsTheNewestByReleaseTime(t *testing.T) {
	const list = "GET /api/v4/projects/example%2Fexample/releases"
	h := gitlabNewHarness(t, map[string]string{list: `[{"tag_name":"v2","created_at":"2026-01-01T00:00:00Z","released_at":"2026-01-01T00:00:00Z"}]`})
	got, err := h.client.LatestRelease(t.Context(), gitlabRepoRef("example/example"))
	if err != nil || got.TagName != "v2" {
		t.Fatalf("LatestRelease = (%+v, %v), want the first row", got, err)
	}
	q := h.instance.queries[list]
	if q.Get("order_by") != "released_at" || q.Get("sort") != "desc" || q.Get("per_page") != "1" {
		t.Errorf("LatestRelease sent %v, want order_by=released_at, sort=desc and per_page=1", q)
	}
	empty := gitlabNewHarness(t, map[string]string{list: `[]`})
	_, err = empty.client.LatestRelease(t.Context(), gitlabRepoRef("example/example"))
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != KindNotFound {
		t.Errorf("LatestRelease of a project with none = %v, want KindNotFound", err)
	}
}

// GitLab's offset writer names the page after an empty one where more rows
// follow (lib/gitlab/pagination/offset_header_builder.rb), so an empty first
// page of releases is a project with none only where it states the list
// ends.
func TestGitLabLatestReleaseReadsAnEmptyPageAsNoneOnlyAtItsEnd(t *testing.T) {
	const list = "GET /api/v4/projects/example%2Fexample/releases"
	for name, next := range map[string]string{"names_the_next_page": "2", "names_no_number": "two"} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{list: `[]`})
			h.instance.answerHeader("X-Next-Page", next)
			_, err := h.client.LatestRelease(t.Context(), gitlabRepoRef("example/example"))
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch {
				t.Errorf("LatestRelease of an empty page whose X-Next-Page is %q = %v, want %s", next, err, CodeAnswerMismatch)
			}
		})
	}
}

func TestAReleaseTagWithASlashIsSentAsOneArgument(t *testing.T) {
	gitlab := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/releases/release%2Fv1": `{"tag_name":"release/v1"}`})
	if got, err := gitlab.client.ReleaseByTag(t.Context(), gitlabRepoRef("example/example"), "release/v1"); err != nil || got.TagName != "release/v1" {
		t.Errorf("GitLab ReleaseByTag = (%+v, %v), want the release of release/v1", got, err)
	}
	gitea := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/releases/tags/release%2Fv1": `{"tag_name":"release/v1"}`})
	if got, err := gitea.client.ReleaseByTag(t.Context(), giteaTestRef(), "release/v1"); err != nil || got.TagName != "release/v1" {
		t.Errorf("Gitea ReleaseByTag = (%+v, %v), want the release of release/v1", got, err)
	}
	github := githubNewHarness(t, nil)
	if _, err := github.client.ReleaseByTag(t.Context(), githubTestRef(), "v 1"); err == nil || len(github.instance.arrived()) != 0 {
		t.Errorf("ReleaseByTag of a tag outside the ref form = %v, sent %v, want a refusal with nothing sent", err, github.instance.arrived())
	}
}

func TestGiteaADraftReadsNoPublicationTime(t *testing.T) {
	const byTag = "GET /api/v1/repos/example/example/releases/tags/v1"
	h := giteaNewHarness(t, map[string]string{byTag: `{"tag_name":"v1","draft":true,"created_at":"2026-01-01T00:00:00Z","published_at":"2026-01-01T00:00:00Z"}`})
	got, err := h.client.ReleaseByTag(t.Context(), giteaTestRef(), "v1")
	if err != nil || !got.Draft || !got.PublishedAt.IsZero() || got.CreatedAt.IsZero() || got.Kind != ReleaseKindUnknown {
		t.Errorf("ReleaseByTag of a draft = (%+v, %v), want its creation time, no publication time and no kind, which GitLab alone dates", got, err)
	}
}

func TestGitHubATagPrefixReadsTheMatchingRefs(t *testing.T) {
	const refs = "GET /api/v3/repos/example/example/git/matching-refs/tags/release"
	h := githubNewHarness(t, map[string]string{refs: `[
		{"ref":"refs/tags/release/v1","object":{"type":"commit","sha":"1111111111111111111111111111111111111111"}},
		{"ref":"refs/tags/release/v2","object":{"type":"tag","sha":"2222222222222222222222222222222222222222"}},
		{"ref":"refs/tags/releases-1","object":{"type":"commit","sha":"3333333333333333333333333333333333333333"}}]`})
	page, err := h.client.ListTags(t.Context(), githubTestRef(), WithTagPrefix("release/"), WithPageBound(1))
	if err != nil {
		t.Fatalf("ListTags(WithTagPrefix) = %v, want nil", err)
	}
	want := []Tag{{Name: "release/v1", Commit: "1111111111111111111111111111111111111111"}, {Name: "release/v2"}}
	if !slices.Equal(page.Items, want) || page.Next != "" {
		t.Errorf("ListTags(WithTagPrefix(release/)) = %+v next %q, want %+v in one page: the annotated tag names no commit, and releases-1 lacks the prefix", page.Items, page.Next, want)
	}
	if sent := h.instance.arrived(); !slices.Contains(sent, refs) {
		t.Errorf("ListTags(WithTagPrefix) sent %v, want %s", sent, refs)
	}
	nested := githubNewHarness(t, map[string]string{"GET /api/v3/repos/example/example/git/matching-refs/tags/release/v1": `[]`})
	if _, err := nested.client.ListTags(t.Context(), githubTestRef(), WithTagPrefix("release/v1")); err != nil {
		t.Errorf("ListTags(WithTagPrefix(release/v1)) = %v, want the prefix's components sent as path segments", err)
	}
}

func TestGitLabATagPrefixSearchesFromTheStart(t *testing.T) {
	const tags = "GET /api/v4/projects/example%2Fexample/repository/tags"
	h := gitlabNewHarness(t, map[string]string{tags: `[{"name":"v1.0","commit":{"id":"a"}},{"name":"xv1","commit":{"id":"b"}}]`})
	page, err := h.client.ListTags(t.Context(), gitlabRepoRef("example/example"), WithTagPrefix("v1"))
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "v1.0" {
		t.Fatalf("ListTags(WithTagPrefix(v1)) = (%+v, %v), want v1.0 alone", page.Items, err)
	}
	if q := h.instance.queries[tags]; q.Get("search") != "^v1" {
		t.Errorf("ListTags(WithTagPrefix(v1)) sent %v, want search=^v1", q)
	}
}

func TestGiteaATagPrefixHoldsTheAnswerToIt(t *testing.T) {
	const tags = "GET /api/v1/repos/example/example/tags"
	h := giteaNewHarness(t, map[string]string{tags: `[{"name":"v1.0","commit":{"sha":"a"}},{"name":"w1","commit":{"sha":"b"}}]`})
	h.instance.headers.Set("X-Total-Count", "2")
	page, err := h.client.ListTags(t.Context(), giteaTestRef(), WithTagPrefix("v"))
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "v1.0" || page.Total != nil {
		t.Fatalf("ListTags(WithTagPrefix(v)) = (%+v, %v), want v1.0 alone and no total", page, err)
	}
	all, err := h.client.ListTags(t.Context(), giteaTestRef())
	if err != nil || len(all.Items) != 2 || all.Total == nil || *all.Total != 2 {
		t.Errorf("ListTags = (%+v, %v), want both tags and the stated total", all, err)
	}
}

func TestATagPrefixIsTakenByTheTagListAlone(t *testing.T) {
	h := githubNewHarness(t, nil)
	ctx, ref := t.Context(), githubTestRef()
	for name, call := range map[string]func() error{
		"list_releases": func() error { _, err := h.client.ListReleases(ctx, ref, WithTagPrefix("v")); return err },
		"list_issues":   func() error { _, err := h.client.ListIssues(ctx, ref, WithTagPrefix("v")); return err },
		"list_labels":   func() error { _, err := h.client.ListLabels(ctx, ref, WithTagPrefix("v")); return err },
		"list_runs":     func() error { _, err := h.client.ListRuns(ctx, ref, WithTagPrefix("v")); return err },
		"list_repos":    func() error { _, err := h.client.ListRepos(ctx, WithTagPrefix("v")); return err },
		"list_my":       func() error { _, err := h.client.ListMyIssues(ctx, WithTagPrefix("v")); return err },
		"tags_by_state": func() error { _, err := h.client.ListTags(ctx, ref, WithState(ListStateOpen)); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if fe, ok := errors.AsType[*Error](call()); !ok || fe.Code != CodeRequestInvalid {
				t.Errorf("%s = %v, want %s", name, fe, CodeRequestInvalid)
			}
		})
	}
	for _, prefix := range []string{"v 1", "a//b", "/"} {
		if _, err := h.client.ListTags(ctx, ref, WithTagPrefix(prefix)); err == nil {
			t.Errorf("ListTags(WithTagPrefix(%q)) = nil, want a refusal", prefix)
		}
	}
	if sent := h.instance.arrived(); len(sent) != 0 {
		t.Errorf("a refused list sent %v, want nothing", sent)
	}
}

func TestAContinuationNamesItsTagPrefix(t *testing.T) {
	const tags = "GET /api/v1/repos/example/example/tags"
	rows := make([]string, giteaTestMaxItems)
	for i := range rows {
		rows[i] = `{"name":"v` + strconv.Itoa(i) + `"}`
	}
	h := giteaNewHarness(t, map[string]string{tags: "[" + strings.Join(rows, ",") + "]"})
	page, err := h.client.ListTags(t.Context(), giteaTestRef(), WithTagPrefix("v"))
	if err != nil || page.Next == "" {
		t.Fatalf("ListTags(WithTagPrefix(v)) of a full page = (%q, %v), want a continuation", page.Next, err)
	}
	_, err = h.client.ListTags(t.Context(), giteaTestRef(), WithTagPrefix("w"), WithAfter(page.Next))
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCursorInvalid {
		t.Errorf("a continuation resumed under another prefix = %v, want %s", err, CodeCursorInvalid)
	}
	if _, err := h.client.ListTags(t.Context(), giteaTestRef(), WithTagPrefix("v"), WithAfter(page.Next)); err != nil {
		t.Errorf("a continuation resumed under its own prefix = %v, want nil", err)
	}
}

func TestGitHubEditReleaseWritesTheReleaseItsTagNames(t *testing.T) {
	const (
		byTag = "GET /api/v3/repos/example/example/releases/tags/release%2F1"
		edit  = "PATCH /api/v3/repos/example/example/releases/41"
	)
	h := githubNewHarness(t, map[string]string{byTag: `{"id":41,"tag_name":"release/1"}`, edit: `{"id":41,"tag_name":"release/1","name":"One"}`})
	got, err := h.client.EditRelease(t.Context(), githubTestRef(), "release/1", ReleaseEdit{Name: new("One"), Draft: new(false), MakeLatest: LatestNo})
	if err != nil || got.Name != "One" {
		t.Fatalf("EditRelease = (%+v, %v), want the edited release", got, err)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[edit]
	h.instance.mu.Unlock()
	if body != `{"name":"One","draft":false,"make_latest":"false"}` {
		t.Errorf("EditRelease sent %s, want the fields it sets alone", body)
	}
	del := githubNewHarness(t, map[string]string{byTag: `{"id":41}`, "DELETE /api/v3/repos/example/example/releases/41": ``})
	del.instance.status("DELETE /api/v3/repos/example/example/releases/41", 204)
	if err := del.client.DeleteRelease(t.Context(), githubTestRef(), "release/1"); err != nil {
		t.Errorf("DeleteRelease = %v, want nil", err)
	}
	if sent := del.instance.arrived(); !slices.Contains(sent, "DELETE /api/v3/repos/example/example/releases/41") {
		t.Errorf("DeleteRelease sent %v, want the release its tag reads deleted by id", sent)
	}
}

func TestGitLabEditReleaseSendsItsFields(t *testing.T) {
	const edit = "PUT /api/v4/projects/example%2Fexample/releases/v1"
	h := gitlabNewHarness(t, map[string]string{edit: `{"tag_name":"v1","created_at":"2026-01-01T00:00:00Z","released_at":"2026-01-01T00:00:00Z"}`})
	at := time.Date(2026, 2, 1, 1, 0, 0, 0, time.FixedZone("x", 3600))
	if _, err := h.client.EditRelease(t.Context(), gitlabRepoRef("example/example"), "v1", ReleaseEdit{Body: new("Notes."), ReleasedAt: &at, Milestones: &[]string{}}); err != nil {
		t.Fatalf("EditRelease = %v, want nil", err)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[edit]
	h.instance.mu.Unlock()
	if body != `{"description":"Notes.","released_at":"2026-02-01T00:00:00Z","milestones":[]}` {
		t.Errorf("EditRelease sent %s, want description, the UTC release time and the emptied milestones", body)
	}
}

func TestGiteaEditReleaseWritesTheReleaseItsTagNames(t *testing.T) {
	const (
		byTag = "GET /api/v1/repos/example/example/releases/tags/v1"
		edit  = "PATCH /api/v1/repos/example/example/releases/41"
	)
	h := giteaNewHarness(t, map[string]string{byTag: `{"id":41,"tag_name":"v1"}`, edit: `{"id":41,"tag_name":"v2","hide_archive_links":true}`})
	h.named(true)
	got, err := h.client.EditRelease(t.Context(), giteaTestRef(), "v1", ReleaseEdit{TagName: new("v2"), HideArchiveLinks: new(true)})
	if err != nil || got.TagName != "v2" || !got.HideArchiveLinks {
		t.Fatalf("EditRelease on Forgejo = (%+v, %v), want the moved release with its archive links hidden", got, err)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[edit]
	h.instance.mu.Unlock()
	if body != `{"tag_name":"v2","hide_archive_links":true}` {
		t.Errorf("EditRelease sent %s, want tag_name and hide_archive_links alone", body)
	}
}

func TestAReleaseEditItsForgeCannotSendIsRefusedBeforeAnyRequest(t *testing.T) {
	github := githubNewHarness(t, nil)
	gitlab := gitlabNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	for name, call := range map[string]func() error{
		"nothing": func() error {
			_, err := github.client.EditRelease(t.Context(), githubTestRef(), "v1", ReleaseEdit{})
			return err
		},
		"gitlab_tag_name": func() error {
			_, err := gitlab.client.EditRelease(t.Context(), gitlabRepoRef("example/example"), "v1", ReleaseEdit{TagName: new("v2")})
			return err
		},
		"gitlab_draft": func() error {
			_, err := gitlab.client.EditRelease(t.Context(), gitlabRepoRef("example/example"), "v1", ReleaseEdit{Draft: new(true)})
			return err
		},
		"github_milestones": func() error {
			_, err := github.client.EditRelease(t.Context(), githubTestRef(), "v1", ReleaseEdit{Milestones: &[]string{"m"}})
			return err
		},
		"gitea_latest": func() error {
			_, err := gitea.client.EditRelease(t.Context(), giteaTestRef(), "v1", ReleaseEdit{MakeLatest: LatestYes})
			return err
		},
		"gitea_hide_archives": func() error {
			_, err := gitea.client.EditRelease(t.Context(), giteaTestRef(), "v1", ReleaseEdit{HideArchiveLinks: new(true)})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if fe, ok := errors.AsType[*Error](call()); !ok || fe.Code != CodeRequestInvalid {
				t.Errorf("%s = %v, want %s", name, fe, CodeRequestInvalid)
			}
		})
	}
	for _, sent := range [][]string{github.instance.arrived(), gitlab.instance.arrived(), gitea.instance.arrived()} {
		if len(sent) != 0 {
			t.Errorf("a refused edit sent %v, want nothing", sent)
		}
	}
}

func TestDeleteReleaseAddressesTheReleaseByItsTag(t *testing.T) {
	gitlab := gitlabNewHarness(t, map[string]string{"DELETE /api/v4/projects/example%2Fexample/releases/release%2F1": `{"tag_name":"release/1"}`})
	gitea := giteaNewHarness(t, map[string]string{"DELETE /api/v1/repos/example/example/releases/tags/release%2F1": ``})
	for name, err := range map[string]error{
		"gitlab": gitlab.client.DeleteRelease(t.Context(), gitlabRepoRef("example/example"), "release/1"),
		"gitea":  gitea.client.DeleteRelease(t.Context(), giteaTestRef(), "release/1"),
	} {
		if err != nil {
			t.Errorf("DeleteRelease on %s = %v, want nil", name, err)
		}
	}
	if sent := append(gitlab.instance.arrived(), gitea.instance.arrived()...); len(sent) != 2 {
		t.Errorf("DeleteRelease sent %v, want one delete on each forge", sent)
	}
}

func TestAReleaseReadAnsweringNoIDWritesNothing(t *testing.T) {
	github := githubNewHarness(t, map[string]string{"GET /api/v3/repos/example/example/releases/tags/v1": `{"tag_name":"v1"}`})
	gitea := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/releases/tags/v1": `{"tag_name":"v1"}`})
	for name, err := range map[string]error{
		"github_edit": func() error {
			_, err := github.client.EditRelease(t.Context(), githubTestRef(), "v1", ReleaseEdit{Name: new("n")})
			return err
		}(),
		"github_delete": github.client.DeleteRelease(t.Context(), githubTestRef(), "v1"),
		"gitea_edit": func() error {
			_, err := gitea.client.EditRelease(t.Context(), giteaTestRef(), "v1", ReleaseEdit{Name: new("n")})
			return err
		}(),
	} {
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeValidation {
			t.Errorf("%s of a release answered with no id = %v, want %s", name, err, CodeValidation)
		}
	}
	for _, sent := range append(github.instance.arrived(), gitea.instance.arrived()...) {
		if !strings.HasPrefix(sent, "GET ") {
			t.Errorf("a release write whose read answered no id sent %s, want no write", sent)
		}
	}
}

// A release read by tag that meets a move is the stale refusal whatever the
// new home answers and whether or not its home lookup answers: the draft
// list is read only for a plain 404, never after a move, and nothing is
// deleted.
func TestGitHubDeleteReleaseOnAMovedRepositoryRefusesWithoutTheDraftList(t *testing.T) {
	const (
		old  = "GET /api/v3/repos/example/example/releases/tags/v1"
		next = "GET /api/v3/repositories/77/releases/tags/v1"
		home = "GET /api/v3/repositories/77"
	)
	for _, test := range []struct {
		name, release string
		releaseStatus int
		homeStatus    int
		renamed       bool
	}{
		{name: "a 404 at the new home", releaseStatus: http.StatusNotFound, release: `{"message":"Not Found"}`, homeStatus: http.StatusOK, renamed: true},
		{name: "the release at the new home", releaseStatus: http.StatusOK, release: `{"id":41,"tag_name":"v1"}`, homeStatus: http.StatusOK, renamed: true},
		{name: "a home lookup that fails", releaseStatus: http.StatusNotFound, release: `{"message":"Not Found"}`, homeStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.EscapedPath() {
				case old:
					http.Redirect(w, r, "/api/v3/repositories/77/releases/tags/v1", http.StatusMovedPermanently)
				case next:
					w.WriteHeader(test.releaseStatus)
					githubWrite(t, w, test.release)
				case home:
					w.WriteHeader(test.homeStatus)
					githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
				default:
					w.WriteHeader(http.StatusInternalServerError)
				}
			})
			err := h.client.DeleteRelease(t.Context(), githubTestRef(), "v1")
			if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{old, next, home}) {
				t.Errorf("DeleteRelease sent %v, want the read, its hop and the home lookup alone", sent)
			}
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != 77 {
				t.Fatalf("DeleteRelease on a moved repository = %v, want %s naming forge id 77", err, CodeRepoRefStale)
			}
			switch to := fe.Moved.To; {
			case test.renamed && (to == nil || to.Ref.Selector != "example/renamed" || to.Ref.Family != FamilyGitHub):
				t.Errorf("DeleteRelease's move names %+v, want the new home example/renamed", to)
			case !test.renamed && to != nil:
				t.Errorf("DeleteRelease's move names %+v after its home lookup failed, want none", to)
			}
		})
	}
}
