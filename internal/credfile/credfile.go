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
	"time"

	"github.com/cplieger/go/filesafe"
)

// discard receives the dependency's log lines, which name paths, and its
// reach warnings: Open's caller raises the reach once, with [Reach.Warn].
var discard = slog.New(slog.DiscardHandler)

// causes are the sentinels a store's error may carry, so errors.Is tells
// them apart without the text of the error beneath them.
var causes = []error{
	filesafe.ErrLeaseHeld, filesafe.ErrNotOwned,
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
// owns. Who else can reach one is never refused: [Open] reports it.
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
// absent, refused where another user owns it, then held as a root whose own
// directory is checked again, since opening the root resolves the path again.
// Who besides the owner can reach the held directory, by its mode or an
// access-control entry, is the operator's call and never refused: the reach
// is for the caller to raise. The held root's check decides it, or, for a
// directory this call created, the create's own where only it saw its mode not
// stored.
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
	reach, err := filesafe.CheckDataDirInRoot(root, ".")
	if err != nil {
		_ = root.Close()
		return nil, Reach{}, err
	}
	if reach == nil {
		reach = created
	}
	return &Dir{root: root, path: path}, Reach{r: reach}, nil
}

// Reach is who besides the owner can reach a directory Open held; the zero
// Reach is the owner alone.
type Reach struct{ r *filesafe.Reach }

// Warn logs, through logger or slog.Default() where it is nil, one warning
// naming the classes that can reach the directory, and no path; the zero
// Reach logs nothing.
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
	for _, c := range reachClasses {
		if r.Principals&c != 0 {
			text += sep + classWord(c)
			sep = ", "
		}
	}
	return text
}

// reachClasses are the classes a Reach can name, in the order reachText
// lists them.
var reachClasses = []filesafe.PrincipalClass{
	filesafe.PrincipalNamedUser, filesafe.PrincipalNamedGroup, filesafe.PrincipalOwningGroup,
	filesafe.PrincipalEveryone, filesafe.PrincipalGroupBits, filesafe.PrincipalOtherBits,
}

func classWord(c filesafe.PrincipalClass) string {
	switch c {
	case filesafe.PrincipalNamedUser:
		return "a named user"
	case filesafe.PrincipalNamedGroup:
		return "a named group"
	case filesafe.PrincipalOwningGroup:
		return "the owning group"
	case filesafe.PrincipalEveryone:
		return "everyone"
	case filesafe.PrincipalGroupBits:
		return "group bits"
	default:
		return "other bits"
	}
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
// path, so one found there later is itself a replacement.
func (d *Dir) Same() bool {
	here, err := d.root.Stat(".")
	if err != nil {
		return false
	}
	there, err := os.Lstat(d.path)
	return err == nil && os.SameFile(here, there)
}

// readRetries bounds the opens Read tries while a writer's rename keeps
// replacing the file between filesafe's check and its open.
const readRetries = 16

// Read answers name's bytes, at most maxBytes, and false with no error where
// the directory holds no such file. A symlink at name is refused, never
// followed, and a FIFO never blocks the open. A rename landing between the
// check and the open is opened again, so a reader beside a committing writer
// reads one of the files it published.
func (d *Dir) Read(ctx context.Context, name string, maxBytes int64) (data []byte, found bool, err error) {
	f, _, err := filesafe.OpenRegularInRootNoFollow(d.root, name)
	for range readRetries {
		if !errors.Is(err, filesafe.ErrRaced) || ctx.Err() != nil {
			break
		}
		f, _, err = filesafe.OpenRegularInRootNoFollow(d.root, name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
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
// absent, or answers at once where another holder has it. filesafe takes it
// on Linux alone and answers [filesafe.ErrModeUnsupported] elsewhere, so a
// caller selects this call by build tag, never by its error.
func (d *Dir) TakeLease(name string) (*Lease, error) {
	l, err := filesafe.TryLeaseInRoot(d.root, name)
	if err != nil {
		return nil, err
	}
	return &Lease{l: l}, nil
}

// Held reports whether err is a lease another holder has.
func Held(err error) bool { return errors.Is(err, filesafe.ErrLeaseHeld) }

// Covers reports whether the lock file locked is still the one at its name;
// a stat that fails is no proof that it is.
func (l *Lease) Covers() bool {
	ok, err := l.l.Covers()
	return ok && err == nil
}

// Close releases the lease; the lock file stays.
func (l *Lease) Close() error { return l.l.Close() }
