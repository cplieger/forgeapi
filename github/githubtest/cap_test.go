package githubtest_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// A file above the client's 8 MiB default body bound reads whole under a
// WithMaxBytes that covers it, and a cap one byte short of it is refused,
// through the family's own ReadFile.
func TestReadFileTakesAFileAtACapAboveTheDefaultBound(t *testing.T) {
	const size = 32 << 20
	content := bytes.Repeat([]byte("a"), size)
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Commits.Add("example/example", &githubtest.Commit{SHA: "7b8c9d0e1f2a3b4c5d6e7f8091a2b3c4d5e6f708", Branches: []string{"big"}, Files: map[string]githubtest.File{"big.bin": {Content: content}}})
	c := f.Client(t, "ghp_example")
	at := forgeapi.TreePath{Ref: "big", Path: "big.bin"}
	file, err := c.ReadFile(t.Context(), exampleRef, at, forgeapi.WithMaxBytes(size))
	if err != nil || !bytes.Equal(file.Content, content) {
		t.Errorf("ReadFile(WithMaxBytes(32 MiB)) of a 32 MiB file = (%d bytes, %v), want the whole file", len(file.Content), err)
	}
	_, err = c.ReadFile(t.Context(), exampleRef, at, forgeapi.WithMaxBytes(size-1))
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeResponseTooLarge {
		t.Errorf("ReadFile(WithMaxBytes(32 MiB - 1)) of a 32 MiB file = %v, want %s", err, forgeapi.CodeResponseTooLarge)
	}
}
