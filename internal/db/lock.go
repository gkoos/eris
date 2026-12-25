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

// maxSymlinkDepth bounds how many links are followed before giving up.
const maxSymlinkDepth = 40

// ResolveDBPath returns the one path every name for a database resolves to. It walks the
// path one component at a time in filesystem order, so a ".." after a link steps out of the
// link's physical directory and a relative target is read from the directory that holds the
// link. A component that does not exist yet is kept as it is, so a dangling link and the file
// created through it share a lock, and a rebuild replaces the file the link points at instead
// of the link.
func ResolveDBPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if !filepath.IsAbs(path) {
		workingDir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = workingDir + string(filepath.Separator) + path
	}

	root := filepath.VolumeName(path) + string(filepath.Separator)
	current := root
	pending := splitPath(path[len(filepath.VolumeName(path)):])

	links := 0
	for len(pending) > 0 {
		component := pending[0]
		pending = pending[1:]

		switch component {
		case ".":
			continue
		case "..":
			if current != root {
				current = filepath.Dir(current)
			}
			continue
		}

		next := filepath.Join(current, component)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			current = next
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			current = next
			continue
		}

		links++
		if links > maxSymlinkDepth {
			return "", fmt.Errorf("too many symbolic links in %q", path)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			root = filepath.VolumeName(target) + string(filepath.Separator)
			current = root
			target = target[len(filepath.VolumeName(target)):]
		}
		pending = append(splitPath(target), pending...)
	}

	return current, nil
}

func splitPath(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == filepath.Separator })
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
