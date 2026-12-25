// Package credfile keeps files in one private directory held open as a
// root: the custody the credential store's file needs, and the one package
// of this module that names the atomic-file dependency. Only a [Lease]
// publishes, and it checks the custody before each publication and each of
// its reads.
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
// file a read reads, stage and commit the two halves of a publication, and
// lstat the custody check's stat of the path: seams for the tests of a
// refusal or outcome the operating system cannot be made to answer, or of a
// custody lost between two I/O calls.
var (
	openRegular = filesafe.OpenRegularInRootNoFollow
	checkFile   = filesafe.CheckDataFile
	stage       = stageFile
	commit      = func(p *filesafe.PendingFile) (filesafe.Result, error) { return p.Commit(context.Background()) }
	lstat       = os.Lstat
)

// discard receives the dependency's log lines, which name paths, and its
// reach warnings: Open's caller raises the reach once, with [Reach.Warn].
var discard = slog.New(slog.DiscardHandler)

// causes are the sentinels a store's error may carry, so errors.Is tells
// them apart without the text of the error beneath them. A race outranks the
// target refusal it caused: a lock file replaced by a symlink matches both.
var causes = []error{
	filesafe.ErrLeaseHeld, filesafe.ErrNotOwned, filesafe.ErrRaced,
	filesafe.ErrSymlinkTarget, filesafe.ErrNotRegular,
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

// errLost is a custody proved gone: the path names another directory, or
// the lock file is no longer the one the lease locked.
var errLost = fmt.Errorf("%w: custody lost", filesafe.ErrRaced)

// Lost reports whether err is a custody [Lease.Check] proved gone. It also
// matches [filesafe.ErrRaced], as a read's race the retries did not outlast
// does; only this one is proof.
func Lost(err error) bool { return errors.Is(err, errLost) }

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
		err = d.held()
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

// same reports whether the path still names the directory the root holds.
// The root follows a directory moved aside, so a copy restored at the path
// is seen only here. It compares with Lstat: Open refused a symlink at the
// path, so one found there later is itself a replacement. Nothing at the
// path, or a file in place of a directory on it, is false; any other stat
// that fails is its error, proof of neither.
func (d *Dir) same() (bool, error) {
	here, err := d.root.Stat(".")
	if err != nil {
		return false, err
	}
	there, err := lstat(d.path)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return false, err
	}
	return os.SameFile(here, there), nil
}

// held answers nil where same is true, a [Lost] error where it is false,
// else the stat's error.
func (d *Dir) held() error {
	same, err := d.same()
	if err == nil && !same {
		err = fmt.Errorf("%w: the path no longer names the directory held", errLost)
	}
	return err
}

// readRetries bounds the opens a read retries while a writer's rename keeps
// replacing the file between filesafe's check and its open.
const readRetries = 16

// Read answers name's bytes, at most maxBytes, and false with no error where
// the directory holds no such file. A symlink at name is refused, never
// followed, and a FIFO never blocks the open. A file another user owns is
// refused, as [NotPrivate], on the descriptor the bytes are read from; its
// reach is not raised, as for [Lease.Publish]. A rename landing between the
// check and the open is opened again, so a reader beside a committing writer
// reads one of the files it published. It checks no custody: it is the read
// of a reader that keeps the directory it opened.
func (d *Dir) Read(ctx context.Context, name string, maxBytes int64) (data []byte, found bool, err error) {
	return d.read(ctx, name, maxBytes, nil)
}

// ReadHeld is [Dir.Read] refused, as [Lost], where the path no longer names
// the directory held, checked before each open: the read of a reader that
// takes no lock.
func (d *Dir) ReadHeld(ctx context.Context, name string, maxBytes int64) (data []byte, found bool, err error) {
	return d.read(ctx, name, maxBytes, d.held)
}

// read is [Dir.Read] with check, where set, run before each open.
func (d *Dir) read(ctx context.Context, name string, maxBytes int64, check func() error) (data []byte, found bool, err error) {
	var f *os.File
	for range readRetries + 1 {
		if check != nil {
			if refused := check(); refused != nil {
				return nil, false, refused
			}
		}
		f, _, err = openRegular(d.root, name)
		if !errors.Is(err, filesafe.ErrRaced) || ctx.Err() != nil {
			break
		}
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

// Close releases the root.
func (d *Dir) Close() error { return d.root.Close() }

// Lease is an exclusive hold on a lock file in a [Dir], and the custody its
// files are read under and published through.
type Lease struct {
	l *filesafe.Lease
	d *Dir
}

// TakeLease takes an exclusive lease on name, creating it at 0600 where
// absent, or answers at once where another holder has it. The lease taken
// is checked as [Lease.Check] checks it, and released and refused where that
// fails, so no lease is held over a custody already gone.
func (d *Dir) TakeLease(name string) (*Lease, error) {
	l, err := filesafe.TryLeaseInRoot(d.root, name)
	if err != nil {
		return nil, err
	}
	lease := &Lease{l: l, d: d}
	if err = lease.Check(); err != nil {
		_ = l.Close()
		return nil, err
	}
	return lease, nil
}

// Held reports whether err is a lease another holder has.
func Held(err error) bool { return errors.Is(err, filesafe.ErrLeaseHeld) }

// Check answers nil while the path names the directory held and the lock
// file locked is still the one at its name, a [Lost] error where either is
// proved gone, and a stat's own error otherwise, proof of neither.
func (l *Lease) Check() error {
	if err := l.d.held(); err != nil {
		return err
	}
	covers, err := l.l.Covers()
	switch {
	case err != nil:
		return err
	case !covers:
		return fmt.Errorf("%w: the lock file is no longer the one locked", errLost)
	}
	return nil
}

// Read is [Dir.Read] under the lease: [Lease.Check] runs before each open,
// the retry of an open a rename raced included.
func (l *Lease) Read(ctx context.Context, name string, maxBytes int64) (data []byte, found bool, err error) {
	return l.d.read(ctx, name, maxBytes, l.Check)
}

// Outcome is what a publication left at its name.
type Outcome uint8

const (
	// Unpublished is the file as it was: staging failed, what is at the name
	// was refused, or [Lease.Check] refused.
	Unpublished Outcome = iota
	// Unknown is a rename that failed and may have taken effect: the file may
	// hold the new bytes or the old.
	Unknown
	// Published is the new bytes in place, not proved durable: the
	// directory's sync failed.
	Published
	// Durable is the new bytes in place and proved durable.
	Durable
)

// Publish replaces name with data at mode 0600 and at most maxBytes: it
// stages and syncs the bytes in the held directory, runs [Lease.Check], then
// commits (filesafe's barrier, the rename, the directory's sync). Unpublished
// and Unknown carry the error, Published and Durable none. A refusal after
// staging removes the staged file, joining a removal that fails. A symlink or
// non-regular file at the name is refused before staging, as [Replaced]. The
// file's own reach is not raised: Open reports the directory's.
func (l *Lease) Publish(name string, data []byte, maxBytes int64) (Outcome, error) {
	p, err := stage(l.d.root, name, data, maxBytes)
	if err != nil {
		return Unpublished, err
	}
	if err = l.Check(); err != nil {
		if cleanup := p.Cleanup(); cleanup != nil {
			err = errors.Join(err, cleanup)
		}
		return Unpublished, err
	}
	res, err := commit(p)
	switch {
	case err == nil && res.Durable:
		return Durable, nil
	case err == nil:
		return Published, nil
	}
	if we, ok := errors.AsType[*filesafe.WriteError](err); ok && we.Phase == filesafe.PhaseRename {
		return Unknown, err
	}
	return Unpublished, err
}

// stageFile stages data for name in root at mode 0600 and syncs it: the half
// of a publication before the custody check.
func stageFile(root *os.Root, name string, data []byte, maxBytes int64) (*filesafe.PendingFile, error) {
	p, err := filesafe.NewPendingFileInRoot(context.Background(), root, name,
		filesafe.WithMode(0o600), filesafe.WithMaxBytes(maxBytes), filesafe.WithLogger(discard))
	if err != nil {
		return nil, err
	}
	if _, err = p.Write(data); err == nil {
		err = filesafe.ReduceOSError(p.Sync())
	}
	if err != nil {
		if cleanup := p.Cleanup(); cleanup != nil {
			err = errors.Join(err, cleanup)
		}
		return nil, err
	}
	return p, nil
}

// Close releases the lease; the lock file stays.
func (l *Lease) Close() error { return l.l.Close() }
