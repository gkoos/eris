package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// skipIfPermissionsAreNotEnforced skips a test that relies on a file mode denying access:
// Windows ignores the mode bits, and root reads whatever it likes.
func skipIfPermissionsAreNotEnforced(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions are not enforced here")
	}
}

func TestScanFilesFailsOnAnUnreadableSubfolderInsteadOfListingLess(t *testing.T) {
	skipIfPermissionsAreNotEnforced(t)

	root := t.TempDir()
	writeSourceFile(t, root, "kept.md", "# Kept")
	writeSourceFile(t, root, "locked/inside.md", "# Inside")
	if err := os.Chmod(filepath.Join(root, "locked"), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "locked"), 0o755) })

	// A listing without locked/inside.md would make the index delete that document.
	if _, _, _, err := scanFiles(root, nil); err == nil {
		t.Fatal("an unreadable subfolder must stop the scan, not shrink the listing")
	}
}

func TestLoadFilesKeepsAFileThatCannotBeReadInsteadOfFailingTheRun(t *testing.T) {
	skipIfPermissionsAreNotEnforced(t)

	root := t.TempDir()
	writeSourceFile(t, root, "kept.md", "# Kept")
	locked := writeSourceFile(t, root, "locked.md", "# Locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })

	corpus, err := LoadSource(Source{ID: "notes", Type: TypeFolder, Folder: root}, 0, 0)
	if err != nil {
		t.Fatalf("one unreadable file must not stop the run: %v", err)
	}
	if len(corpus.Documents) != 1 || fmt.Sprint(corpus.Retained) != "[notes/locked.md]" {
		t.Fatalf("documents = %d, retained = %v, want the readable file indexed and the locked one retained", len(corpus.Documents), corpus.Retained)
	}
	if corpus.SkipReasons["unreadable"] != 1 {
		t.Fatalf("skip reasons = %v, want the locked file counted as unreadable", corpus.SkipReasons)
	}
}

func TestLoadFilesFailsWhenEveryFileIsOversized(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "huge.md", strings.Repeat("a", maxFileSize+1))

	_, err := LoadSource(Source{ID: "notes", Type: TypeFolder, Folder: root}, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "no indexable files") {
		t.Fatalf("err = %v, want a folder of only oversized files rejected, not cleared", err)
	}
}

func TestLoadFilesFailsWhenNothingIsIndexable(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "empty.md", "")
	writeSourceFile(t, root, "binary.txt", "a\x00b")

	// The preflight sees two text files and passes; the read finds nothing to index.
	if _, err := PreflightFiles(root); err != nil {
		t.Fatalf("preflight: %v", err)
	}
	_, err := LoadSource(Source{ID: "notes", Type: TypeFolder, Folder: root}, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "no indexable files") {
		t.Fatalf("err = %v, want a corpus with no documents rejected", err)
	}
}
