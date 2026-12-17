package forgeapi

import (
	"context"
	"errors"
	"testing"
)

func TestAPathFilterIsTakenByTheCommitListAlone(t *testing.T) {
	h := githubNewHarness(t, nil)
	ctx, ref, path := t.Context(), githubTestRef(), WithPath("README.md")
	for name, call := range map[string]func() error{
		"list_labels":    func() error { _, err := h.client.ListLabels(ctx, ref, path); return err },
		"list_issues":    func() error { _, err := h.client.ListIssues(ctx, ref, path); return err },
		"list_my_issues": func() error { _, err := h.client.ListMyIssues(ctx, path); return err },
		"list_prs":       func() error { _, err := h.client.ListPRs(ctx, ref, path); return err },
		"list_my_prs":    func() error { _, err := h.client.ListMyPRs(ctx, path); return err },
		"list_owners":    func() error { _, err := h.client.ListOwners(ctx, path); return err },
		"list_repos":     func() error { _, err := h.client.ListRepos(ctx, path); return err },
		"list_releases":  func() error { _, err := h.client.ListReleases(ctx, ref, path); return err },
		"list_tags":      func() error { _, err := h.client.ListTags(ctx, ref, path); return err },
		"list_runs":      func() error { _, err := h.client.ListRuns(ctx, ref, path); return err },
		"list_all": func() error {
			_, err := ListAll(ctx, func(ctx context.Context, opts ...ListOption) (Page[Tag], error) {
				return h.client.ListTags(ctx, ref, opts...)
			}, func(t Tag) string { return t.Name }, path)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if fe, ok := errors.AsType[*Error](call()); !ok || fe.Code != CodeRequestInvalid {
				t.Errorf("%s(WithPath) = %v, want %s", name, fe, CodeRequestInvalid)
			}
		})
	}
	if sent := h.instance.arrived(); len(sent) != 0 {
		t.Errorf("a refused list sent %v, want nothing", sent)
	}
}

func TestAFileReadOptionIsRefusedByReadPRUnsent(t *testing.T) {
	for _, test := range []struct {
		name string
		read func(t *testing.T) (int, error)
	}{
		{"github", func(t *testing.T) (int, error) {
			h := githubNewHarness(t, nil)
			_, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1}, WithMaxBytes(64))
			return len(h.instance.arrived()), err
		}},
		{"gitlab", func(t *testing.T) (int, error) {
			h := gitlabNewHarness(t, nil)
			_, err := h.client.ReadPR(t.Context(), glRef(), PRRef{Number: 1}, WithMaxBytes(64))
			return h.instance.count(), err
		}},
		{"gitea", func(t *testing.T) (int, error) {
			h := giteaNewHarness(t, nil)
			_, err := h.client.ReadPR(t.Context(), giteaTestRef(), PRRef{Number: 1}, WithMaxBytes(64))
			return len(h.instance.arrived()), err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sent, err := test.read(t)
			if !refusedWith(err, CodeRequestInvalid) {
				t.Errorf("ReadPR(WithMaxBytes) = %v, want %s", err, CodeRequestInvalid)
			}
			if sent != 0 {
				t.Errorf("the refused read sent %d request(s), want none", sent)
			}
		})
	}
}

func TestAnEntryKindSpellsItsMember(t *testing.T) {
	for kind, want := range map[EntryKind]string{
		EntryKindUnknown: "unknown", EntryFile: "file", EntryDir: "dir", EntrySymlink: "symlink", EntrySubmodule: "submodule",
		EntrySubmodule + 1: "unknown", -1: "unknown",
	} {
		if got := kind.String(); got != want {
			t.Errorf("EntryKind(%d).String() = %q, want %q", int(kind), got, want)
		}
	}
}
