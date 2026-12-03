package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// maxFile is far more than any state file holds: a bigger one is a mistake or an attack.
const maxFile = 4 << 20

// Write replaces the file with data, at once: a reader sees the old contents or the new.
// The mode is set exactly, whatever the umask.
func Write(path string, data []byte, mode fs.FileMode) (err error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-") // mode 0600
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	// the rename itself must survive a crash too
	d, err := os.Open(dir) // #nosec G304 -- khaos's own directory
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Read is the contents of a regular file; a symlink or anything else is refused.
func Read(path string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path) // #nosec G115 -- a file descriptor isn't negative here
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(data) > maxFile {
		err = fmt.Errorf("%s is larger than %d bytes", path, maxFile)
	}
	return data, err
}

// CheckPrivate refuses a file or directory that isn't uid's, that others may read or
// write, or that is a symlink.
func CheckPrivate(path string, uid uint32) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return &fs.PathError{Op: "lstat", Path: path, Err: err}
	}
	switch {
	case st.Mode&unix.S_IFMT == unix.S_IFLNK:
		return fmt.Errorf("%s is a symlink", path)
	case st.Uid != uid:
		return fmt.Errorf("%s belongs to uid %d, not %d", path, st.Uid, uid)
	case st.Mode&0o077 != 0:
		return fmt.Errorf("%s is open to others (mode %04o)", path, st.Mode&0o7777)
	}
	return nil
}

// Lock is a held flock(2).
type Lock struct{ f *os.File }

// Acquire waits for the exclusive lock on a lock file, created if missing: the one
// khaos-nodes.sh takes with 'exec N>FILE; flock N'.
func Acquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600) // #nosec G304 -- khaos's own file
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX) // #nosec G115 -- a file descriptor fits
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, &fs.PathError{Op: "flock", Path: path, Err: err}
	}
	return &Lock{f}, nil
}

// Release gives the lock up.
func (l *Lock) Release() error { return l.f.Close() }

// PrivateDir makes path a folder only its owner may use (0700) if it's missing; its
// parent must exist. A symlink, or anything but a folder, is refused: what's in it would
// then be somewhere else.
func PrivateDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	st, err := os.Lstat(path)
	switch {
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink", path)
	case !st.IsDir():
		return fmt.Errorf("%s isn't a folder", path)
	}
	return unix.Chmod(path, 0o700)
}
