package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gkoos/eris-connectors/acquire"
)

func write(t *testing.T, root string, rel string, content string) string {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func keys(listing acquire.Listing) []string {
	out := make([]string, 0, len(listing.Items))
	for _, item := range listing.Items {
		out = append(out, item.Key)
	}

	return out
}

func markdownOnly(name string) (int64, bool) {
	return 20, strings.HasSuffix(name, ".md")
}

func TestScanListsMatchingFilesInPathOrder(t *testing.T) {
	root := t.TempDir()
	write(t, root, "b.md", "b")
	write(t, root, "a/z.md", "z")
	write(t, root, "a/notes.txt", "ignored")
	write(t, root, ".hidden/x.md", "hidden dir")
	write(t, root, ".secret.md", "hidden file")

	listing, err := Scan(context.Background(), root, Options{Match: markdownOnly})
	if err != nil {
		t.Fatal(err)
	}

	if got := keys(listing); !slices.Equal(got, []string{"a/z.md", "b.md"}) {
		t.Fatalf("keys = %v", got)
	}
	if !listing.Complete() {
		t.Fatalf("gaps = %v", listing.Gaps)
	}
	if listing.Items[1].Size != 1 {
		t.Fatalf("size = %d", listing.Items[1].Size)
	}

	reader := openRoot(t, root)
	for _, item := range listing.Items {
		if _, err := reader.ReadFile(item.Key, 0); err != nil {
			t.Fatalf("a listed key must be readable: %v", err)
		}
	}
}

func TestScanAcceptsEveryFileWithoutMatch(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.bin", "x")

	listing, err := Scan(context.Background(), root, Options{})
	if err != nil || len(listing.Items) != 1 {
		t.Fatalf("listing = %+v, err = %v", listing, err)
	}
}

func TestScanReportsOversizedFilesAsSkipped(t *testing.T) {
	root := t.TempDir()
	write(t, root, "small.md", "ok")
	write(t, root, "big.md", strings.Repeat("x", 21))

	listing, err := Scan(context.Background(), root, Options{Match: markdownOnly})
	if err != nil {
		t.Fatal(err)
	}

	if got := keys(listing); !slices.Equal(got, []string{"small.md"}) {
		t.Fatalf("keys = %v", got)
	}
	if listing.Skipped[acquire.SkipTooLarge] != 1 {
		t.Fatalf("skipped = %v", listing.Skipped)
	}
}

func TestScanLeavesOutExcludedFilesAndDirectories(t *testing.T) {
	root := t.TempDir()
	write(t, root, "keep.md", "k")
	database := write(t, root, "index.db", "db")
	sidecar := write(t, root, "index.db-wal", "wal")
	write(t, root, "workspace/inner.md", "owned")

	listing, err := Scan(context.Background(), root, Options{
		Exclude: []string{database, sidecar, filepath.Join(root, "workspace")},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := keys(listing); !slices.Equal(got, []string{"keep.md"}) {
		t.Fatalf("keys = %v", got)
	}
}

func TestScanSkipsLinksWithoutFollowingThem(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "secret.md", "secret")
	root := t.TempDir()
	write(t, root, "real.md", "r")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	listing, err := Scan(context.Background(), root, Options{Match: markdownOnly})
	if err != nil {
		t.Fatal(err)
	}

	if got := keys(listing); !slices.Equal(got, []string{"real.md"}) {
		t.Fatalf("keys = %v", got)
	}
	if listing.Skipped[acquire.SkipLink] != 1 {
		t.Fatalf("skipped = %v", listing.Skipped)
	}
}

func TestScanSeparatesAnUnreachableRootFromAnEmptyOne(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	if _, err := Scan(context.Background(), missing, Options{}); !acquire.IsSourceError(err) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing root: %v", err)
	}

	file := write(t, t.TempDir(), "a.md", "a")
	if _, err := Scan(context.Background(), file, Options{}); !acquire.IsSourceError(err) {
		t.Fatalf("file root: %v", err)
	}

	listing, err := Scan(context.Background(), t.TempDir(), Options{Match: markdownOnly})
	if err != nil || len(listing.Items) != 0 || !listing.Complete() {
		t.Fatalf("empty root: listing = %+v, err = %v", listing, err)
	}
}

func TestScanRecordsAGapWhenADirectoryVanishesDuringTheWalk(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/one.md", "1")
	write(t, root, "b/two.md", "2")

	// Directory a is walked before b, so removing b while a is read makes b vanish.
	match := func(name string) (int64, bool) {
		if name == "one.md" {
			if err := os.RemoveAll(filepath.Join(root, "b")); err != nil {
				t.Error(err)
			}
		}

		return 0, true
	}

	listing, err := Scan(context.Background(), root, Options{Match: match})
	if err != nil {
		t.Fatal(err)
	}

	if listing.Complete() || !slices.Equal(listing.Gaps, []string{"b"}) {
		t.Fatalf("gaps = %v", listing.Gaps)
	}
	if got := keys(listing); !slices.Equal(got, []string{"a/one.md"}) {
		t.Fatalf("keys = %v", got)
	}
}

func TestScanFollowsARootGivenAsALink(t *testing.T) {
	target := t.TempDir()
	write(t, target, "a.md", "a")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	listing, err := Scan(context.Background(), link, Options{Match: markdownOnly})
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(listing); !slices.Equal(got, []string{"a.md"}) {
		t.Fatalf("keys = %v", got)
	}
}

func TestScanRefusesAnExcludedRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "a")
	write(t, root, "sub/b.md", "b")

	if _, err := Scan(context.Background(), root, Options{Exclude: []string{root}}); !acquire.IsSourceError(err) {
		t.Fatalf("root: %v", err)
	}
	if _, err := Scan(context.Background(), filepath.Join(root, "sub"), Options{Exclude: []string{root}}); !acquire.IsSourceError(err) {
		t.Fatalf("root below an excluded directory: %v", err)
	}
}

func TestScanRefusesARootExcludedThroughALink(t *testing.T) {
	target := t.TempDir()
	write(t, target, "a.md", "a")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := Scan(context.Background(), link, Options{Exclude: []string{link}}); !acquire.IsSourceError(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestScanReportsASourceErrorWhenTheRootVanishesAfterRejectedEntries(t *testing.T) {
	root := t.TempDir()
	write(t, root, "only.txt", "x")

	match := func(string) (int64, bool) {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}

		return 0, false
	}

	_, err := Scan(context.Background(), root, Options{Match: match})
	if !acquire.IsSourceError(err) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestScanSkipsNamesThatAreNotValidText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows stores names as UTF-16, so an invalid byte becomes a valid replacement character")
	}

	root := t.TempDir()
	write(t, root, "good.md", "g")
	if err := os.WriteFile(filepath.Join(root, "bad\xff.md"), []byte("b"), 0o600); err != nil {
		t.Skipf("file system rejects the name: %v", err)
	}

	listing, err := Scan(context.Background(), root, Options{})
	if err != nil {
		t.Fatal(err)
	}

	if got := keys(listing); !slices.Equal(got, []string{"good.md"}) {
		t.Fatalf("keys = %v", got)
	}
	if listing.Skipped[acquire.SkipBadName] != 1 {
		t.Fatalf("skipped = %v", listing.Skipped)
	}
}

func TestScanReportsASourceErrorWhenTheRootVanishesDuringTheWalk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows serves entry info from the directory read, so the vanish is not observable during the walk")
	}

	root := t.TempDir()
	write(t, root, "a.md", "a")
	write(t, root, "b.md", "b")

	match := func(name string) (int64, bool) {
		if name == "a.md" {
			if err := os.RemoveAll(root); err != nil {
				t.Error(err)
			}
		}

		return 0, true
	}

	_, err := Scan(context.Background(), root, Options{Match: match})
	if !acquire.IsSourceError(err) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestScanStopsOnACancelledContext(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.md", "a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Scan(ctx, root, Options{})
	if !acquire.IsSourceError(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func openRoot(t *testing.T, path string) *Root {
	t.Helper()

	root, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	return root
}

func TestReadFileReturnsContentByKey(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a/page.md", "hello")
	root := openRoot(t, dir)

	data, err := root.ReadFile("a/page.md", 0)
	if err != nil || string(data) != "hello" {
		t.Fatalf("data = %q, err = %v", data, err)
	}
}

func TestOpenReturnsAHandleAndItsSize(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.pdf", "hello")
	root := openRoot(t, dir)

	file, size, err := root.Open("a.pdf", 10)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(file)
	if err != nil || size != 5 || string(data) != "hello" {
		t.Fatalf("size = %d, data = %q, err = %v", size, data, err)
	}
}

func TestOpenClassifiesWhatItRefuses(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "big.pdf", strings.Repeat("x", 10))
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)

	if _, _, err := root.Open("big.pdf", 5); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	if _, _, err := root.Open("folder", 0); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("directory: %v", err)
	}
	if _, _, err := root.Open("gone.pdf", 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if _, _, err := root.Open("../x", 0); !errors.Is(err, ErrBadKey) {
		t.Fatalf("escape: %v", err)
	}
}

func TestReadFileHonoursTheLargestLimit(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", "hello")
	root := openRoot(t, dir)

	data, err := root.ReadFile("a.md", math.MaxInt64)
	if err != nil || string(data) != "hello" {
		t.Fatalf("data = %q, err = %v", data, err)
	}
}

func TestReadFileReportsScopedItemErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "big.md", strings.Repeat("x", 10))
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)

	cases := map[string]struct {
		key  string
		max  int64
		want error
	}{
		"vanished":  {key: "gone.md", want: fs.ErrNotExist},
		"too large": {key: "big.md", max: 5, want: ErrTooLarge},
		"directory": {key: "folder"},
		"parent":    {key: "../x.md", want: ErrBadKey},
		"absolute":  {key: "/etc/passwd", want: ErrBadKey},
		"empty":     {key: "", want: ErrBadKey},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := root.ReadFile(tc.key, tc.max)

			var itemErr *acquire.ItemError
			if !errors.As(err, &itemErr) || itemErr.Key != tc.key || acquire.IsSourceError(err) {
				t.Fatalf("err = %v", err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReadFileCannotFollowALinkOutOfTheRoot(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "secret.md", "secret")
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root := openRoot(t, dir)

	if data, err := root.ReadFile("link/secret.md", 0); err == nil {
		t.Fatalf("read %q through a link that leaves the root", data)
	}
}

func TestOpenFailsAsASourceError(t *testing.T) {
	_, err := Open(filepath.Join(t.TempDir(), "gone"))
	if !acquire.IsSourceError(err) {
		t.Fatalf("err = %v", err)
	}
}
