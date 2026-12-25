package db

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const lockPollInterval = 25 * time.Millisecond

// LockWait is how long AcquireLock waits for a contended lock. It is a variable so
// tests can shorten it.
var LockWait = busyTimeoutMillis * time.Millisecond

// Lock is a cross-process lock on one index, held through a sidecar file named
// after the database. SQLite's own locks cannot protect deleting the database
// file, so rebuild takes it exclusively and every other user takes it shared.
type Lock struct {
	file *os.File
}

// AcquireLock waits up to the busy timeout for the lock on the index at dbPath.
// Query, stats and incremental indexing take it shared; a rebuild takes it
// exclusive. A timeout returns an error wrapping ErrBusy.
func AcquireLock(dbPath string, exclusive bool) (*Lock, error) {
	return acquireLock(dbPath, exclusive, LockWait)
}

// AcquireWriterLock waits up to the busy timeout for the right to write to the index at
// dbPath. Only one writer holds it at a time, so a check made against the stored data, such
// as the embedding identity, is still true when the same run writes. It is a separate file
// from the index lock, so queries are not blocked by it. Take the index lock first: every
// caller does, which keeps the two from deadlocking.
func AcquireWriterLock(dbPath string) (*Lock, error) {
	return acquireLockFile(dbPath, ".writer.lock", true, LockWait)
}

func acquireLock(dbPath string, exclusive bool, timeout time.Duration) (*Lock, error) {
	return acquireLockFile(dbPath, ".lock", exclusive, timeout)
}

func acquireLockFile(dbPath string, suffix string, exclusive bool, timeout time.Duration) (*Lock, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("db path is empty")
	}
	absPath, err := ResolveDBPath(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0755); err != nil {
		return nil, fmt.Errorf("create db parent directory: %w", err)
	}
	absPath, err = ResolveDBPath(absPath)
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}

	lockPath := absPath + suffix
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("open index lock file: %w", err)
	}

	kind := "shared"
	if exclusive {
		kind = "exclusive"
	}

	deadline := time.Now().Add(timeout)
	for {
		locked, err := tryLock(file, exclusive)
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("lock %s: %w", lockPath, err)
		}
		if locked {
			return &Lock{file: file}, nil
		}
		if !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, fmt.Errorf("%w: %s lock on %s was not available within %s", ErrBusy, kind, lockPath, timeout)
		}
		time.Sleep(lockPollInterval)
	}
}

// maxSymlinkDepth bounds how many links in a chain are followed before giving up.
const maxSymlinkDepth = 40

// ResolveDBPath returns the one path every name for a database resolves to: the link chain is
// followed even when its target does not exist yet, and the directory is resolved, so a
// dangling link and the file created through it share a lock, and a rebuild replaces the
// file the link points at instead of the link.
func ResolveDBPath(path string) (string, error) {
	absPath, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}

	for depth := 0; ; depth++ {
		if depth > maxSymlinkDepth {
			return "", fmt.Errorf("too many symbolic links in %q", path)
		}
		info, err := os.Lstat(absPath)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && info.Mode()&os.ModeSymlink == 0) {
			break
		}
		if err != nil {
			return "", err
		}
		target, err := os.Readlink(absPath)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			// A relative target is relative to the directory that physically holds the link,
			// which differs from the path it was reached by when a parent is itself a link.
			dir, err := filepath.EvalSymlinks(filepath.Dir(absPath))
			if err != nil {
				return "", err
			}
			target = filepath.Join(dir, target)
		}
		absPath = filepath.Clean(target)
	}

	parent, err := filepath.EvalSymlinks(filepath.Dir(absPath))
	if errors.Is(err, fs.ErrNotExist) {
		return absPath, nil
	}
	if err != nil {
		return "", err
	}

	return filepath.Join(parent, filepath.Base(absPath)), nil
}

// Release drops the lock. It is safe to call on a nil Lock.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	file := l.file
	l.file = nil
	unlockErr := unlock(file)
	if err := file.Close(); err != nil && unlockErr == nil {
		return err
	}
	return unlockErr
}
