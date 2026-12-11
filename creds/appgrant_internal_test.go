package creds

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func wantGrantInvalid(t *testing.T, err error) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeAppGrantInvalid {
		t.Errorf("err = %v, want %s", err, forgeapi.CodeAppGrantInvalid)
	}
}

func names(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "repo" + strconv.Itoa(i)
	}
	return out
}

func ids(n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = int64(i + 1)
	}
	return out
}

func TestAppGrantRefusals(t *testing.T) {
	read := map[string]string{"contents": "read"}
	cases := []struct {
		name string
		g    AppGrant
	}{
		{"zero_grant", AppGrant{}},
		{"repositories_without_permissions", AppGrant{Repositories: []string{"web"}}},
		{"501_repositories", AppGrant{Permissions: read, Repositories: names(501)}},
		{"501_ids", AppGrant{Permissions: read, RepositoryIDs: ids(501)}},
		{"300_names_with_201_ids", AppGrant{Permissions: read, Repositories: names(300), RepositoryIDs: ids(201)}},
		{"a_zero_id", AppGrant{Permissions: read, RepositoryIDs: []int64{4, 0}}},
		{"a_negative_id", AppGrant{Permissions: read, RepositoryIDs: []int64{-3}}},
		{"a_permission_name_with_a_capital", AppGrant{Permissions: map[string]string{"Contents": "read"}}},
		{"an_empty_permission_name", AppGrant{Permissions: map[string]string{"": "read"}}},
		{"an_unknown_level", AppGrant{Permissions: map[string]string{"contents": "owner"}}},
		{"a_repository_path", AppGrant{Permissions: read, Repositories: []string{"acme/web"}}},
		{"full_with_permissions", AppGrant{full: true, Permissions: read}},
		{"full_with_repositories", AppGrant{full: true, Repositories: []string{"web"}}},
		{"full_with_ids", AppGrant{full: true, RepositoryIDs: []int64{1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.g.checked()
			wantGrantInvalid(t, err)
			if got.full || got.Permissions != nil || got.Repositories != nil || got.RepositoryIDs != nil {
				t.Errorf("a refused grant answered %+v", got)
			}
		})
	}
}

func TestAppGrantAccepts(t *testing.T) {
	read := map[string]string{"contents": "read", "metadata": "read", "pull_requests": "write", "administration": "admin"}
	cases := []struct {
		name string
		g    AppGrant
	}{
		{"full", FullGrant()},
		{"permissions_alone", AppGrant{Permissions: read}},
		{"500_names_and_ids", AppGrant{Permissions: read, Repositories: names(250), RepositoryIDs: ids(250)}},
		{"500_ids", AppGrant{Permissions: read, RepositoryIDs: ids(500)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.g.checked(); err != nil {
				t.Errorf("checked = %v", err)
			}
		})
	}
}

func TestACheckedGrantIsACopy(t *testing.T) {
	g := AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"web"}, RepositoryIDs: []int64{7}}
	got, err := g.checked()
	if err != nil {
		t.Fatalf("checked = %v", err)
	}
	g.Permissions["contents"], g.Repositories[0], g.RepositoryIDs[0] = "write", "api", 8
	if got.Permissions["contents"] != "read" || !slices.Equal(got.Repositories, []string{"web"}) || !slices.Equal(got.RepositoryIDs, []int64{7}) {
		t.Errorf("the checked grant follows a change to the caller's: %+v", got)
	}
}

func TestInstallationRefusals(t *testing.T) {
	cases := []struct {
		name string
		in   Installation
	}{
		{"zero", Installation{}},
		{"zero_id", InstallationByID(0)},
		{"negative_id", InstallationByID(-1)},
		{"empty_user", InstallationOfUser("")},
		{"user_path", InstallationOfUser("a/b")},
		{"empty_org", InstallationOfOrg("")},
		{"empty_enterprise", InstallationOfEnterprise("")},
		{"enterprise_path", InstallationOfEnterprise("big/co")},
		{"repo_without_owner", InstallationOfRepo("web")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantGrantInvalid(t, tc.in.check())
		})
	}
	for name, in := range map[string]Installation{
		"id": InstallationByID(1), "user": InstallationOfUser("person"), "org": InstallationOfOrg("acme"),
		"repo": InstallationOfRepo("acme/web"), "enterprise": InstallationOfEnterprise("bigco"), "only": OnlyInstallation(),
	} {
		if err := in.check(); err != nil {
			t.Errorf("%s: check = %v", name, err)
		}
	}
}
