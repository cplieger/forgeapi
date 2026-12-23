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
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"syscall"
	"time"

	"github.com/cplieger/go/filesafe"
)

// openRegular and checkFile are the dependency's open and owner check of a
// file Read reads, seams for the tests of a refusal no unprivileged test can
// make the operating system answer.
var (
	openRegular = filesafe.OpenRegularInRootNoFollow
	checkFile   = filesafe.CheckDataFile
)

// discard receives the dependency's log lines, which name paths, and its
// reach warnings: Open's caller raises the reach once, with [Reach.Warn].
var discard = slog.New(slog.DiscardHandler)

// causes are the sentinels a store's error may carry, so errors.Is tells
// them apart without the text of the error beneath them.
var causes = []error{
	filesafe.ErrLeaseHeld, filesafe.ErrNotOwned,
	filesafe.ErrSymlinkTarget, filesafe.ErrNotRegular, filesafe.ErrRaced,
	fs.ErrNotExist, fs.ErrPermission,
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

// NotPrivate reports whether err refuses a directory or file another user owns.
func NotPrivate(err error) bool { return errors.Is(err, filesafe.ErrNotOwned) }

// RenameUnknown reports whether err is a write's replace whose outcome is
// unknown: the rename can fail after it took effect, so the file may hold
// the new bytes or the old.
func RenameUnknown(err error) bool {
	we, ok := errors.AsType[*filesafe.WriteError](err)
	return ok && we.Phase == filesafe.PhaseRename
}

// Replaced reports whether err refuses what is at the name itself, a symlink
// or something other than a regular file, before a write staged anything.
func Replaced(err error) bool {
	if _, staged := errors.AsType[*filesafe.WriteError](err); staged {
		return false
	}
	return errors.Is(err, filesafe.ErrSymlinkTarget) || errors.Is(err, filesafe.ErrNotRegular)
}

// TooLarge reports whether err is a file or write over its size bound.
func TooLarge(err error) bool { return errors.Is(err, filesafe.ErrFileTooLarge) }

// staleTempAge is how old a temp must be before a sweep removes it: filesafe
// stages a missing lock file under the temp name shape too, so a younger one
// may be another open creating its lock file now.
const staleTempAge = 10 * time.Minute

// Dir is one private directory under a retained root handle.
type Dir struct {
	root *os.Root
	path string
}

// Open establishes custody of the absolute path: created at 0700 where
// absent, refused where another user owns it, then held as a root checked
// again, and refused as [filesafe.ErrRaced] unless the path still names it.
// Who else can reach the directory is never refused: the reach is the
// caller's to raise, the held root's verdict, or an unproven reach only this
// call's create saw, such as a mode it could not store.
func Open(path string) (*Dir, Reach, error) {
	res, err := filesafe.EnsurePrivateDir(path, filesafe.WithLogger(discard))
	if err != nil {
		return nil, Reach{}, err
	}
	var created *filesafe.Reach
	if res.Created {
		created = res.Reach
	}
	return hold(path, created)
}

// OpenExisting establishes custody of the absolute path as Open does, and
// creates nothing: a missing directory matches fs.ErrNotExist.
func OpenExisting(path string) (*Dir, Reach, error) {
	if _, err := filesafe.CheckDataDir(path); err != nil {
		return nil, Reach{}, err
	}
	return hold(path, nil)
}

func hold(path string, created *filesafe.Reach) (*Dir, Reach, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, Reach{}, err
	}
	d := &Dir{root: root, path: path}
	reach, err := filesafe.CheckDataDirInRoot(root, ".")
	if err == nil {
		err = d.Held()
	}
	if err != nil {
		_ = root.Close()
		return nil, Reach{}, err
	}
	if reach == nil && created != nil && created.Kind == filesafe.ReachUnproven {
		reach = created
	}
	return d, Reach{r: reach}, nil
}

// Reach is what an open found about who besides the owner can reach the
// directory it held: a known reach, or a reach that could not be shown. The
// zero Reach is nothing to warn of.
type Reach struct{ r *filesafe.Reach }

// Warn logs, through logger or slog.Default() where it is nil, one warning
// that names the classes that can reach the directory, or that its reach is
// unproven with the classes observed, and no path. The zero Reach logs
// nothing.
func (x Reach) Warn(logger *slog.Logger) {
	if x.r == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	logger.Warn("forgeapi credential directory reachable by others", "reach", reachText(x.r))
}

// reachText words r in this package's own words, since a log line carries
// only text this library wrote.
func reachText(r *filesafe.Reach) string {
	text, sep := "reachable by", " "
	if r.Kind == filesafe.ReachUnproven {
		text, sep = "unproven", "; observed "
	}
	p := r.Principals
	if p&filesafe.PrincipalNamedUser != 0 {
		text, sep = text+sep+"a named user", ", "
	}
	if p&filesafe.PrincipalNamedGroup != 0 {
		text, sep = text+sep+"a named group", ", "
	}
	if p&filesafe.PrincipalOwningGroup != 0 {
		text, sep = text+sep+"the owning group", ", "
	}
	if p&filesafe.PrincipalEveryone != 0 {
		text, sep = text+sep+"everyone", ", "
	}
	if p&filesafe.PrincipalGroupBits != 0 {
		text, sep = text+sep+"group bits", ", "
	}
	if p&filesafe.PrincipalOtherBits != 0 {
		text += sep + "other bits"
	}
	return text
}

// Private checks the directory again through the root, refusing what
// [filesafe.CheckDataDirInRoot] refuses; its reach is the open's to raise.
func (d *Dir) Private() error {
	_, err := filesafe.CheckDataDirInRoot(d.root, ".")
	return err
}

// Same reports whether the path still names the directory the root holds.
// The root follows a directory moved aside, so a copy restored at the path
// is seen only here. It compares with Lstat: Open refused a symlink at the
// path, so one found there later is itself a replacement. Nothing at the
// path, or a file in place of a directory on it, is false; any other stat
// that fails is its error, proof of neither.
func (d *Dir) Same() (bool, error) {
	here, err := d.root.Stat(".")
	if err != nil {
		return false, err
	}
	there, err := os.Lstat(d.path)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return false, err
	}
	return os.SameFile(here, there), nil
}

// Held answers nil where [Dir.Same] is true, [filesafe.ErrRaced] where it is
// false, else the stat's error.
func (d *Dir) Held() error {
	same, err := d.Same()
	if err == nil && !same {
		err = fmt.Errorf("%w: the path no longer names the directory held", filesafe.ErrRaced)
	}
	return err
}

// readRetries bounds the opens Read tries while a writer's rename keeps
// replacing the file between filesafe's check and its open.
const readRetries = 16

// Read answers name's bytes, at most maxBytes, and false with no error where
// the directory holds no such file. A symlink at name is refused, never
// followed, and a FIFO never blocks the open. A file another user owns is
// refused, as [NotPrivate], on the descriptor the bytes are read from; its
// reach is not raised, as for [Dir.Write]. A rename landing between the
// check and the open is opened again, so a reader beside a committing writer
// reads one of the files it published.
func (d *Dir) Read(ctx context.Context, name string, maxBytes int64) (data []byte, found bool, err error) {
	f, _, err := openRegular(d.root, name)
	for range readRetries {
		if !errors.Is(err, filesafe.ErrRaced) || ctx.Err() != nil {
			break
		}
		f, _, err = openRegular(d.root, name)
	}
	// A race the retries did not outlast may carry the open's fs.ErrNotExist:
	// it is no proof the file is absent.
	if errors.Is(err, fs.ErrNotExist) && !errors.Is(err, filesafe.ErrRaced) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if _, err = checkFile(f); err != nil {
		return nil, false, err
	}
	data, err = filesafe.ReadBoundedFile(ctx, f, maxBytes)
	return data, err == nil, err
}

// Sweep removes the temps an interrupted write left in the directory, each
// a full copy of the file it was staging. A sweep that fails is left for the
// next one.
func (d *Dir) Sweep() {
	_, _ = filesafe.CleanupStaleTempsInRoot(context.Background(), d.root, staleTempAge, filesafe.WithLogger(discard))
}

// Write replaces name with data atomically at mode 0600 and reports whether
// the write was proved durable. The file's own reach is not raised: it
// matters only where others can search the directory, which Open reports.
func (d *Dir) Write(name string, data []byte, maxBytes int64) (durable bool, err error) {
	res, err := filesafe.WriteFileInRoot(context.Background(), d.root, name, data,
		filesafe.WithMode(0o600), filesafe.WithMaxBytes(maxBytes), filesafe.WithLogger(discard))
	return res.Durable, err
}

// Close releases the root.
func (d *Dir) Close() error { return d.root.Close() }

// Lease is an exclusive hold on a lock file in a [Dir].
type Lease struct{ l *filesafe.Lease }

// TakeLease takes an exclusive lease on name, creating it at 0600 where
// absent, or answers at once where another holder has it.
func (d *Dir) TakeLease(name string) (*Lease, error) {
	l, err := filesafe.TryLeaseInRoot(d.root, name)
	if err != nil {
		return nil, err
	}
	return &Lease{l: l}, nil
}

// Held reports whether err is a lease another holder has.
func Held(err error) bool { return errors.Is(err, filesafe.ErrLeaseHeld) }

// Covers reports whether the lock file locked is still the one at its name.
// Nothing at the name is false; any other stat that fails is its error,
// proof of neither.
func (l *Lease) Covers() (bool, error) { return l.l.Covers() }

// Close releases the lease; the lock file stays.
func (l *Lease) Close() error { return l.l.Close() }
