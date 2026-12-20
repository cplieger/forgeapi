package forgeapi

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// githubAssetRecord is a release-asset record as GitHub's upload answers it
// (the release-asset schema of the 2026-03-10 REST description).
const githubAssetRecord = `{"id":52,"name":"app.zip","label":"App","content_type":"application/zip","state":"uploaded","size":7,"download_count":0,` +
	`"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","browser_download_url":"https://forge.example/o/r/releases/download/v1/app.zip"}`

// The upload of "Upload a release asset", under the mount as the connection's
// base escapes it: name and label in the query, the raw bytes as the body under
// the Content-Type the asset is recorded with
// (https://docs.github.com/en/rest/releases/assets?apiVersion=2026-03-10#upload-a-release-asset).
func TestGitHubAddReleaseAssetSendsTheBytesToTheUploadRoot(t *testing.T) {
	for _, test := range []struct{ name, mount string }{
		{name: "the_root"},
		{name: "an_escaped_mount", mount: "/team%3Ablue"},
	} {
		t.Run(test.name, func(t *testing.T) {
			byTag := "GET " + test.mount + "/api/v3/repos/example/example/releases/tags/v1"
			upload := "POST " + test.mount + "/api/uploads/repos/example/example/releases/41/assets"
			in := githubNewServedInstance(t, nil)
			in.mount = test.mount
			in.mu.Lock()
			in.routes[byTag] = `{"id":41,"tag_name":"v1","upload_url":"` + in.server.URL + test.mount + `/api/uploads/repos/example/example/releases/41/assets{?name,label}"}`
			in.routes[upload] = githubAssetRecord
			in.mu.Unlock()
			h := githubNewHarnessOver(t, in)
			got, err := h.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Name: "app.zip", Content: []byte("\x00zip\x01{}"), ContentType: "application/zip", Label: "App"})
			if err != nil {
				t.Fatalf("AddReleaseAsset = %v, want nil", err)
			}
			if got.Name != "app.zip" || got.ContentType != "application/zip" || got.Size != 7 || got.Downloads != 0 || got.UpdatedAt.IsZero() {
				t.Errorf("AddReleaseAsset = %+v, want the uploaded asset", got)
			}
			in.mu.Lock()
			defer in.mu.Unlock()
			if body, kind := in.bodies[upload], in.types[upload]; body != "\x00zip\x01{}" || kind != "application/zip" {
				t.Errorf("the upload sent %q under %q, want the bytes as they are under application/zip", body, kind)
			}
			if q := in.queries[upload]; q.Get("name") != "app.zip" || q.Get("label") != "App" || len(q) != 2 {
				t.Errorf("the upload's query = %v, want name and label alone", q)
			}
			if at := slices.Index(in.requests, upload); at < 0 || in.tokens[at] == "" {
				t.Errorf("the upload arrived as %v carrying %v, want it sent with the credential", in.requests, in.tokens)
			}
		})
	}
}

func TestGitHubAnUploadAddressOnAnotherOriginIsRefusedWithNothingUploaded(t *testing.T) {
	const byTag = "GET /api/v3/repos/example/example/releases/tags/v1"
	for name, address := range map[string]string{
		"another_host": "https://uploads.forge.example/repos/example/example/releases/41/assets{?name,label}",
		"another_port": "http://127.0.0.1:1/api/uploads/repos/example/example/releases/41/assets",
		"none":         "",
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{byTag: `{"id":41,"tag_name":"v1","upload_url":"` + address + `"}`})
			_, err := h.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Name: "app.zip", Content: []byte("b")})
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch {
				t.Errorf("AddReleaseAsset under upload_url %q = %v, want %s", address, err, CodeAnswerMismatch)
			}
			for _, sent := range h.instance.arrived() {
				if !strings.HasPrefix(sent, "GET ") {
					t.Errorf("a refused upload sent %s, want no write", sent)
				}
			}
		})
	}
}

// The link creation of lib/api/release/links.rb:58-69 at v19.6.3-ee: name,
// url, direct_asset_path and link_type, answered with the Link entity
// (lib/api/entities/releases/link.rb:7-21).
func TestGitLabAddReleaseAssetCreatesALink(t *testing.T) {
	const add = "POST /api/v4/projects/example%2Fexample/releases/release%2F1/assets/links"
	h := gitlabNewHarness(t, map[string]string{add: `{"id":52,"name":"app","url":"https://cdn.example/app","direct_asset_url":"https://forge.example/-/releases/release%2F1/downloads/bin/app","link_type":"package"}`})
	got, err := h.client.AddReleaseAsset(t.Context(), gitlabRepoRef("example/example"), "release/1",
		NewAsset{Name: "app", URL: "https://cdn.example/app", DirectPath: "/bin/app", LinkType: AssetLinkPackage})
	if err != nil {
		t.Fatalf("AddReleaseAsset = %v, want nil", err)
	}
	if got.Name != "app" || got.DownloadURL != "https://cdn.example/app" || got.LinkType != AssetLinkPackage || got.Downloads != CountUnknown {
		t.Errorf("AddReleaseAsset = %+v, want the link as created", got)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[add]
	h.instance.mu.Unlock()
	if body != `{"name":"app","url":"https://cdn.example/app","direct_asset_path":"/bin/app","link_type":"package"}` {
		t.Errorf("AddReleaseAsset sent %s, want name, url, direct_asset_path and link_type", body)
	}
}

// Gitea's attachment upload reads a body that is not multipart as the bytes
// and its name from the query (routers/api/v1/repo/release_attachment.go:
// 223-240 at v1.27.3); Forgejo takes a link as a multipart form's
// external_url with no attachment part (:218-233, :272-304 at v17.0.3).
func TestGiteaAddReleaseAssetUploadsTheBytesOrForgejosLink(t *testing.T) {
	const (
		byTag  = "GET /api/v1/repos/example/example/releases/tags/v1"
		upload = "POST /api/v1/repos/example/example/releases/41/assets"
	)
	routes := map[string]string{byTag: `{"id":41,"tag_name":"v1"}`, upload: `{"id":52,"name":"app.zip","size":7,"download_count":0,"browser_download_url":"https://forge.example/attachments/u"}`}
	gitea := giteaNewHarness(t, routes)
	got, err := gitea.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "app.zip", Content: []byte("\x00zip\x01{}")})
	if err != nil || got.Size != 7 || got.Name != "app.zip" {
		t.Fatalf("AddReleaseAsset on Gitea = (%+v, %v), want the uploaded attachment", got, err)
	}
	gitea.instance.mu.Lock()
	body, kind, name := gitea.instance.bodies[upload], gitea.instance.types[upload], gitea.instance.queries[upload].Get("name")
	gitea.instance.mu.Unlock()
	if body != "\x00zip\x01{}" || kind != "application/octet-stream" || name != "app.zip" {
		t.Errorf("the upload sent %q under %q named %q, want the bytes under application/octet-stream named app.zip", body, kind, name)
	}

	routes[upload] = `{"id":53,"name":"app","type":"external","browser_download_url":"https://forge.example/attachments/v"}`
	forgejo := giteaNewHarness(t, routes)
	forgejo.named(true)
	got, err = forgejo.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "app", URL: "https://cdn.example/app"})
	if err != nil || !got.External {
		t.Fatalf("AddReleaseAsset of a link on Forgejo = (%+v, %v), want the external attachment", got, err)
	}
	forgejo.instance.mu.Lock()
	body, kind = forgejo.instance.bodies[upload], forgejo.instance.types[upload]
	forgejo.instance.mu.Unlock()
	media, params, err := mime.ParseMediaType(kind)
	if err != nil || media != "multipart/form-data" {
		t.Fatalf("the link upload's Content-Type = %q (%v), want multipart/form-data", kind, err)
	}
	form := multipart.NewReader(strings.NewReader(body), params["boundary"])
	var parts []string
	for {
		part, err := form.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("reading the link upload's form: %v", err)
		}
		value, _ := io.ReadAll(part)
		parts = append(parts, part.FormName()+"="+string(value))
	}
	if !slices.Equal(parts, []string{"external_url=https://cdn.example/app"}) {
		t.Errorf("the link upload's form = %v, want external_url alone", parts)
	}
}

func TestAnAssetItsForgeCannotTakeIsRefusedBeforeAnyRequest(t *testing.T) {
	github := githubNewHarness(t, nil)
	gitlab := gitlabNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	forgejo := giteaNewHarness(t, nil)
	forgejo.named(true)
	bytes := []byte("b")
	for name, call := range map[string]func() error{
		"no_name": func() error {
			_, err := github.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Content: bytes})
			return err
		},
		"neither_bytes_nor_link": func() error {
			_, err := github.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Name: "a"})
			return err
		},
		"bytes_and_link": func() error {
			_, err := forgejo.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "a", Content: bytes, URL: "https://cdn.example/a"})
			return err
		},
		"gitlab_bytes": func() error {
			_, err := gitlab.client.AddReleaseAsset(t.Context(), gitlabRepoRef("example/example"), "v1", NewAsset{Name: "a", Content: bytes})
			return err
		},
		"github_link": func() error {
			_, err := github.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Name: "a", URL: "https://cdn.example/a"})
			return err
		},
		"gitea_link": func() error {
			_, err := gitea.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "a", URL: "https://cdn.example/a"})
			return err
		},
		"a_link_with_a_media_type": func() error {
			_, err := forgejo.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "a", URL: "https://cdn.example/a", ContentType: "text/plain"})
			return err
		},
		"gitea_label": func() error {
			_, err := gitea.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "a", Content: bytes, Label: "A"})
			return err
		},
		"forgejo_link_type": func() error {
			_, err := forgejo.client.AddReleaseAsset(t.Context(), giteaTestRef(), "v1", NewAsset{Name: "a", URL: "https://cdn.example/a", LinkType: AssetLinkImage})
			return err
		},
		"github_direct_path": func() error {
			_, err := github.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Name: "a", Content: bytes, DirectPath: "/a"})
			return err
		},
		"a_link_type_outside_the_set": func() error {
			_, err := gitlab.client.AddReleaseAsset(t.Context(), gitlabRepoRef("example/example"), "v1", NewAsset{Name: "a", URL: "https://cdn.example/a", LinkType: AssetLinkPackage + 1})
			return err
		},
		"a_media_type_that_does_not_parse": func() error {
			_, err := github.client.AddReleaseAsset(t.Context(), githubTestRef(), "v1", NewAsset{Name: "a", Content: bytes, ContentType: "text/plain\r\nX-Injected: 1"})
			return err
		},
		"a_delete_naming_no_asset": func() error {
			return gitea.client.DeleteReleaseAsset(t.Context(), giteaTestRef(), "v1", "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			if fe, ok := errors.AsType[*Error](call()); !ok || fe.Code != CodeRequestInvalid {
				t.Errorf("%s = %v, want %s", name, fe, CodeRequestInvalid)
			}
		})
	}
	for _, sent := range [][]string{github.instance.arrived(), gitlab.instance.arrived(), gitea.instance.arrived(), forgejo.instance.arrived()} {
		if len(sent) != 0 {
			t.Errorf("a refused asset sent %v, want nothing", sent)
		}
	}
}

// Each forge deletes an asset by its own id, read from the release its tag
// names: GitHub's DELETE /repos/{owner}/{repo}/releases/assets/{asset_id},
// GitLab's link DELETE (lib/api/release/links.rb:150-174) and the Gitea
// family's DELETE .../releases/{id}/assets/{attachment_id}
// (routers/api/v1/api.go:1403-1408 at v1.27.3, :995-1000 at v17.0.3).
func TestDeleteReleaseAssetDeletesTheAssetOfTheName(t *testing.T) {
	github := githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example/releases/tags/v1":      `{"id":41,"assets":[{"id":51,"name":"a"},{"id":52,"name":"b"}]}`,
		"DELETE /api/v3/repos/example/example/releases/assets/52": ``,
	})
	github.instance.status("DELETE /api/v3/repos/example/example/releases/assets/52", 204)
	gitlab := gitlabNewHarness(t, map[string]string{
		"GET /api/v4/projects/example%2Fexample/releases/v1":                    `{"tag_name":"v1","assets":{"links":[{"id":51,"name":"a"},{"id":52,"name":"b"}]}}`,
		"DELETE /api/v4/projects/example%2Fexample/releases/v1/assets/links/52": `{"id":52,"name":"b"}`,
	})
	gitea := giteaNewHarness(t, map[string]string{
		"GET /api/v1/repos/example/example/releases/tags/v1":         `{"id":41,"assets":[{"id":51,"name":"a"},{"id":52,"name":"b"}]}`,
		"DELETE /api/v1/repos/example/example/releases/41/assets/52": ``,
	})
	for name, err := range map[string]error{
		"github": github.client.DeleteReleaseAsset(t.Context(), githubTestRef(), "v1", "b"),
		"gitlab": gitlab.client.DeleteReleaseAsset(t.Context(), gitlabRepoRef("example/example"), "v1", "b"),
		"gitea":  gitea.client.DeleteReleaseAsset(t.Context(), giteaTestRef(), "v1", "b"),
	} {
		if err != nil {
			t.Errorf("DeleteReleaseAsset on %s = %v, want nil", name, err)
		}
	}
	for name, sent := range map[string][]string{"github": github.instance.arrived(), "gitlab": gitlab.instance.arrived(), "gitea": gitea.instance.arrived()} {
		if deletes := slices.DeleteFunc(slices.Clone(sent), func(s string) bool { return !strings.HasPrefix(s, "DELETE ") }); len(deletes) != 1 || !strings.HasSuffix(deletes[0], "/52") {
			t.Errorf("DeleteReleaseAsset on %s sent %v, want one delete of asset 52", name, sent)
		}
	}
}

func TestAnAssetNameTheReleaseLacksOrCarriesTwiceDeletesNothing(t *testing.T) {
	for name, test := range map[string]struct {
		assets string
		kind   ErrorKind
		code   string
	}{
		"lacks":        {assets: `[{"id":51,"name":"a"}]`, kind: KindNotFound},
		"carriesTwice": {assets: `[{"id":51,"name":"b"},{"id":52,"name":"b"}]`, code: CodeRequestInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/releases/tags/v1": `{"id":41,"assets":` + test.assets + `}`})
			err := h.client.DeleteReleaseAsset(t.Context(), giteaTestRef(), "v1", "b")
			fe, ok := errors.AsType[*Error](err)
			if !ok || (test.code != "" && fe.Code != test.code) || (test.code == "" && fe.Kind != test.kind) {
				t.Errorf("DeleteReleaseAsset = %v, want kind %v code %q", err, test.kind, test.code)
			}
			for _, sent := range h.instance.arrived() {
				if !strings.HasPrefix(sent, "GET ") {
					t.Errorf("a delete of an asset no name singles out sent %s, want no write", sent)
				}
			}
		})
	}
}

// GitHub reads a published release alone by tag, lists drafts to a token
// that can push, and lets drafts share a tag
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10#get-a-release-by-tag-name,
// #list-releases), so a write the by-tag read answers 404 finds the
// release of the tag on the list, and writes nothing where none or two
// carry it.
func TestGitHubAReleaseWriteFindsADraftOnTheReleaseList(t *testing.T) {
	const (
		byTag   = "GET /api/v3/repos/example/example/releases/tags/v1"
		list    = "GET /api/v3/repos/example/example/releases"
		deleted = "DELETE /api/v3/repos/example/example/releases/41"
	)
	draft := func(id int, tag string) string {
		return `{"id":` + strconv.Itoa(id) + `,"tag_name":"` + tag + `","draft":true,"assets":[]}`
	}
	for _, test := range []struct {
		name, rows, code string
		link, sso        string
		kind             ErrorKind
		deletes          bool
	}{
		{name: "one_draft", rows: "[" + draft(40, "v2") + "," + draft(41, "v1") + "]", deletes: true},
		{name: "two_drafts", rows: "[" + draft(41, "v1") + "," + draft(42, "v1") + "]", code: CodeRequestInvalid},
		{name: "no_release", rows: "[" + draft(40, "v2") + "]", kind: KindNotFound},
		{name: "past_the_page_budget", rows: "[" + draft(40, "v2") + "]", link: `<https://forge.example/api/v3/repositories/1/releases?page=2>; rel="next"`, code: CodeListIncomplete, kind: KindUpstream},
		{name: "found_before_the_page_budget", rows: "[" + draft(41, "v1") + "]", link: `<https://forge.example/api/v3/repositories/1/releases?page=2>; rel="next"`, deletes: true},
		{name: "sso_withheld", rows: "[" + draft(40, "v2") + "]", sso: "partial-results; organizations=21955855", code: CodeListIncomplete, kind: KindForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{byTag: `{"message":"Not Found"}`, list: test.rows, deleted: ""}, WithListPages(1))
			h.instance.status(byTag, http.StatusNotFound)
			h.instance.status(deleted, http.StatusNoContent)
			switch {
			case test.link != "":
				h.instance.answerHeaders(list, http.Header{"Link": {test.link}})
			case test.sso != "":
				h.instance.answerHeaders(list, http.Header{"X-GitHub-SSO": {test.sso}})
			}
			err := h.client.DeleteRelease(t.Context(), githubTestRef(), "v1")
			sent := slices.Contains(h.instance.arrived(), deleted)
			switch {
			case test.deletes && (err != nil || !sent):
				t.Errorf("DeleteRelease of a draft = %v, sent %v, want the draft's id deleted", err, h.instance.arrived())
			case test.deletes:
			case sent:
				t.Errorf("DeleteRelease sent %s, want nothing written", deleted)
			case test.code != "":
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != test.code || (test.kind != KindUnknown && fe.Kind != test.kind) {
					t.Errorf("DeleteRelease = %v, want %s, kind %v", err, test.code, test.kind)
				} else if test.code == CodeListIncomplete && (fe.Status != 0 || fe.Retryable) {
					t.Errorf("DeleteRelease = %v (status %d, retryable %t), want no status, not retryable", err, fe.Status, fe.Retryable)
				}
			default:
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != test.kind {
					t.Errorf("DeleteRelease = %v, want kind %v", err, test.kind)
				}
			}
			h.instance.mu.Lock()
			q := h.instance.queries[list]
			h.instance.mu.Unlock()
			if q.Get("per_page") != "25" {
				t.Errorf("the release list was read at per_page=%s, want 25", q.Get("per_page"))
			}
		})
	}
}
