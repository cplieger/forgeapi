// Package credfile keeps files in one private directory held open as a
// root: the custody the credential store's file needs, and the one package
// of this module that names the atomic-file dependency.
//
// Its errors are the dependency's, for the store to classify with [Cause]
// and [NotPrivate]; the store answers its own fixed text, never theirs,
// which names paths.
package credfile

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"

	"github.com/cplieger/go/filesafe"
)

// discard receives the dependency's log lines, which name paths.
var discard = slog.New(slog.DiscardHandler)

// causes are the sentinels a store's error may carry, so errors.Is tells
// them apart without the text of the error beneath them.
var causes = []error{
	filesafe.ErrLeaseHeld, filesafe.ErrNotOwned, filesafe.ErrModeTooOpen,
	filesafe.ErrSymlinkTarget, filesafe.ErrNotRegular, filesafe.ErrRaced,
	filesafe.ErrModeUnsupported, fs.ErrNotExist, fs.ErrPermission,
}

// Cause answers the first of the documented sentinels err matches, or nil.
func Cause(err error) error {
	for _, c := range causes {
		if errors.Is(err, c) {
			return c
		}
	}
	return nil
}

// NotPrivate reports whether err refuses a directory or file another user
// owns, or one granting group or other access.
func NotPrivate(err error) bool {
	return errors.Is(err, filesafe.ErrModeTooOpen) || errors.Is(err, filesafe.ErrNotOwned)
}

// Dir is one private directory under a retained root handle.
type Dir struct {
	root *os.Root
	path string
}

// Open establishes custody of the absolute path: created at 0700 where
// absent, refused where it has another owner or group or other access, then
// held as a root whose own directory is checked again, since opening the
// root resolves the path again.
func Open(path string) (*Dir, error) {
	if _, err := filesafe.EnsurePrivateDir(path, filesafe.WithLogger(discard)); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	d := &Dir{root: root, path: path}
	if err := d.Private(); err != nil {
		_ = root.Close()
		return nil, err
	}
	return d, nil
}

// Private checks the directory again through the root.
func (d *Dir) Private() error { return filesafe.CheckPrivateDirInRoot(d.root, ".") }

// Same reports whether the path still names the directory the root holds.
// The root follows a directory moved aside, so a copy restored at the path
// is seen only here. It compares with Lstat: Open refused a symlink at the
// path, so one found there later is itself a replacement.
func (d *Dir) Same() bool {
	here, err := d.root.Stat(".")
	if err != nil {
		return false
	}
	there, err := os.Lstat(d.path)
	return err == nil && os.SameFile(here, there)
}

// Read answers name's bytes, at most maxBytes, and false with no error where
// the directory holds no such file.
func (d *Dir) Read(name string, maxBytes int64) (data []byte, found bool, err error) {
	data, err = filesafe.ReadBoundedInRoot(context.Background(), d.root, name, maxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return data, err == nil, err
}

// Write replaces name with data atomically at mode 0600 and reports whether
// the write was proved durable.
func (d *Dir) Write(name string, data []byte, maxBytes int64) (durable bool, err error) {
	res, err := filesafe.WriteFileInRoot(context.Background(), d.root, name, data,
		filesafe.WithMode(0o600), filesafe.WithMaxBytes(maxBytes), filesafe.WithLogger(discard))
	return res.Durable, err
}

// Close releases the root.
func (d *Dir) Close() error { return d.root.Close() }
