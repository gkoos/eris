package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// StagedPath is where a rebuild builds the replacement for the index at dbPath. It sits
// beside the live file so the final rename stays on one volume.
func StagedPath(dbPath string) (string, error) {
	absPath, err := filepath.Abs(strings.TrimSpace(dbPath))
	if err != nil {
		return "", fmt.Errorf("resolve db path %q: %w", dbPath, err)
	}

	return absPath + ".rebuild", nil
}

// OwnedPaths lists every file the index at dbPath keeps on disk: the database and its
// write-ahead log and shared-memory sidecars, the replacement a rebuild stages beside it, and
// the lock files. A source folder that holds them must not read them as documents.
func OwnedPaths(dbPath string) ([]string, error) {
	staged, err := StagedPath(dbPath)
	if err != nil {
		return nil, err
	}
	live := strings.TrimSuffix(staged, ".rebuild")

	return []string{
		live, live + "-wal", live + "-shm",
		staged, staged + "-wal", staged + "-shm",
		live + ".lock", live + ".writer.lock",
	}, nil
}

// DocumentIDsUnder returns the ids of the documents a source holds whose local path is one of
// paths or lies below one. A path of "." covers the whole source.
func DocumentIDsUnder(ctx context.Context, database Executor, sourceID string, paths []string) ([]string, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}
	if len(paths) == 0 {
		return nil, nil
	}

	rows, err := database.QueryContext(ctx, `SELECT id, local_path FROM documents WHERE source_id = ? ORDER BY id`, sourceID)
	if err != nil {
		return nil, fmt.Errorf("list documents of source %q: %w", sourceID, err)
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id, localPath string
		if err := rows.Scan(&id, &localPath); err != nil {
			return nil, fmt.Errorf("read document of source %q: %w", sourceID, err)
		}
		for _, candidate := range paths {
			if candidate == "." || localPath == candidate || strings.HasPrefix(localPath, candidate+"/") {
				ids = append(ids, id)
				break
			}
		}
	}

	return ids, rows.Err()
}

// LiveDocumentIDsUnder returns the ids the index at livePath holds for a source at or below the
// given paths. An index that is absent, unreadable or written by another schema version holds
// nothing that can be kept, as with CopyRetainedDocuments, and gives none. Any other failure,
// such as a lock or I/O error, is returned: carrying on would delete what it could not see.
func LiveDocumentIDsUnder(ctx context.Context, livePath string, sourceID string, paths []string) ([]string, error) {
	absPath, err := filepath.Abs(strings.TrimSpace(livePath))
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", livePath, err)
	}
	if _, err := os.Stat(absPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read live index: %w", err)
	}
	live, err := Open(absPath)
	if err != nil {
		if isUnreadableDatabase(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open live index: %w", err)
	}
	defer func() { _ = live.Close() }()

	var version int
	if err := live.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		if isUnreadableDatabase(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read live index version: %w", err)
	}
	if version != schemaVersion {
		return nil, nil
	}

	return DocumentIDsUnder(ctx, live, sourceID, paths)
}

// RemoveDatabaseFiles deletes a database file and its write-ahead log and shared-memory
// sidecars. Missing files are not an error.
func RemoveDatabaseFiles(path string) error {
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", name, err)
		}
	}

	return nil
}

// CopyRetainedDocuments carries the documents with the given ids, with their sections,
// chunks, full-text rows and vectors named embeddingName, from the live index at livePath
// into dst. A rebuild uses it for items that could not be read this time: a missing
// result is not evidence of deletion, so their last indexed version is kept. A document
// dst already holds is left as it is, so a staged source can be refreshed more than once.
// It returns how many documents were copied. A live index that is absent, unreadable or
// written by another schema version holds nothing that can be carried over, and copies none.
func CopyRetainedDocuments(ctx context.Context, dst *sql.DB, livePath string, ids []string, embeddingName string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	absPath, err := filepath.Abs(strings.TrimSpace(livePath))
	if err != nil {
		return 0, fmt.Errorf("resolve db path %q: %w", livePath, err)
	}
	if _, err := os.Stat(absPath); err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read live index: %w", err)
	}

	conn, err := dst.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("open copy connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS live`, absPath); err != nil {
		if isUnreadableDatabase(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("attach live index: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE live`) }()

	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA live.user_version`).Scan(&version); err != nil {
		if isUnreadableDatabase(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read live index version: %w", err)
	}
	if version != schemaVersion {
		return 0, nil
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin copy: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE retained_ids (id TEXT PRIMARY KEY)`); err != nil {
		return 0, fmt.Errorf("stage retained ids: %w", err)
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO temp.retained_ids(id) VALUES(?)`, id); err != nil {
			return 0, fmt.Errorf("stage retained id: %w", err)
		}
	}

	// A document the replacement already holds is left as it is: a staged source refreshed
	// again retains the complete copy an earlier run staged.
	if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE copied_ids (id TEXT PRIMARY KEY)`); err != nil {
		return 0, fmt.Errorf("stage copied ids: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO temp.copied_ids(id) SELECT id FROM temp.retained_ids WHERE id NOT IN (SELECT id FROM main.documents)`); err != nil {
		return 0, fmt.Errorf("select retained ids to copy: %w", err)
	}

	const copiedChunks = `SELECT id FROM live.chunks WHERE document_id IN (SELECT id FROM temp.copied_ids)`
	copied, err := execCount(ctx, tx, `INSERT INTO main.documents SELECT * FROM live.documents WHERE id IN (SELECT id FROM temp.copied_ids)`)
	if err != nil {
		return 0, fmt.Errorf("copy retained documents: %w", err)
	}
	statements := []struct {
		name  string
		query string
		args  []any
	}{
		{"sections", `INSERT INTO main.sections SELECT * FROM live.sections WHERE document_id IN (SELECT id FROM temp.copied_ids)`, nil},
		{"chunks", `INSERT INTO main.chunks SELECT * FROM live.chunks WHERE document_id IN (SELECT id FROM temp.copied_ids)`, nil},
		{"full-text rows", `INSERT INTO main.chunks_fts(chunk_id, text, title, section) SELECT chunk_id, text, title, section FROM live.chunks_fts WHERE chunk_id IN (` + copiedChunks + `)`, nil},
		{"vectors", `INSERT INTO main.embeddings SELECT * FROM live.embeddings WHERE name = ? AND chunk_id IN (` + copiedChunks + `)`, []any{embeddingName}},
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
			return 0, fmt.Errorf("copy retained %s: %w", statement.name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE temp.copied_ids`); err != nil {
		return 0, fmt.Errorf("clear copied ids: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE temp.retained_ids`); err != nil {
		return 0, fmt.Errorf("clear retained ids: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit copy: %w", err)
	}

	return copied, nil
}

// checkpointLive moves every committed row of the live index out of its write-ahead log
// into the main file. It returns nil for an index SQLite cannot read as a database, and an
// error for anything else that stops the checkpoint, such as a permission or I/O failure.
func checkpointLive(path string) error {
	live, err := Open(path)
	if err != nil {
		if isUnreadableDatabase(err) {
			return nil
		}
		return err
	}
	defer func() { _ = live.Close() }()

	var busy, logFrames, checkpointed int
	if err := live.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		if isUnreadableDatabase(err) {
			return nil
		}
		return err
	}
	if busy != 0 {
		return fmt.Errorf("another connection blocked the checkpoint")
	}

	return nil
}

func isUnreadableDatabase(err error) bool {
	message := err.Error()

	return strings.Contains(message, "not a database") || strings.Contains(message, "malformed")
}

func execCount(ctx context.Context, tx *sql.Tx, query string) (int, error) {
	result, err := tx.ExecContext(ctx, query)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()

	return int(affected), err
}

// ReplaceDatabase makes the staged database the live one. Both must be closed and the
// caller must hold the exclusive index lock. The live index is checkpointed first, and the
// swap is refused if that does not complete: committed rows can exist only in the
// write-ahead log, and deleting it would lose them if the swap then failed. An index that
// SQLite reports as not a database or malformed has nothing worth saving and is replaced
// anyway. The live sidecars are then removed, since a log left beside the new file could
// replay old pages into it, and the staged file takes its place in a single rename.
func ReplaceDatabase(livePath string, stagedPath string) error {
	absLive, err := filepath.Abs(strings.TrimSpace(livePath))
	if err != nil {
		return fmt.Errorf("resolve db path %q: %w", livePath, err)
	}

	if _, err := os.Stat(absLive); err == nil {
		if err := checkpointLive(absLive); err != nil {
			return fmt.Errorf("checkpoint live index: %w", err)
		}
	}

	for _, sidecar := range []string{"-wal", "-shm"} {
		info, err := os.Stat(stagedPath + sidecar)
		if err == nil && info.Size() > 0 {
			return fmt.Errorf("staged index still has unwritten changes in %s", stagedPath+sidecar)
		}
		if err := os.Remove(stagedPath + sidecar); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove staged sidecar: %w", err)
		}
		if err := os.Remove(absLive + sidecar); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove live sidecar: %w", err)
		}
	}

	if err := os.Rename(stagedPath, absLive); err != nil {
		return fmt.Errorf("replace index: %w", err)
	}

	return nil
}

// RemoveDocumentsOfOtherSources deletes every document whose source is not in sourceIDs,
// with its sections, chunks, full-text rows and vectors, in the caller's transaction. A
// staged rebuild uses it at publish to drop sources the configuration no longer holds.
func RemoveDocumentsOfOtherSources(ctx context.Context, database Executor, sourceIDs []string) (int64, error) {
	if isNilHandle(database) {
		return 0, fmt.Errorf("database is nil")
	}
	if len(sourceIDs) == 0 {
		return 0, fmt.Errorf("at least one source id is required")
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(sourceIDs)), ",")
	args := make([]any, 0, len(sourceIDs))
	for _, id := range sourceIDs {
		args = append(args, strings.TrimSpace(id))
	}

	var deleted int64
	err := withTransaction(ctx, database, func(tx *sql.Tx) error {
		var err error
		deleted, err = deleteDocumentsInTx(ctx, tx, "source_id NOT IN ("+placeholders+")", args...)

		return err
	})

	return deleted, err
}
