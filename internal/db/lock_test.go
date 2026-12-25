package db

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSharedLocksCoexist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	first, err := acquireLock(path, false, time.Second)
	if err != nil {
		t.Fatalf("first shared: %v", err)
	}
	defer func() { _ = first.Release() }()

	second, err := acquireLock(path, false, time.Second)
	if err != nil {
		t.Fatalf("second shared: %v", err)
	}
	defer func() { _ = second.Release() }()
}

func TestExclusiveLockExcludesEveryoneElse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	shared, err := acquireLock(path, false, time.Second)
	if err != nil {
		t.Fatalf("shared: %v", err)
	}
	if _, err := acquireLock(path, true, 100*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("exclusive while shared held: err = %v, want ErrBusy", err)
	}
	if err := shared.Release(); err != nil {
		t.Fatalf("release shared: %v", err)
	}

	exclusive, err := acquireLock(path, true, time.Second)
	if err != nil {
		t.Fatalf("exclusive after release: %v", err)
	}
	if _, err := acquireLock(path, false, 100*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("shared while exclusive held: err = %v, want ErrBusy", err)
	}
	if _, err := acquireLock(path, true, 100*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("second exclusive: err = %v, want ErrBusy", err)
	}
	if err := exclusive.Release(); err != nil {
		t.Fatalf("release exclusive: %v", err)
	}

	again, err := acquireLock(path, true, time.Second)
	if err != nil {
		t.Fatalf("exclusive after release: %v", err)
	}
	_ = again.Release()
}

func TestWaiterGetsTheLockOnceItIsReleased(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	held, err := acquireLock(path, true, time.Second)
	if err != nil {
		t.Fatalf("exclusive: %v", err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = held.Release()
	}()

	waiter, err := acquireLock(path, false, 5*time.Second)
	if err != nil {
		t.Fatalf("waiter should have got the lock after release: %v", err)
	}
	_ = waiter.Release()
}

func TestWriterLocksExcludeEachOtherButNotTheIndexLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	first, err := AcquireWriterLock(path)
	if err != nil {
		t.Fatalf("first writer: %v", err)
	}
	shared, err := acquireLock(path, false, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("shared index lock while a writer is held: %v", err)
	}
	_ = shared.Release()

	if _, err := acquireLockFile(path, ".writer.lock", true, 100*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("second writer: err = %v, want ErrBusy", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	second, err := AcquireWriterLock(path)
	if err != nil {
		t.Fatalf("writer after release: %v", err)
	}
	_ = second.Release()
}

func TestLocksFollowASymlinkToTheSameDatabase(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.db")
	alias := filepath.Join(dir, "alias.db")
	if err := os.WriteFile(real, nil, 0o644); err != nil {
		t.Fatalf("create database file: %v", err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	first, err := AcquireWriterLock(real)
	if err != nil {
		t.Fatalf("writer lock: %v", err)
	}
	defer func() { _ = first.Release() }()

	if _, err := acquireLockFile(alias, ".writer.lock", true, 100*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("writer lock through a symlink: err = %v, want ErrBusy", err)
	}
}

func TestResolveDBPathFollowsADanglingSymlinkToItsFutureTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "data", "real.db")
	alias := filepath.Join(dir, "alias.db")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	before, err := ResolveDBPath(alias)
	if err != nil {
		t.Fatalf("resolve dangling link: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("create target directory: %v", err)
	}
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatalf("create target: %v", err)
	}
	after, err := ResolveDBPath(alias)
	if err != nil {
		t.Fatalf("resolve link: %v", err)
	}
	if before != after {
		t.Fatalf("lock identity moved from %q to %q once the target existed", before, after)
	}
}

func TestResolveDBPathJoinsARelativeTargetToThePhysicalDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "physical", "sub"), 0o755); err != nil {
		t.Fatalf("create directories: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "physical", "sub"), filepath.Join(dir, "logical")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", "target.db"), filepath.Join(dir, "physical", "sub", "alias.db")); err != nil {
		t.Fatalf("create relative link: %v", err)
	}

	got, err := ResolveDBPath(filepath.Join(dir, "logical", "alias.db"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	if want = filepath.Join(want, "physical", "target.db"); got != want {
		t.Fatalf("resolved to %q, want %q", got, want)
	}
}

func TestResolveDBPathStepsOutOfALinkTargetDirectoryOnDotDot(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "physical", "sub"), 0o755); err != nil {
		t.Fatalf("create directories: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "physical", "sub"), filepath.Join(dir, "hop")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if err := os.Symlink("hop/../index.db", filepath.Join(dir, "alias.db")); err != nil {
		t.Fatalf("create link through a link: %v", err)
	}

	got, err := ResolveDBPath(filepath.Join(dir, "alias.db"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	if want = filepath.Join(want, "physical", "index.db"); got != want {
		t.Fatalf("resolved to %q, want %q: .. must apply to the link's physical directory", got, want)
	}
}

func TestResolveDBPathRejectsALinkLoop(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.db"), filepath.Join(dir, "b.db")
	if err := os.Symlink(b, a); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatalf("create loop: %v", err)
	}
	if _, err := ResolveDBPath(a); err == nil {
		t.Fatal("a link loop must be rejected, not followed forever")
	}
}

func TestResolveDBPathKeepsPlainAndMissingPaths(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}

	got, err := ResolveDBPath(filepath.Join(dir, "new", "sub", "..", "index.db"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if want := filepath.Join(real, "new", "index.db"); got != want {
		t.Fatalf("resolved to %q, want %q", got, want)
	}
}

func TestReleaseOnNilLockIsSafe(t *testing.T) {
	var lock *Lock
	if err := lock.Release(); err != nil {
		t.Fatalf("nil release: %v", err)
	}
}

func TestAcquireLockRejectsEmptyPath(t *testing.T) {
	if _, err := AcquireLock("  ", false); err == nil {
		t.Fatal("expected an error for an empty path")
	}
}

// TestLockAcrossProcesses re-runs the test binary as the other process: the lock
// must hold between processes, not just between handles in one process.
func TestLockAcrossProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	cmd := exec.Command(os.Args[0], "-test.run=TestLockHelperProcess")
	cmd.Env = append(os.Environ(), "DB_LOCK_HELPER_PATH="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})

	// The helper prints "locked" once it holds the exclusive lock.
	scanner := bufio.NewScanner(stdout)
	ready := make(chan bool, 1)
	go func() {
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == "locked" {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("helper exited without taking the lock")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("helper never took the lock")
	}

	if _, err := acquireLock(path, false, 150*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("shared while another process holds exclusive: err = %v, want ErrBusy", err)
	}

	_ = stdin.Close()
	_ = cmd.Wait()

	lock, err := acquireLock(path, true, 5*time.Second)
	if err != nil {
		t.Fatalf("lock after the other process exited: %v", err)
	}
	_ = lock.Release()
}

func TestLockHelperProcess(t *testing.T) {
	path := os.Getenv("DB_LOCK_HELPER_PATH")
	if path == "" {
		t.Skip("only runs as the helper for TestLockAcrossProcesses")
	}

	lock, err := acquireLock(path, true, time.Second)
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = lock.Release() }()

	_, _ = os.Stdout.WriteString("locked\n")
	// Hold the lock until the parent closes our stdin.
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
