package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/eris/internal/db"
	"github.com/gkoos/eris/internal/embedding"
	"github.com/gkoos/eris/internal/embedding/embeddingtest"
	"github.com/gkoos/eris/internal/indexer"
)

// stagedFolderFixture seeds a live index of two folders and returns the folders, the
// index path and its sources.
func stagedFolderFixture(t *testing.T) (a string, b string, dbPath string, sources []indexer.Source) {
	t.Helper()

	a = writeNotesFolder(t, map[string]string{"a.md": "# A\n\nalpha original words"})
	b = writeNotesFolder(t, map[string]string{"b.md": "# B\n\nbravo original words"})
	dbPath = filepath.Join(t.TempDir(), "index.db")
	sources = []indexer.Source{
		{ID: "a", Type: indexer.TypeFolder, Folder: a},
		{ID: "b", Type: indexer.TypeFolder, Folder: b},
	}
	if _, err := Index(context.Background(), IndexRequest{Sources: sources, DBPath: dbPath, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("seed index: %v", err)
	}

	return a, b, dbPath, sources
}

func TestStagedRebuildPublishesOneSourceAtATime(t *testing.T) {
	ctx := context.Background()
	a, b, dbPath, sources := stagedFolderFixture(t)
	provider := embeddingtest.New(8)
	beforeA := snapshotSource(t, dbPath, "a", "alpha", "changed")
	beforeB := snapshotSource(t, dbPath, "b", "bravo")

	// Both sources change while the live index keeps the earlier text.
	if err := os.WriteFile(filepath.Join(a, "a.md"), []byte("# A\n\nalpha changed words"), 0o644); err != nil {
		t.Fatalf("change a: %v", err)
	}
	if err := os.WriteFile(filepath.Join(b, "b.md"), []byte("# B\n\nbravo changed words"), 0o644); err != nil {
		t.Fatalf("change b: %v", err)
	}

	init, err := InitRebuild(ctx, dbPath)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if init.Replaced || init.DBPath != dbPath {
		t.Fatalf("init = %+v, want a fresh replacement for %s", init, dbPath)
	}
	stagedPath, err := db.StagedPath(dbPath)
	if err != nil {
		t.Fatalf("staged path: %v", err)
	}
	if _, err := os.Stat(stagedPath); err != nil {
		t.Fatalf("the replacement was not created: %v", err)
	}
	if countResults(t, dbPath, "changed") != 0 {
		t.Fatal("initialising must not touch the live index")
	}

	first, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-a"})
	if err != nil {
		t.Fatalf("staged a: %v", err)
	}
	if !first.Staged || !first.Scoped || first.Rebuild || first.Incremental {
		t.Fatalf("staged = %v, scoped = %v, rebuild = %v, incremental = %v, want a staged scoped run", first.Staged, first.Scoped, first.Rebuild, first.Incremental)
	}
	if len(first.Sources) != 1 || first.Sources[0].AttemptID != "attempt-a" || first.Sources[0].Outcome != db.OutcomeSuccess {
		t.Fatalf("staged result = %+v, want the committed attempt for a", first.Sources)
	}
	if countResults(t, dbPath, "changed") != 0 {
		t.Fatal("staging one source must not touch the live index")
	}
	requireSnapshotsEqual(t, "live a after staging", beforeA, snapshotSource(t, dbPath, "a", "alpha", "changed"))
	requireSnapshotsEqual(t, "live b after staging", beforeB, snapshotSource(t, dbPath, "b", "bravo"))

	second, err := Index(ctx, IndexRequest{Sources: sources[1:], DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-b"})
	if err != nil {
		t.Fatalf("staged b: %v", err)
	}
	if len(second.Sources) != 1 || second.Sources[0].AttemptID != "attempt-b" {
		t.Fatalf("staged result = %+v, want the committed attempt for b", second.Sources)
	}

	publish, err := PublishRebuild(ctx, dbPath, sources)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if len(publish.Sources) != 2 || publish.Sources[0] != "a" || publish.Sources[1] != "b" {
		t.Fatalf("published sources = %v, want [a b]", publish.Sources)
	}
	if countResults(t, dbPath, "changed") != 2 || countResults(t, dbPath, "original") != 0 {
		t.Fatal("publishing must switch in the replacement with both updated sources")
	}
	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Fatalf("the replacement must be gone after publishing, got %v", err)
	}
	if state := sourceStateOf(t, dbPath, "a"); state.AttemptID != "attempt-a" || state.Outcome != db.OutcomeSuccess {
		t.Fatalf("state of a = %+v, want its staged attempt", state)
	}
	if state := sourceStateOf(t, dbPath, "b"); state.AttemptID != "attempt-b" || state.Outcome != db.OutcomeSuccess {
		t.Fatalf("state of b = %+v, want its staged attempt", state)
	}
}

func TestPublishRefusesAnIncompleteStagedRebuild(t *testing.T) {
	ctx := context.Background()
	a, _, dbPath, sources := stagedFolderFixture(t)
	provider := embeddingtest.New(8)
	if err := os.WriteFile(filepath.Join(a, "a.md"), []byte("# A\n\nalpha changed words"), 0o644); err != nil {
		t.Fatalf("change a: %v", err)
	}
	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-a"}); err != nil {
		t.Fatalf("staged a: %v", err)
	}

	if _, err := PublishRebuild(ctx, dbPath, sources); err == nil || !strings.Contains(err.Error(), "incomplete") || !strings.Contains(err.Error(), "b") {
		t.Fatalf("publish error = %v, want the incomplete source named", err)
	}
	if countResults(t, dbPath, "changed") != 0 || countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("a refused publish must leave the live index as it was")
	}
	stagedPath, _ := db.StagedPath(dbPath)
	if _, err := os.Stat(stagedPath); err != nil {
		t.Fatalf("a refused publish must keep the replacement: %v", err)
	}

	if _, err := Index(ctx, IndexRequest{Sources: sources[1:], DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-b"}); err != nil {
		t.Fatalf("staged b: %v", err)
	}
	if _, err := PublishRebuild(ctx, dbPath, sources); err != nil {
		t.Fatalf("publish after filling both sources: %v", err)
	}
	if countResults(t, dbPath, "changed") != 1 {
		t.Fatal("the completed replacement must be live")
	}
}

func TestStagedRebuildRefusesAMixedEmbeddingIdentity(t *testing.T) {
	ctx := context.Background()
	_, _, dbPath, sources := stagedFolderFixture(t)
	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Staged: true, Provider: embeddingtest.New(8), AttemptID: "attempt-a"}); err != nil {
		t.Fatalf("staged a: %v", err)
	}
	other := embeddingtest.NewWithCaps("stub:other", 8, embedding.Caps{Semantic: true})
	if _, err := Index(ctx, IndexRequest{Sources: sources[1:], DBPath: dbPath, Staged: true, Provider: other, AttemptID: "attempt-b"}); err == nil || !strings.Contains(err.Error(), "embedding identities") {
		t.Fatalf("staged b error = %v, want the mixed identity refused", err)
	}
	if countResults(t, dbPath, "bravo") != 1 || countResults(t, dbPath, "alpha") != 1 {
		t.Fatal("the live index must keep both sources")
	}
	if _, err := PublishRebuild(ctx, dbPath, sources); err == nil {
		t.Fatal("a replacement missing a source must not publish")
	}
}

func TestOrdinaryRunsRefuseWhileARebuildIsStaged(t *testing.T) {
	ctx := context.Background()
	_, _, dbPath, sources := stagedFolderFixture(t)
	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}

	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Scoped: true, Provider: embeddingtest.New(8)}); err == nil || !strings.Contains(err.Error(), "staged") {
		t.Fatalf("ordinary index error = %v, want the staged rebuild named", err)
	}
	if _, err := RemoveSource(ctx, dbPath, "a"); err == nil || !strings.Contains(err.Error(), "staged") {
		t.Fatalf("remove source error = %v, want the staged rebuild named", err)
	}

	// A one-shot rebuild takes over: it clears the replacement and publishes its own.
	if _, err := Index(ctx, IndexRequest{Sources: sources, DBPath: dbPath, Rebuild: true, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("one-shot rebuild: %v", err)
	}
	stagedPath, _ := db.StagedPath(dbPath)
	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Fatalf("the one-shot rebuild must leave no replacement, got %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Scoped: true, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("ordinary scoped index after the rebuild: %v", err)
	}
}

func TestDiscardRebuildRemovesTheReplacement(t *testing.T) {
	ctx := context.Background()
	_, _, dbPath, sources := stagedFolderFixture(t)
	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Staged: true, Provider: embeddingtest.New(8)}); err == nil || !strings.Contains(err.Error(), "rebuild-init") {
		t.Fatalf("staged run without a replacement = %v, want guidance to run --rebuild-init", err)
	}
	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}

	first, err := DiscardRebuild(ctx, dbPath)
	if err != nil || !first.Discarded {
		t.Fatalf("discard = %+v, %v, want a replacement discarded", first, err)
	}
	stagedPath, _ := db.StagedPath(dbPath)
	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Fatalf("the replacement must be gone, got %v", err)
	}
	second, err := DiscardRebuild(ctx, dbPath)
	if err != nil || second.Discarded {
		t.Fatalf("second discard = %+v, %v, want nothing to do", second, err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: sources[:1], DBPath: dbPath, Scoped: true, Provider: embeddingtest.New(8)}); err != nil {
		t.Fatalf("ordinary run after discarding: %v", err)
	}
	again, err := InitRebuild(ctx, dbPath)
	if err != nil || again.Replaced {
		t.Fatalf("init after a discard = %+v, %v, want a fresh replacement", again, err)
	}
	if replaced, err := InitRebuild(ctx, dbPath); err != nil || !replaced.Replaced {
		t.Fatalf("second init = %+v, %v, want the earlier replacement reported", replaced, err)
	}
}

func TestStagedRebuildCarriesARetainedLocalItem(t *testing.T) {
	registerStubFormat(t)
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"keep.stub": "Page 1|alpha words", "note.md": "# Note\n\ncharlie words"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	source := indexer.Source{ID: "docs", Type: indexer.TypeFolder, Folder: root}
	provider := embeddingtest.New(8)
	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{source}, DBPath: dbPath, Provider: provider}); err != nil {
		t.Fatalf("seed index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "keep.stub"), []byte("ENCRYPTED"), 0o644); err != nil {
		t.Fatalf("make the stub unreadable: %v", err)
	}
	// A changed modification time keeps a second staged run from taking the unchanged fast path.
	setModTime(t, filepath.Join(root, "keep.stub"), time.Minute)

	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	resp, err := Index(ctx, IndexRequest{Sources: []indexer.Source{source}, DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-docs"})
	if err != nil {
		t.Fatalf("staged docs: %v", err)
	}
	if len(resp.Sources) != 1 || resp.Sources[0].UnreadableFiles != 1 {
		t.Fatalf("staged result = %+v, want the encrypted item reported", resp.Sources)
	}
	// Staging the same source again keeps the earlier retained copy instead of failing.
	again, err := Index(ctx, IndexRequest{Sources: []indexer.Source{source}, DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-docs-2"})
	if err != nil {
		t.Fatalf("second staged docs: %v", err)
	}
	if len(again.Sources) != 1 || again.Sources[0].UnreadableFiles != 1 {
		t.Fatalf("second staged result = %+v, want the encrypted item reported", again.Sources)
	}
	if _, err := PublishRebuild(ctx, dbPath, []indexer.Source{source}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "charlie") != 1 {
		t.Fatal("the published replacement must keep the unreadable item's text and the readable sibling")
	}
}

func TestStagedRebuildChangesASourceType(t *testing.T) {
	ctx := context.Background()
	root := writeNotesFolder(t, map[string]string{"a.md": "# A\n\nalpha words", "extra.md": "# Extra\n\ncharlie words"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	provider := embeddingtest.New(8)
	folder := indexer.Source{ID: "docs", Type: indexer.TypeFolder, Folder: root}
	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{folder}, DBPath: dbPath, Provider: provider}); err != nil {
		t.Fatalf("seed index: %v", err)
	}
	file := indexer.Source{ID: "docs", Type: indexer.TypeFile, Folder: filepath.Join(root, "a.md")}

	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{file}, DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-file"}); err != nil {
		t.Fatalf("staged file source: %v", err)
	}
	if _, err := PublishRebuild(ctx, dbPath, []indexer.Source{file}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if state := sourceStateOf(t, dbPath, "docs"); state.Type != indexer.TypeFile {
		t.Fatalf("state type = %q, want file", state.Type)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "charlie") != 0 {
		t.Fatal("the published replacement must hold only the configured single file")
	}
}

func TestPublishRefusesAStagedSourceWhoseTypeChanged(t *testing.T) {
	ctx := context.Background()
	_, _, dbPath, sources := stagedFolderFixture(t)
	provider := embeddingtest.New(8)
	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	for i, source := range sources {
		if _, err := Index(ctx, IndexRequest{Sources: []indexer.Source{source}, DBPath: dbPath, Staged: true, Provider: provider, AttemptID: "attempt-" + string(rune('a'+i))}); err != nil {
			t.Fatalf("staged %s: %v", source.ID, err)
		}
	}

	// The configuration now calls "a" a single file, while its staged result was read as a
	// folder: publishing must refuse and leave the replacement exactly as it was.
	changed := []indexer.Source{{ID: "a", Type: indexer.TypeFile, Folder: filepath.Join(sources[0].Folder, "a.md")}, sources[1]}
	if _, err := PublishRebuild(ctx, dbPath, changed); err == nil || !strings.Contains(err.Error(), "staged as folder") || !strings.Contains(err.Error(), "configured as file") {
		t.Fatalf("publish error = %v, want the type mismatch named", err)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "bravo") != 1 {
		t.Fatal("a refused publish must leave the live index as it was")
	}
	stagedPath, _ := db.StagedPath(dbPath)
	if _, err := os.Stat(stagedPath); err != nil {
		t.Fatalf("a refused publish must keep the replacement: %v", err)
	}

	// The replacement was not touched, so publishing it with the original configuration
	// still works.
	if _, err := PublishRebuild(ctx, dbPath, sources); err != nil {
		t.Fatalf("publish with the original sources: %v", err)
	}
	if countResults(t, dbPath, "alpha") != 1 || countResults(t, dbPath, "bravo") != 1 {
		t.Fatal("the untouched replacement must publish both sources")
	}
}

func TestStagedRebuildReadsAGitHubSourceAtItsNewCommit(t *testing.T) {
	ctx := context.Background()
	api := newFakeGitHub(t)
	api.publish("main", "c1", map[string]string{"docs/a.md": "# A\n\nalpha first"})
	dbPath := filepath.Join(t.TempDir(), "index.db")
	sources := githubSources("gh")
	provider := embeddingtest.New(8)
	if _, err := indexGitHub(t, api, sources, dbPath, func(r *IndexRequest) { r.Provider = provider }); err != nil {
		t.Fatalf("seed index: %v", err)
	}

	// The branch moves: the staged rebuild reads the whole tree at the new commit, even
	// though the live index already holds the old one.
	api.publish("main", "c2", map[string]string{
		"docs/a.md": "# A\n\nalpha changed",
		"docs/b.md": "# B\n\nbravo added",
	})
	if _, err := InitRebuild(ctx, dbPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	resp, err := indexGitHub(t, api, sources, dbPath, func(r *IndexRequest) {
		r.Provider = provider
		r.Staged = true
		r.AttemptID = "attempt-gh"
	})
	if err != nil {
		t.Fatalf("staged github: %v", err)
	}
	if len(resp.Sources) != 1 || resp.Sources[0].CommitSHA != "c2" || resp.PageCount != 2 {
		t.Fatalf("staged result = %+v (pages %d), want both files at c2", resp.Sources, resp.PageCount)
	}
	if countResults(t, dbPath, "changed") != 0 {
		t.Fatal("staging must not touch the live index")
	}

	if _, err := PublishRebuild(ctx, dbPath, sources); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if countResults(t, dbPath, "changed") != 1 || countResults(t, dbPath, "bravo") != 1 {
		t.Fatal("the published replacement must hold both files at the new commit")
	}
	if state := sourceStateOf(t, dbPath, "gh"); state.CommitSHA != "c2" || state.AttemptID != "attempt-gh" {
		t.Fatalf("state = %+v, want the checkpoint and attempt of the staged run", state)
	}
}
