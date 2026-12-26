package indexer

import (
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
	if _, _, err := scanFiles(root, nil); err == nil {
		t.Fatal("an unreadable subfolder must stop the scan, not shrink the listing")
	}
}

func TestLoadFilesFailsOnAnUnreadableFileInsteadOfDroppingItsDocument(t *testing.T) {
	skipIfPermissionsAreNotEnforced(t)

	root := t.TempDir()
	writeSourceFile(t, root, "kept.md", "# Kept")
	locked := writeSourceFile(t, root, "locked.md", "# Locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })

	_, err := LoadSource(Source{ID: "notes", Type: TypeFolder, Folder: root}, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "locked.md") {
		t.Fatalf("err = %v, want a failure naming the unreadable file", err)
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
