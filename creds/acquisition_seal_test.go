package creds_test

import (
	"bufio"
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// probeModule writes testdata/<probe> as module path in a fresh directory,
// requiring this module through a replace, with this module's go.sum so
// nothing is fetched.
func probeModule(t *testing.T, probe, path string) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var goLine string
	for sc := bufio.NewScanner(bytes.NewReader(gomod)); sc.Scan(); {
		if line := sc.Text(); strings.HasPrefix(line, "go ") {
			goLine = line
			break
		}
	}
	dir := t.TempDir()
	err = os.CopyFS(dir, os.DirFS(filepath.Join("testdata", probe)))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	mod := "module " + path + "\n\n" + goLine + "\n\nrequire github.com/cplieger/forgeapi/v3 v3.0.0\n\nreplace github.com/cplieger/forgeapi/v3 => " + root + "\n"
	for name, body := range map[string][]byte{"go.mod": []byte(mod), "go.sum": sum} {
		if err := os.WriteFile(filepath.Join(dir, name), body, fs.FileMode(0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// goIn runs the go command in dir with no network and no workspace.
func goIn(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestNoOtherModuleBuildsTheAcquisition(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go command is not on PATH, so no module can be built")
	}
	for _, path := range []string{"github.com/cplieger/forgeapi/v3/sealprobe", "example.com/consumer"} {
		t.Run(strings.ReplaceAll(path, "/", "_"), func(t *testing.T) {
			dir := probeModule(t, "sealprobe", path)
			out, err := goIn(t, dir, "build", "./build")
			for _, want := range []string{"undefined: creds.acquisition", "undefined: creds.newAcquisition"} {
				if err == nil || !strings.Contains(out, want) {
					t.Errorf("go build ./build = %v:\n%s\nwant %q", err, out, want)
				}
			}
			if out, err := goIn(t, dir, "test", "-count=1", "./forge"); err != nil {
				t.Errorf("go test ./forge = %v:\n%s", err, out)
			}
		})
	}
}
