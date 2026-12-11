package creds

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"
)

// grantAnswer answers a mint with token ghs_x, expiring in an hour, beside
// the grant members in members, a JSON object's inner text.
func grantAnswer(members string) http.HandlerFunc {
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	return answerJSON(http.StatusCreated, `{"token":"ghs_x","expires_at":"`+expires+`",`+members+`}`)
}

func newGrantApp(t *testing.T, f *appFake, grant AppGrant) *AppSource {
	t.Helper()
	s, err := NewAppSource(f.conn(), testAppKey(t, "123456"), AppSourceConfig{Installation: InstallationByID(42), Grant: grant}, appOptions()...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	return s
}

func TestTheAnsweredGrantIsKept(t *testing.T) {
	narrow := AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"Hello-World"}}
	tests := []struct {
		grant     AppGrant
		want      InstallationToken
		name      string
		members   string
		selection RepositorySelection
	}{
		{
			name: "all", grant: FullGrant(), selection: RepositoriesAll,
			members: `"permissions":{"issues":"write","contents":"read"},"repository_selection":"all"`,
			want:    InstallationToken{Permissions: map[string]string{"issues": "write", "contents": "read"}},
		},
		{
			name: "selected", grant: narrow, selection: RepositoriesSelected,
			members: `"permissions":{"contents":"read"},"repository_selection":"selected",` +
				`"repositories":[{"id":1296269,"name":"Hello-World","full_name":"octocat/Hello-World"}]`,
			want: InstallationToken{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"octocat/Hello-World"}},
		},
		{
			name: "an unknown spelling", grant: FullGrant(), selection: RepositoriesUnknown,
			members: `"permissions":{"contents":"read"},"repository_selection":"some"`,
			want:    InstallationToken{Permissions: map[string]string{"contents": "read"}},
		},
		{
			name: "no selection", grant: FullGrant(), selection: RepositoriesUnknown,
			members: `"permissions":{"contents":"read"}`,
			want:    InstallationToken{Permissions: map[string]string{"contents": "read"}},
		},
		{
			name: "a whole request answered selected", grant: FullGrant(), selection: RepositoriesSelected,
			members: `"permissions":{"contents":"read"},"repository_selection":"selected","repositories":[{"full_name":"octocat/one"}]`,
			want:    InstallationToken{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"octocat/one"}},
		},
		{
			name: "one single file", grant: FullGrant(), selection: RepositoriesAll,
			members: `"permissions":{"single_file":"read"},"repository_selection":"all","single_file":"config.yaml",` +
				`"has_multiple_single_files":false,"single_file_paths":["config.yaml"]`,
			want: InstallationToken{
				Permissions: map[string]string{"single_file": "read"}, SingleFile: "config.yaml", SingleFilePaths: []string{"config.yaml"},
			},
		},
		{
			name: "several single files", grant: FullGrant(), selection: RepositoriesAll,
			members: `"permissions":{"single_file":"write"},"repository_selection":"all","single_file":null,` +
				`"has_multiple_single_files":true,"single_file_paths":["config.yaml",".github/dependabot.yml"]`,
			want: InstallationToken{
				Permissions: map[string]string{"single_file": "write"}, HasMultipleSingleFiles: true,
				SingleFilePaths: []string{"config.yaml", ".github/dependabot.yml"},
			},
		},
		{
			name: "a GHES answer with no has_multiple_single_files", grant: FullGrant(), selection: RepositoriesAll,
			members: `"permissions":{"single_file":"read"},"repository_selection":"all","single_file":"config.yaml"`,
			want:    InstallationToken{Permissions: map[string]string{"single_file": "read"}, SingleFile: "config.yaml"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, grantAnswer(test.members))
			got, err := newGrantApp(t, f, test.grant).Mint(t.Context())
			if err != nil {
				t.Fatalf("Mint = %v", err)
			}
			if got.Token.Reveal() != "ghs_x" {
				t.Errorf("Token = %v, want the minted ghs_x", got.Token)
			}
			if got.RepositorySelection != test.selection {
				t.Errorf("RepositorySelection = %v, want %v", got.RepositorySelection, test.selection)
			}
			if !maps.Equal(got.Permissions, test.want.Permissions) {
				t.Errorf("Permissions = %v, want %v", got.Permissions, test.want.Permissions)
			}
			if !slices.Equal(got.Repositories, test.want.Repositories) {
				t.Errorf("Repositories = %q, want %q", got.Repositories, test.want.Repositories)
			}
			if got.SingleFile != test.want.SingleFile || got.HasMultipleSingleFiles != test.want.HasMultipleSingleFiles {
				t.Errorf("SingleFile, HasMultipleSingleFiles = %q, %v, want %q, %v",
					got.SingleFile, got.HasMultipleSingleFiles, test.want.SingleFile, test.want.HasMultipleSingleFiles)
			}
			if !slices.Equal(got.SingleFilePaths, test.want.SingleFilePaths) {
				t.Errorf("SingleFilePaths = %q, want %q", got.SingleFilePaths, test.want.SingleFilePaths)
			}
		})
	}
}

func TestARepositorySelectionSpellsGitHubsWord(t *testing.T) {
	for sel, want := range map[RepositorySelection]string{
		RepositoriesAll: "all", RepositoriesSelected: "selected", RepositoriesUnknown: "unknown", RepositorySelection(9): "unknown",
	} {
		if got := sel.String(); got != want {
			t.Errorf("RepositorySelection(%d).String() = %q, want %q", int(sel), got, want)
		}
	}
}

// mintBody is the token request f saw for the one mint, decoded.
func mintBody(t *testing.T, f *appFake) map[string]json.RawMessage {
	t.Helper()
	_, bodies := f.sent("POST " + mintPath)
	if len(bodies) != 1 {
		t.Fatalf("GitHub saw %d mint(s), want 1", len(bodies))
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(bodies[0]), &got); err != nil {
		t.Fatalf("the mint's body %q is not one JSON object: %v", bodies[0], err)
	}
	return got
}

func TestRepositoryIdsAreSent(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_x"))
	grant := AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"Hello-World"}, RepositoryIDs: []int64{1296269, 7}}
	if _, err := newGrantApp(t, f, grant).Token(t.Context()); err != nil {
		t.Fatalf("Token = %v", err)
	}
	got := mintBody(t, f)
	for member, want := range map[string]string{
		"permissions": `{"contents":"read"}`, "repositories": `["Hello-World"]`, "repository_ids": `[1296269,7]`,
	} {
		if string(got[member]) != want {
			t.Errorf("the mint's %s = %s, want %s", member, got[member], want)
		}
	}
}

func TestIdsAloneNarrowTheGrant(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_x"))
	grant := AppGrant{Permissions: map[string]string{"issues": "write"}, RepositoryIDs: []int64{1296269}}
	if _, err := newGrantApp(t, f, grant).Token(t.Context()); err != nil {
		t.Fatalf("Token = %v", err)
	}
	got := mintBody(t, f)
	if string(got["repository_ids"]) != `[1296269]` || string(got["permissions"]) != `{"issues":"write"}` {
		t.Errorf("the mint's repository_ids and permissions = %s and %s, want [1296269] and the issues permission", got["repository_ids"], got["permissions"])
	}
	if member, ok := got["repositories"]; ok {
		t.Errorf("the mint sent repositories %s beside ids alone, want no member", member)
	}
}

func TestAFullGrantSendsNoBody(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_x"))
	if _, err := newGrantApp(t, f, FullGrant()).Token(t.Context()); err != nil {
		t.Fatalf("Token = %v", err)
	}
	if _, bodies := f.sent("POST " + mintPath); len(bodies) != 1 || bodies[0] != "" {
		t.Errorf("the full grant's mints carried %q, want one with no body", bodies)
	}
}
