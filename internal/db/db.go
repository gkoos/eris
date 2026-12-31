package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

const initSchemaSQL = `
CREATE TABLE IF NOT EXISTS runs (
  id TEXT PRIMARY KEY,
  started_at TEXT NOT NULL,
  completed_at TEXT,
  mode TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS documents (
  id TEXT PRIMARY KEY,
  external_id TEXT NOT NULL,
  source_id TEXT NOT NULL DEFAULT '',
  source_type TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  local_path TEXT NOT NULL,
  container_key TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL DEFAULT '',
  canonical_url TEXT NOT NULL DEFAULT '',
  host TEXT NOT NULL DEFAULT '',
  last_modified_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT '',
  parent_id TEXT NOT NULL DEFAULT '',
  created_by_name TEXT NOT NULL DEFAULT '',
  modified_by_name TEXT NOT NULL DEFAULT '',
  attachment_count INTEGER NOT NULL DEFAULT 0,
  comment_count INTEGER NOT NULL DEFAULT 0,
  revision TEXT NOT NULL DEFAULT '',
  attributes_json TEXT NOT NULL DEFAULT '{}',
  partial INTEGER NOT NULL DEFAULT 0,
  content_hash TEXT NOT NULL,
  metadata_hash TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sections (
  document_id TEXT NOT NULL,
  section_index INTEGER NOT NULL,
  breadcrumb TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL,
  PRIMARY KEY (document_id, section_index),
  FOREIGN KEY(document_id) REFERENCES documents(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS chunks (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL,
  chunk_index INTEGER NOT NULL,
  text TEXT NOT NULL,
  chunk_hash TEXT NOT NULL,
  section TEXT NOT NULL DEFAULT '',
  section_index INTEGER NOT NULL,
  updated_at TEXT NOT NULL,
  FOREIGN KEY(document_id) REFERENCES documents(id) ON DELETE CASCADE,
  FOREIGN KEY(document_id, section_index) REFERENCES sections(document_id, section_index) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS embeddings (
  chunk_id TEXT NOT NULL,
  name TEXT NOT NULL,
  dimension INTEGER NOT NULL,
  vector BLOB NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (chunk_id, name),
  FOREIGN KEY(chunk_id) REFERENCES chunks(id) ON DELETE CASCADE
);

CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
  chunk_id UNINDEXED,
  text,
  title,
  section
);

CREATE TABLE IF NOT EXISTS embedding_runs (
  run_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  dimension INTEGER NOT NULL,
  capability TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  FOREIGN KEY(run_id) REFERENCES runs(id) ON DELETE CASCADE
);

-- source_state is the latest committed result of each source, written in the same
-- transaction as the changes it describes. It has no foreign key to documents, so it
-- survives a source with zero indexed documents.
CREATE TABLE IF NOT EXISTS source_state (
  source_id TEXT PRIMARY KEY,
  source_type TEXT NOT NULL,
  run_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  indexed_at TEXT NOT NULL,
  completed_at TEXT NOT NULL,
  outcome TEXT NOT NULL,
  warnings TEXT NOT NULL DEFAULT '[]',
  commit_sha TEXT NOT NULL DEFAULT '',
  has_failures INTEGER NOT NULL DEFAULT 0,
  has_crawl INTEGER NOT NULL DEFAULT 0,
  crawl_started_at TEXT NOT NULL DEFAULT '',
  crawl_completed_at TEXT NOT NULL DEFAULT '',
  crawl_succeeded_at TEXT NOT NULL DEFAULT '',
  crawl_mode TEXT NOT NULL DEFAULT '',
  seed_count INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_documents_container_key ON documents(container_key);
CREATE INDEX IF NOT EXISTS idx_documents_source_id ON documents(source_id);
CREATE INDEX IF NOT EXISTS idx_documents_external_id ON documents(external_id);
CREATE INDEX IF NOT EXISTS idx_documents_last_modified_at ON documents(last_modified_at);
CREATE INDEX IF NOT EXISTS idx_documents_host ON documents(host);
CREATE INDEX IF NOT EXISTS idx_documents_created_by_name ON documents(created_by_name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_documents_modified_by_name ON documents(modified_by_name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_chunks_document_section ON chunks(document_id, section_index);
`

// candidateColumns is the projection both search paths scan into a Candidate. It is
// paired with scanCandidate, so the two stay in step. The connector attributes travel with
// every candidate so the metadata output and the crawl priors read them without a second
// query.
const candidateColumns = `c.id, c.document_id, d.external_id, d.title, d.local_path, d.container_key, d.source_url,
d.last_modified_at, c.text, c.chunk_index, d.host, d.canonical_url, d.created_by_name,
d.modified_by_name, d.attachment_count, d.comment_count, d.source_id, d.source_type, d.revision,
d.created_at, d.parent_id, d.attributes_json, c.section, c.section_index`

// documentColumns lists the writable document columns of a row, in the order
// documentValues binds them. One list keeps the insert and the two update
// statements from drifting apart.
const documentColumns = `external_id, title, local_path, container_key, source_url, canonical_url, host,
last_modified_at, created_at, parent_id, created_by_name, modified_by_name,
attachment_count, comment_count, revision, attributes_json, source_id, source_type, partial`

// schemaVersion identifies the schema this build writes. A database stamped with
// another version is refused rather than upgraded in place: rebuilding from the
// crawler output is deterministic, costs no embedding calls for unchanged text, and
// is the only path that populates every column.
const schemaVersion = 5

// rebuildHint is the command that fixes every schema mismatch.
const rebuildHint = "eris index <folder> --rebuild"

// ftsBM25Weights weights the chunks_fts columns for ranking. The first entry
// belongs to the UNINDEXED chunk_id column and is ignored by SQLite: chunk text
// keeps the baseline, a title match counts four times as much, and the heading
// breadcrumb twice. External id and container are deliberately not indexed; they are
// filters, and indexing them made a container key match every page in that container.
const ftsBM25Weights = "1.0, 1.0, 4.0, 2.0"

type Run struct {
	ID          string
	StartedAt   time.Time
	CompletedAt *time.Time
	Mode        string
}

// Stats summarises the index for the stats command.
type Stats struct {
	Runs       int `json:"runs"`
	Documents  int `json:"documents"`
	Chunks     int `json:"chunks"`
	Embeddings int `json:"embeddings"`
	// VectorReady reports whether a usable vector channel exists in this index.
	VectorReady bool `json:"vectorReady"`
	// VectorName is the embedding identity stored in the index, empty when the
	// index holds no embeddings.
	VectorName string `json:"vectorName"`
	// VectorCapability describes the most recent embedding run
	// (semantic, lexical or none).
	VectorCapability string `json:"vectorCapability"`
	// EmbeddingModels lists the distinct identities and sizes present.
	EmbeddingModels []EmbeddingModelStat `json:"embeddingModels"`
	// Metadata counts what the stored documents carry, so an operator can see whether
	// the crawler output actually provided it.
	Metadata *MetadataCoverage `json:"metadata,omitempty"`
	// Corpus reports the crawl the index was built from, when a run recorded one.
	Corpus *CorpusSnapshot `json:"corpus,omitempty"`
	// Sources counts what each source contributes, ordered by source id.
	Sources []SourceStat `json:"sources"`
}

// SourceStat counts the documents and chunks one source contributes to the index.
type SourceStat struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Documents int    `json:"documents"`
	Chunks    int    `json:"chunks"`
}

// MetadataCoverage counts the documents that carry a metadata value.
//
// Zero means "none, or not reported": a crawler that does not write a field leaves it
// empty, so these are counts rather than availability percentages.
type MetadataCoverage struct {
	Documents       int `json:"documents"`
	WithAuthors     int `json:"withAuthors"`
	WithLinks       int `json:"withLinks"`
	WithAttachments int `json:"withAttachments"`
	WithComments    int `json:"withComments"`
	Seeds           int `json:"seeds"`
	// Nested counts pages below the seed level, which is the only depth distinction the
	// stored value supports: depth zero is a seed, or a crawler that reported nothing.
	Nested int `json:"nested"`
	Hosts  int `json:"hosts"`
}

// EmbeddingModelStat counts stored vectors per identity.
type EmbeddingModelStat struct {
	Name      string `json:"name"`
	Dimension int    `json:"dimension"`
	Chunks    int    `json:"chunks"`
}

// Manifest describes the embeddings actually stored in an index. It is the
// authority for detecting a provider that no longer matches the stored vectors.
type Manifest struct {
	// Names holds the distinct embedding identities present, sorted.
	Names []string
	// Chunks is the total number of stored vectors.
	Chunks int
	// Models lists per-identity counts.
	Models []EmbeddingModelStat
	// Capability comes from the most recent embedding run, empty when unknown.
	Capability string
}

// SingleName returns the stored identity when the index holds exactly one, and
// an empty string when the index is empty or mixes identities.
func (m *Manifest) SingleName() string {
	if m == nil || len(m.Names) != 1 {
		return ""
	}
	return m.Names[0]
}

type DocumentRecord struct {
	ID string
	// ExternalID is the key the source itself uses for the document.
	ExternalID string
	// SourceID and SourceType name the source the document came from; the id of the
	// document is already namespaced with SourceID.
	SourceID       string
	SourceType     string
	Title          string
	LocalPath      string
	ContainerKey   string
	SourceURL      string
	LastModifiedAt string
	ContentHash    string
	// MetadataHash fingerprints the document metadata, so a run can tell an unchanged
	// page from one whose metadata alone moved.
	MetadataHash   string
	Host           string
	CanonicalURL   string
	ParentID       string
	CreatedAt      string
	CreatedByName  string
	ModifiedByName string
	Attachments    int
	Comments       int
	// Revision is the source-native revision the document was indexed at: a repository
	// blob id, a page version or a modification time.
	Revision string
	// Attributes are the connector-owned metadata values, stored as a JSON object. A nil
	// map and an empty map are the same thing.
	Attributes map[string]any
	// Partial marks a document the extractor could not read completely. It is never
	// current, so every run reads it again and reports the gap.
	Partial bool
	// Content is the document text before chunking. It is written only when the text is,
	// so a metadata-only update never touches it.
	Content string
	// Sections are the document's parts in order; every chunk names one of them.
	Sections []SectionRecord
}

// documentValues returns the bound values that match documentColumns. A value that cannot
// be serialized is an error, so both write paths refuse an invalid attribute object
// instead of storing a broken one.
func (doc DocumentRecord) documentValues() ([]any, error) {
	attributes, err := encodeAttributes(doc.Attributes)
	if err != nil {
		return nil, fmt.Errorf("document %s: %w", doc.ID, err)
	}

	return []any{
		doc.ExternalID, doc.Title, doc.LocalPath, doc.ContainerKey, doc.SourceURL, doc.CanonicalURL, doc.Host,
		doc.LastModifiedAt, doc.CreatedAt, doc.ParentID, doc.CreatedByName, doc.ModifiedByName,
		doc.Attachments, doc.Comments, doc.Revision, attributes, doc.SourceID, doc.SourceType, doc.Partial,
	}, nil
}

// CorpusSnapshot is the crawl a stored index was built from.
type CorpusSnapshot struct {
	RunID       string `json:"runId"`
	StartedAt   string `json:"crawlStartedAt"`
	CompletedAt string `json:"crawlCompletedAt"`
	SucceededAt string `json:"crawlSucceededAt"`
	Mode        string `json:"crawlMode"`
	SeedCount   int    `json:"seedCount"`
	PageCount   int    `json:"pageCount"`
	// IndexedAt is when the run behind this snapshot started. It is filled when the
	// snapshot is read from an index and empty when one is being recorded.
	IndexedAt string `json:"indexedAt,omitempty"`
}

type ChunkRecord struct {
	ID         string
	ChunkIndex int
	Text       string
	ChunkHash  string
	// Section is the heading breadcrumb the chunk sits under ("Deployment >
	// Rollback"), and SectionIndex the stored section that holds it.
	Section      string
	SectionIndex int
}

// SectionRecord is one heading-delimited part of a document, stored whole so it can be
// read back without stitching chunks together. Index is zero-based and only stable for
// one revision of the document; breadcrumbs may repeat.
type SectionRecord struct {
	Index      int
	Breadcrumb string
	Text       string
}

type ChunkWindowItem struct {
	ChunkIndex int
	Text       string
}

// EmbeddingRecord is one stored vector, keyed by chunk and embedding identity.
type EmbeddingRecord struct {
	ChunkID   string
	Name      string
	Dimension int
	Vector    []float32
}

type Candidate struct {
	ChunkID        string
	DocumentID     string
	ExternalID     string
	Title          string
	LocalPath      string
	ContainerKey   string
	SourceURL      string
	LastModifiedAt string
	ChunkText      string
	ChunkIndex     int
	// Metadata travels with every candidate so filters can be applied in SQL and
	// ranking priors can read it without a second query.
	Host           string
	CanonicalURL   string
	CreatedByName  string
	ModifiedByName string
	Attachments    int
	Comments       int
	// SourceID and SourceType name the source the document came from. Revision is the
	// source-native revision the document was indexed at.
	SourceID   string
	SourceType string
	Revision   string
	CreatedAt  string
	ParentID   string
	// Attributes are the connector attributes of the document. They travel with the
	// candidate so grouping, output and the crawl priors read the stored values.
	Attributes map[string]any
	// Section and SectionIndex locate the chunk within its document.
	Section      string
	SectionIndex int

	LexicalScoreRaw float64
	VectorScoreRaw  float64
}

type SearchFilters struct {
	ContainerKey string
	// Containers narrows to any of several containers and wins over ContainerKey when both
	// are set, because a caller that fills both means "these containers".
	Containers []string `json:",omitempty"`
	// ExternalID matches the source's own document id exactly, without trimming: a folder
	// or repository document's id is its relative path, where whitespace is part of the
	// name. An empty value adds no filter.
	ExternalID string
	// ParentID keeps the direct children of one page. A page the crawler reported
	// no parent for stores an empty value, which can never equal a requested id.
	ParentID string `json:",omitempty"`
	FromDate string
	ToDate   string
	// Host narrows to one crawled site, which matters for corpora that span hosts,
	// where container keys can repeat.
	Host string `json:",omitempty"`
	// Sources narrows to documents from any of these source ids.
	Sources []string `json:",omitempty"`
	// Author matches the creator or the last modifier, ignoring case.
	Author string `json:",omitempty"`
	// CreatedBy and ModifiedBy match one of those fields on its own.
	CreatedBy  string `json:",omitempty"`
	ModifiedBy string `json:",omitempty"`
	// DepthMin and DepthMax bound the crawl depth of a crawl document. Nil means
	// unbounded; depth 0 is a seed page, so DepthMin of 1 excludes seeds. Only a document
	// that reports a depth matches, which the crawl sources do and no other source does.
	DepthMin *int `json:",omitempty"`
	DepthMax *int `json:",omitempty"`
	// SeedOnly keeps the pages the crawl was started from, which only a crawl document
	// that reports itself as a seed matches.
	SeedOnly bool `json:",omitempty"`
	// HasAttachments keeps pages that carry at least one attachment.
	HasAttachments bool `json:",omitempty"`
	// UpdatedSince is an absolute lower bound for last_modified_at. The command layer
	// computes it from a relative age such as 30d, so the filter stays comparable to
	// the stored timestamp strings.
	UpdatedSince string `json:",omitempty"`
	// Attributes keeps documents whose connector attributes match every supplied key:
	// exact, case-sensitive, top-level string, number or boolean equality. Missing or
	// null never matches, and a value of one JSON type never matches another. The key is
	// "Attributes" in the echoed request, like every other filter field.
	Attributes map[string]any `json:",omitempty"`

	Candidate int
	// EmbeddingName restricts vector search to one embedding identity. It is set
	// by the query pipeline after the provider has been checked against the
	// identities actually stored in the index, so it is not part of the request
	// contract.
	EmbeddingName string `json:"-"`
}

// filterClauses turns search filters into SQL predicates and their arguments. Both
// search paths share it, so a new filter applies to lexical and vector retrieval at
// once and the two cannot drift apart. An invalid attribute filter is an error, so it is
// reported rather than silently ignored.
//
// A filter left at its zero value adds no predicate. The crawl filters (depth bounds and
// seed-only) read the crawl attributes and apply only to the crawl sources, so a
// connector that happens to store the same attribute names is not matched by them.
func filterClauses(filters SearchFilters) ([]string, []any, error) {
	where := []string{"1=1"}
	args := make([]any, 0, 8)

	containers := compactValues(filters.Containers)
	if len(containers) == 0 {
		containers = compactValues([]string{filters.ContainerKey})
	}
	switch len(containers) {
	case 0:
	case 1:
		where = append(where, "d.container_key = ?")
		args = append(args, containers[0])
	default:
		where = append(where, "d.container_key IN ("+questionMarks(len(containers))+")")
		for _, container := range containers {
			args = append(args, container)
		}
	}

	if sources := compactValues(filters.Sources); len(sources) > 0 {
		where = append(where, "d.source_id IN ("+questionMarks(len(sources))+")")
		for _, source := range sources {
			args = append(args, source)
		}
	}

	// The external id is the source's own key: a folder or repository document's relative
	// path, where leading or trailing whitespace is part of the name. It is compared
	// exactly rather than trimmed, so two files that differ only by whitespace stay apart.
	if filters.ExternalID != "" {
		where = append(where, "d.external_id = ?")
		args = append(args, filters.ExternalID)
	}

	for _, predicate := range []struct {
		column string
		value  string
	}{
		{"d.parent_id", filters.ParentID},
		{"d.host", filters.Host},
	} {
		if value := strings.TrimSpace(predicate.value); value != "" {
			where = append(where, predicate.column+" = ?")
			args = append(args, value)
		}
	}

	for _, predicate := range []struct {
		column string
		value  string
	}{
		{"d.created_by_name", filters.CreatedBy},
		{"d.modified_by_name", filters.ModifiedBy},
	} {
		if value := strings.TrimSpace(predicate.value); value != "" {
			where = append(where, predicate.column+" = ? COLLATE NOCASE")
			args = append(args, value)
		}
	}

	if author := strings.TrimSpace(filters.Author); author != "" {
		where = append(where, "(d.created_by_name = ? COLLATE NOCASE OR d.modified_by_name = ? COLLATE NOCASE)")
		args = append(args, author, author)
	}

	for _, bound := range []struct {
		value     *int
		attribute string
		compare   string
	}{
		{filters.DepthMin, AttrDepth, ">="},
		{filters.DepthMax, AttrDepth, "<="},
	} {
		if bound.value == nil {
			continue
		}
		clause, clauseArgs := crawlNumericClause(bound.attribute, bound.compare, *bound.value)
		where = append(where, clause)
		args = append(args, clauseArgs...)
	}
	if filters.SeedOnly {
		clause, clauseArgs := crawlBooleanClause(AttrIsSeed, true)
		where = append(where, clause)
		args = append(args, clauseArgs...)
	}
	if filters.HasAttachments {
		where = append(where, "d.attachment_count > 0")
	}

	attributeWhere, attributeArgs, err := attributeClauses(filters.Attributes)
	if err != nil {
		return nil, nil, err
	}
	where = append(where, attributeWhere...)
	args = append(args, attributeArgs...)

	if value := strings.TrimSpace(filters.FromDate); value != "" {
		where = append(where, "d.last_modified_at >= ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filters.UpdatedSince); value != "" {
		where = append(where, "d.last_modified_at >= ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filters.ToDate); value != "" {
		where = append(where, "d.last_modified_at <= ?")
		args = append(args, value+"T23:59:59Z")
	}

	return where, args, nil
}

// compactValues trims the values and drops the ones that carry nothing, so a filter
// list that was populated with blanks cannot narrow a search.
func compactValues(values []string) []string {
	compacted := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			compacted = append(compacted, trimmed)
		}
	}

	return compacted
}

// busyTimeoutMillis is how long a connection waits on a lock held by another
// process (an index run while the MCP server queries) before reporting it busy.
const busyTimeoutMillis = 5000

func Open(path string) (*sql.DB, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("db path is empty")
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", path, err)
	}

	if err := os.MkdirAll(filepath.Dir(absPath), 0755); err != nil {
		return nil, fmt.Errorf("create db parent directory: %w", err)
	}

	// Pragmas travel in the DSN because they are per connection and the pool opens
	// connections on demand: a PRAGMA run once would reach a single pooled connection and
	// leave foreign keys off, and the cascading deletes with them, on the others. Transactions
	// begin immediate, taking the write lock up front: a deferred one that reads before it
	// writes cannot wait for another writer and fails at once with SQLITE_BUSY, whatever the
	// busy timeout says.
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(%d)&_pragma=foreign_keys(1)&_txlock=immediate", filepath.ToSlash(absPath), busyTimeoutMillis)
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite db: %w", err)
	}

	if err := database.Ping(); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("ping sqlite db: %w", err)
	}

	return database, nil
}

// Migrate creates the schema, stamps its version, and refuses a database written
// by another build instead of upgrading it in place.
func Migrate(ctx context.Context, database *sql.DB) error {
	if database == nil {
		return fmt.Errorf("database is nil")
	}

	version, err := schemaVersionOf(ctx, database)
	if err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}

	tables, err := tableCount(ctx, database)
	if err != nil {
		return err
	}

	// An empty file is a fresh index; --rebuild deletes the file, so this is the
	// path every rebuild takes.
	if version == 0 && tables == 0 {
		if _, err := database.ExecContext(ctx, initSchemaSQL); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
		if _, err := database.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion)); err != nil {
			return fmt.Errorf("record schema version: %w", err)
		}
		return nil
	}

	return schemaRefusalError(version)
}

// Verify refuses a database this build cannot read, so a command reports the
// mismatch instead of failing later with a SQL error about a missing column. Read
// paths call it right after Open; Migrate covers the writing path.
func Verify(ctx context.Context, database *sql.DB) error {
	if database == nil {
		return fmt.Errorf("database is nil")
	}

	version, err := schemaVersionOf(ctx, database)
	if err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}

	tables, err := tableCount(ctx, database)
	if err != nil {
		return err
	}

	if version == 0 && tables == 0 {
		return fmt.Errorf("this file holds no index yet; build one with: eris index <folder>")
	}

	return schemaRefusalError(version)
}

// schemaVersionOf reads PRAGMA user_version, which is zero for files written
// before the schema was versioned.
func schemaVersionOf(ctx context.Context, database *sql.DB) (int, error) {
	var version int
	if err := database.QueryRowContext(ctx, "PRAGMA user_version;").Scan(&version); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return version, nil
}

// tableCount reports how many tables a file holds, which distinguishes an empty
// file from a populated one with an unversioned schema.
func tableCount(ctx context.Context, database *sql.DB) (int, error) {
	var count int
	const q = `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`
	if err := database.QueryRowContext(ctx, q).Scan(&count); err != nil {
		return 0, fmt.Errorf("inspect schema: %w", err)
	}
	return count, nil
}

// schemaRefusalError explains how to move forward. Rebuilding is the supported
// upgrade path, so the message names the command rather than a migration step.
func schemaRefusalError(version int) error {
	if version > schemaVersion {
		return fmt.Errorf(
			"database schema %d is newer than the schema this build writes (%d); upgrade eris",
			version, schemaVersion,
		)
	}

	return fmt.Errorf(
		"database schema %d is not the schema this build writes (%d); rebuild the index with: %s",
		version, schemaVersion, rebuildHint,
	)
}

func BeginRun(ctx context.Context, database *sql.DB, mode string) (*Run, error) {
	if database == nil {
		return nil, fmt.Errorf("database is nil")
	}

	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "incremental"
	}

	id, err := randomID(8)
	if err != nil {
		return nil, err
	}

	run := &Run{ID: id, StartedAt: time.Now().UTC(), Mode: mode}

	const q = `INSERT INTO runs(id, started_at, mode) VALUES(?, ?, ?)`
	if _, err := database.ExecContext(ctx, q, run.ID, run.StartedAt.Format(time.RFC3339Nano), run.Mode); err != nil {
		return nil, fmt.Errorf("insert run record: %w", err)
	}

	return run, nil
}

func CompleteRun(ctx context.Context, database Executor, runID string) error {
	if isNilHandle(database) {
		return fmt.Errorf("database is nil")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("run id is empty")
	}

	completed := time.Now().UTC().Format(time.RFC3339Nano)
	const q = `UPDATE runs SET completed_at = ? WHERE id = ?`
	res, err := database.ExecContext(ctx, q, completed, runID)
	if err != nil {
		return fmt.Errorf("complete run record: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected for run completion: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("run id not found: %s", runID)
	}

	return nil
}

func GetStats(ctx context.Context, database Executor) (*Stats, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}

	stats := &Stats{EmbeddingModels: []EmbeddingModelStat{}}

	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs`).Scan(&stats.Runs); err != nil {
		return nil, fmt.Errorf("query runs count: %w", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`).Scan(&stats.Documents); err != nil {
		return nil, fmt.Errorf("query documents count: %w", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM chunks`).Scan(&stats.Chunks); err != nil {
		return nil, fmt.Errorf("query chunks count: %w", err)
	}

	manifest, err := EmbeddingManifest(ctx, database)
	if err != nil {
		return nil, err
	}

	stats.Embeddings = manifest.Chunks
	stats.EmbeddingModels = manifest.Models
	stats.VectorName = manifest.SingleName()
	stats.VectorReady = stats.VectorName != ""
	stats.VectorCapability = manifest.Capability

	sources, err := SourceStats(ctx, database)
	if err != nil {
		return nil, err
	}
	stats.Sources = sources

	return stats, nil
}

// SourceStats counts documents and chunks per source id. It is empty, not nil, for an
// index without documents, so the JSON field is always an array.
func SourceStats(ctx context.Context, database Executor) ([]SourceStat, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}

	const q = `
SELECT d.source_id, d.source_type, COUNT(DISTINCT d.id), COUNT(c.id)
FROM documents d
LEFT JOIN chunks c ON c.document_id = d.id
GROUP BY d.source_id, d.source_type
ORDER BY d.source_id`

	rows, err := database.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("query source stats: %w", err)
	}
	defer func() { _ = rows.Close() }()

	sources := []SourceStat{}
	for rows.Next() {
		var source SourceStat
		if err := rows.Scan(&source.ID, &source.Type, &source.Documents, &source.Chunks); err != nil {
			return nil, fmt.Errorf("scan source stats: %w", err)
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read source stats: %w", err)
	}

	return sources, nil
}

// DocumentMetadataCoverage aggregates the document metadata the index holds. The link,
// seed and depth counts read the crawl attributes, and only for the crawl sources that
// define them, so an ordinary connector attribute cannot be counted as crawl metadata.
func DocumentMetadataCoverage(ctx context.Context, database *sql.DB) (*MetadataCoverage, error) {
	if database == nil {
		return nil, fmt.Errorf("database is nil")
	}

	crawlSource := "documents.source_type" + crawlSourceSuffix
	q := fmt.Sprintf(`
SELECT COUNT(*),
  COALESCE(SUM(CASE WHEN created_by_name != '' OR modified_by_name != '' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN %[1]s AND EXISTS (
    SELECT 1 FROM json_each(documents.attributes_json) je
    WHERE je.key IN ('%[2]s', '%[3]s') AND je.type IN ('integer', 'real') AND je.value > 0) THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN attachment_count > 0 THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN comment_count > 0 THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN %[1]s AND EXISTS (
    SELECT 1 FROM json_each(documents.attributes_json) je
    WHERE je.key = '%[4]s' AND je.type = 'true') THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN %[1]s AND EXISTS (
    SELECT 1 FROM json_each(documents.attributes_json) je
    WHERE je.key = '%[5]s' AND je.type IN ('integer', 'real') AND je.value > 0) THEN 1 ELSE 0 END), 0),
  COUNT(DISTINCT CASE WHEN host != '' THEN host END)
FROM documents`, crawlSource, AttrLinksIn, AttrLinksOut, AttrIsSeed, AttrDepth)

	coverage := &MetadataCoverage{}
	if err := database.QueryRowContext(ctx, q).Scan(
		&coverage.Documents,
		&coverage.WithAuthors,
		&coverage.WithLinks,
		&coverage.WithAttachments,
		&coverage.WithComments,
		&coverage.Seeds,
		&coverage.Nested,
		&coverage.Hosts,
	); err != nil {
		return nil, fmt.Errorf("query metadata coverage: %w", err)
	}

	return coverage, nil
}

// EmbeddingManifest reports which embeddings are stored so callers can detect
// that the configured provider no longer matches the index.
func EmbeddingManifest(ctx context.Context, database Executor) (*Manifest, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}

	manifest := &Manifest{Models: []EmbeddingModelStat{}, Names: []string{}}

	rows, err := database.QueryContext(ctx, `
SELECT name, dimension, COUNT(*)
FROM embeddings
GROUP BY name, dimension
ORDER BY name ASC, dimension ASC`)
	if err != nil {
		return nil, fmt.Errorf("query embedding manifest: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	names := make([]string, 0, 4)
	for rows.Next() {
		var model EmbeddingModelStat
		if err := rows.Scan(&model.Name, &model.Dimension, &model.Chunks); err != nil {
			return nil, fmt.Errorf("scan embedding manifest: %w", err)
		}
		manifest.Models = append(manifest.Models, model)
		manifest.Chunks += model.Chunks
		if len(names) == 0 || names[len(names)-1] != model.Name {
			names = append(names, model.Name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate embedding manifest: %w", err)
	}
	manifest.Names = names

	var capability string
	err = database.QueryRowContext(ctx, `SELECT capability FROM embedding_runs ORDER BY updated_at DESC LIMIT 1`).Scan(&capability)
	switch {
	case err == nil:
		manifest.Capability = capability
	case errors.Is(err, sql.ErrNoRows):
		// No embedding run recorded yet; the index predates run tracking.
	default:
		return nil, fmt.Errorf("query embedding runs: %w", err)
	}

	return manifest, nil
}

// RecordEmbeddingRun stores which identity produced the vectors of a run.
func RecordEmbeddingRun(ctx context.Context, database Executor, runID string, name string, dimension int, capability string) error {
	if isNilHandle(database) {
		return fmt.Errorf("database is nil")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("run id is empty")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("embedding name is empty")
	}

	const q = `INSERT INTO embedding_runs(run_id, name, dimension, capability, updated_at)
VALUES(?, ?, ?, ?, ?)
ON CONFLICT(run_id) DO UPDATE SET name=excluded.name, dimension=excluded.dimension, capability=excluded.capability, updated_at=excluded.updated_at`

	if _, err := database.ExecContext(ctx, q, runID, name, dimension, capability, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("record embedding run: %w", err)
	}

	return nil
}

// countChunkEmbeddings counts stored vectors for one document under one identity.
func countChunkEmbeddings(ctx context.Context, database Executor, documentID string, name string) (int, error) {
	if strings.TrimSpace(name) == "" {
		return 0, nil
	}

	var count int
	err := database.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM embeddings e
JOIN chunks c ON c.id = e.chunk_id
WHERE c.document_id = ? AND e.name = ?`, documentID, name).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count chunk embeddings: %w", err)
	}

	return count, nil
}

// DocumentCurrent reports whether the store holds a document last modified at modifiedAt,
// with chunks, and, when an embedding identity is named, with a vector of that identity for
// every chunk. A caller that gets true can keep the document without reading its file again.
// Any doubt (no row, an unreadable count) reports false, which only costs a read.
func DocumentCurrent(ctx context.Context, database *sql.DB, documentID string, modifiedAt string, embeddingName string) bool {
	if database == nil || modifiedAt == "" {
		return false
	}

	var stored string
	var partial bool
	var chunks int
	err := database.QueryRowContext(ctx, `
SELECT d.last_modified_at, d.partial, (SELECT COUNT(*) FROM chunks WHERE document_id = d.id)
FROM documents d
WHERE d.id = ?`, documentID).Scan(&stored, &partial, &chunks)
	if err != nil || stored != modifiedAt || chunks == 0 || partial {
		return false
	}

	return documentVectorsComplete(ctx, database, documentID, chunks, embeddingName)
}

// DocumentCurrentBlob reports whether the store holds a github document at this blob id, with
// chunks, and, when an embedding identity is named, with a vector of that identity for every
// chunk. A document that was indexed in part still counts as current: the warning alone is
// no reason to download it again, and its content is not read either way. A github document
// stores its blob id as its revision, so the stored revision is what the check compares.
func DocumentCurrentBlob(ctx context.Context, database *sql.DB, documentID string, blobSHA string, embeddingName string) bool {
	if database == nil || strings.TrimSpace(blobSHA) == "" {
		return false
	}

	var stored string
	var chunks int
	err := database.QueryRowContext(ctx, `
SELECT d.revision, (SELECT COUNT(*) FROM chunks WHERE document_id = d.id)
FROM documents d
WHERE d.id = ?`, documentID).Scan(&stored, &chunks)
	if err != nil || stored != blobSHA || chunks == 0 {
		return false
	}

	return documentVectorsComplete(ctx, database, documentID, chunks, embeddingName)
}

// documentVectorsComplete reports whether every chunk of a document carries a vector of the
// named identity. No identity means no vectors are expected.
func documentVectorsComplete(ctx context.Context, database *sql.DB, documentID string, chunks int, embeddingName string) bool {
	if strings.TrimSpace(embeddingName) == "" {
		return true
	}

	vectors, err := countChunkEmbeddings(ctx, database, documentID, embeddingName)

	return err == nil && vectors == chunks
}

// ChunkToEmbed is a stored chunk with the document fields that feed its embedding header.
type ChunkToEmbed struct {
	ID      string
	Title   string
	Space   string
	Section string
	Text    string
}

// ChunksMissingEmbedding returns the stored chunks of the given documents that have no
// vector for the named identity, so a document that was not re-read can still be
// embedded with a new provider from the text already in the index.
func ChunksMissingEmbedding(ctx context.Context, database *sql.DB, documentIDs []string, name string) ([]ChunkToEmbed, error) {
	if database == nil {
		return nil, fmt.Errorf("database is nil")
	}

	const batch = 500
	var chunks []ChunkToEmbed
	for start := 0; start < len(documentIDs); start += batch {
		end := min(start+batch, len(documentIDs))
		ids := documentIDs[start:end]
		args := make([]any, 0, len(ids)+1)
		args = append(args, name)
		for _, id := range ids {
			args = append(args, id)
		}

		query := `SELECT c.id, d.title, d.container_key, c.section, c.text
FROM chunks c
JOIN documents d ON d.id = c.document_id
WHERE NOT EXISTS (SELECT 1 FROM embeddings e WHERE e.chunk_id = c.id AND e.name = ?)
  AND c.document_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)
ORDER BY c.document_id, c.chunk_index`
		rows, err := database.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query chunks missing embeddings: %w", err)
		}
		for rows.Next() {
			var chunk ChunkToEmbed
			if err := rows.Scan(&chunk.ID, &chunk.Title, &chunk.Space, &chunk.Section, &chunk.Text); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan chunk missing embedding: %w", err)
			}
			chunks = append(chunks, chunk)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("read chunks missing embeddings: %w", err)
		}
	}

	return chunks, nil
}

// DeleteEmbeddingsNotNamed removes vectors belonging to another identity, so an
// index only ever holds one vector space.
func DeleteEmbeddingsNotNamed(ctx context.Context, database Executor, name string) (int64, error) {
	if isNilHandle(database) {
		return 0, fmt.Errorf("database is nil")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("embedding name is empty")
	}

	res, err := database.ExecContext(ctx, `DELETE FROM embeddings WHERE name != ?`, name)
	if err != nil {
		return 0, fmt.Errorf("delete stale embeddings: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected deleting stale embeddings: %w", err)
	}

	return rows, nil
}

// EmbeddingHeader names the document metadata that feeds the text that was embedded. A
// value that moved invalidates the vectors even when the chunk text did not: the header
// lives in the embedding input, not in the stored chunk.
type EmbeddingHeader struct {
	Title bool
	Space bool
}

// DocumentPlan is what writing a document would do, decided without writing anything.
type DocumentPlan struct {
	// Status is "inserted", "updated", "metadata" or "skipped".
	Status string
}

// Rewrites reports whether applying the plan replaces the document's chunks, so the
// caller has to embed them.
func (plan DocumentPlan) Rewrites() bool {
	return plan.Status == "inserted" || plan.Status == "updated"
}

// UpsertDocumentWithChunks writes a document and its chunks, and reports whether
// they were inserted, updated or skipped.
//
// embeddingName is the identity of the vectors the caller intends to store. A
// document is skipped only when its content is unchanged AND its chunks already
// carry vectors for that identity, so switching provider re-embeds the corpus
// instead of silently keeping vectors from the previous one.
//
// header names the metadata fields the caller embeds as a context header. When one of
// them moved, the document is rewritten so the caller re-embeds it; callers that embed
// the raw chunk text pass nothing.
func UpsertDocumentWithChunks(ctx context.Context, database Executor, doc DocumentRecord, chunks []ChunkRecord, embeddingName string, header ...EmbeddingHeader) (string, int, error) {
	plan, err := PlanDocument(ctx, database, doc, chunks, embeddingName, header...)
	if err != nil {
		return "", 0, err
	}
	if err := ApplyDocumentPlan(ctx, database, doc, chunks, plan); err != nil {
		return "", 0, err
	}
	if plan.Rewrites() {
		return plan.Status, len(chunks), nil
	}

	return plan.Status, 0, nil
}

// PlanDocument decides what UpsertDocumentWithChunks would do, reading the store and
// writing nothing. A caller that must embed before it writes plans first, embeds the
// documents that are rewritten, and then applies every plan in one transaction.
func PlanDocument(ctx context.Context, database Executor, doc DocumentRecord, chunks []ChunkRecord, embeddingName string, header ...EmbeddingHeader) (DocumentPlan, error) {
	if isNilHandle(database) {
		return DocumentPlan{}, fmt.Errorf("database is nil")
	}
	doc.ID = strings.TrimSpace(doc.ID)
	if doc.ID == "" {
		return DocumentPlan{}, fmt.Errorf("document id is empty")
	}
	// The external id is validated, not normalized: a folder or repository document's key
	// is its relative path, where leading or trailing whitespace is part of the name. An
	// id that is empty or only whitespace is refused; any other value is stored as given.
	if strings.TrimSpace(doc.ExternalID) == "" {
		return DocumentPlan{}, fmt.Errorf("document external id is empty")
	}

	headerFields := EmbeddingHeader{}
	if len(header) > 0 {
		headerFields = header[0]
	}

	var existingHash, existingMetadataHash, existingTitle, existingContainer, existingRevision string
	var existingPartial bool
	err := database.QueryRowContext(
		ctx, `SELECT content_hash, metadata_hash, title, container_key, revision, partial FROM documents WHERE id = ?`, doc.ID,
	).Scan(&existingHash, &existingMetadataHash, &existingTitle, &existingContainer, &existingRevision, &existingPartial)
	if err != nil && err != sql.ErrNoRows {
		return DocumentPlan{}, fmt.Errorf("query existing document: %w", err)
	}
	isNew := err == sql.ErrNoRows

	if !isNew && existingHash == doc.ContentHash {
		// The text is unchanged, so chunks and vectors can be reused. What is left to
		// decide is whether the metadata moved and whether the vectors are complete.
		vectorsComplete := true
		if strings.TrimSpace(embeddingName) != "" {
			stored, err := countChunkEmbeddings(ctx, database, doc.ID, embeddingName)
			if err != nil {
				return DocumentPlan{}, err
			}
			vectorsComplete = stored == len(chunks)
		}

		// A context header is part of the embedded text but not of the chunk text, so a
		// selected metadata value that moved invalidates the vectors on its own.
		headerChanged := (headerFields.Title && existingTitle != doc.Title) ||
			(headerFields.Space && existingContainer != doc.ContainerKey)

		// The revision and the partial flag live outside the hashes, so a change in
		// either has to reach the row even when the text and metadata are the same.
		stateMoved := existingRevision != doc.Revision || existingPartial != doc.Partial

		switch {
		case existingMetadataHash == doc.MetadataHash && vectorsComplete && !stateMoved:
			return DocumentPlan{Status: "skipped"}, nil
		case vectorsComplete && !headerChanged:
			// Only metadata changed: refresh it without touching chunks or vectors, so
			// a re-crawled corpus costs no embedding calls for unchanged text.
			return DocumentPlan{Status: "metadata"}, nil
		}
		// Vectors are missing or the embedded header changed, so the document is
		// rewritten and the caller re-embeds it.
	}

	if err := checkSections(doc.Sections, chunks); err != nil {
		return DocumentPlan{}, fmt.Errorf("document %s: %w", doc.ID, err)
	}

	if isNew {
		return DocumentPlan{Status: "inserted"}, nil
	}

	return DocumentPlan{Status: "updated"}, nil
}

// ApplyDocumentPlan writes what PlanDocument decided. Given a transaction it joins it, so
// the caller commits the document together with its vectors and everything else.
func ApplyDocumentPlan(ctx context.Context, database Executor, doc DocumentRecord, chunks []ChunkRecord, plan DocumentPlan) error {
	if isNilHandle(database) {
		return fmt.Errorf("database is nil")
	}
	doc.ID = strings.TrimSpace(doc.ID)

	switch plan.Status {
	case "skipped":
		return nil
	case "metadata":
		return withTransaction(ctx, database, func(tx *sql.Tx) error {
			return updateDocumentMetadata(ctx, tx, doc)
		})
	case "inserted", "updated":
		return withTransaction(ctx, database, func(tx *sql.Tx) error {
			return rewriteDocument(ctx, tx, doc, chunks, plan.Status == "inserted")
		})
	default:
		return fmt.Errorf("document %s: unknown plan status %q", doc.ID, plan.Status)
	}
}

func rewriteDocument(ctx context.Context, tx *sql.Tx, doc DocumentRecord, chunks []ChunkRecord, isNew bool) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	values, err := doc.documentValues()
	if err != nil {
		return err
	}
	if isNew {
		// id, the bound document values, then content_hash, metadata_hash, content and updated_at.
		insert := `INSERT INTO documents(id, ` + documentColumns + `, content_hash, metadata_hash, content, updated_at) VALUES(` + questionMarks(len(values)+5) + `)`
		args := append([]any{doc.ID}, values...)
		args = append(args, doc.ContentHash, doc.MetadataHash, doc.Content, now)
		if _, err := tx.ExecContext(ctx, insert, args...); err != nil {
			return fmt.Errorf("insert document: %w", err)
		}
	} else {
		update := `UPDATE documents SET ` + assignments(documentColumns) + `, content_hash = ?, metadata_hash = ?, content = ?, updated_at = ? WHERE id = ?`
		args := append(values, doc.ContentHash, doc.MetadataHash, doc.Content, now, doc.ID)
		if _, err := tx.ExecContext(ctx, update, args...); err != nil {
			return fmt.Errorf("update document: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM chunks_fts WHERE chunk_id IN (SELECT id FROM chunks WHERE document_id = ?)`, doc.ID); err != nil {
		return fmt.Errorf("delete existing fts rows: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chunks WHERE document_id = ?`, doc.ID); err != nil {
		return fmt.Errorf("delete existing chunks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sections WHERE document_id = ?`, doc.ID); err != nil {
		return fmt.Errorf("delete existing sections: %w", err)
	}

	const sectionIns = `INSERT INTO sections(document_id, section_index, breadcrumb, text) VALUES(?, ?, ?, ?)`
	for _, section := range doc.Sections {
		if _, err := tx.ExecContext(ctx, sectionIns, doc.ID, section.Index, section.Breadcrumb, section.Text); err != nil {
			return fmt.Errorf("insert section %d: %w", section.Index, err)
		}
	}

	const chunkIns = `INSERT INTO chunks(id, document_id, chunk_index, text, chunk_hash, section, section_index, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`
	const ftsIns = `INSERT INTO chunks_fts(chunk_id, text, title, section) VALUES(?, ?, ?, ?)`
	for _, ch := range chunks {
		if _, err := tx.ExecContext(ctx, chunkIns, ch.ID, doc.ID, ch.ChunkIndex, ch.Text, ch.ChunkHash, ch.Section, ch.SectionIndex, now); err != nil {
			return fmt.Errorf("insert chunk %s: %w", ch.ID, err)
		}
		if _, err := tx.ExecContext(ctx, ftsIns, ch.ID, ch.Text, doc.Title, ch.Section); err != nil {
			return fmt.Errorf("insert fts chunk %s: %w", ch.ID, err)
		}
	}

	return nil
}

// updateDocumentMetadata refreshes the crawler metadata of a document whose text is
// unchanged. Chunks and vectors are left alone; only the document row and the title
// copy in the full-text index are rewritten.
func updateDocumentMetadata(ctx context.Context, tx *sql.Tx, doc DocumentRecord) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	values, err := doc.documentValues()
	if err != nil {
		return err
	}
	query := `UPDATE documents SET ` + assignments(documentColumns) + `, metadata_hash = ?, updated_at = ? WHERE id = ?`
	args := append(values, doc.MetadataHash, now, doc.ID)
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("update document metadata: %w", err)
	}

	// The title is stored once per chunk in the full-text index, so it has to follow
	// when a rename arrives through metadata alone.
	const ftsTitle = `UPDATE chunks_fts SET title = ? WHERE chunk_id IN (SELECT id FROM chunks WHERE document_id = ?)`
	if _, err := tx.ExecContext(ctx, ftsTitle, doc.Title, doc.ID); err != nil {
		return fmt.Errorf("update indexed title: %w", err)
	}

	return nil
}

// assignments turns a column list into an assignment list ("a, b" -> "a = ?, b = ?").
func assignments(columns string) string {
	parts := strings.Split(columns, ",")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part) + " = ?"
	}

	return strings.Join(parts, ", ")
}

// questionMarks returns n comma separated placeholders.
func questionMarks(n int) string {
	marks := make([]string, n)
	for i := range marks {
		marks[i] = "?"
	}

	return strings.Join(marks, ", ")
}

func UpsertEmbeddings(ctx context.Context, database Executor, records []EmbeddingRecord) (int, error) {
	if isNilHandle(database) {
		return 0, fmt.Errorf("database is nil")
	}
	if len(records) == 0 {
		return 0, nil
	}

	written := 0
	err := withTransaction(ctx, database, func(tx *sql.Tx) error {
		var err error
		written, err = upsertEmbeddingsInTx(ctx, tx, records)
		return err
	})
	if err != nil {
		return 0, err
	}

	return written, nil
}

func upsertEmbeddingsInTx(ctx context.Context, tx *sql.Tx, records []EmbeddingRecord) (int, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	const q = `INSERT INTO embeddings(chunk_id, name, dimension, vector, updated_at)
	VALUES(?, ?, ?, ?, ?)
	ON CONFLICT(chunk_id, name) DO UPDATE SET dimension=excluded.dimension, vector=excluded.vector, updated_at=excluded.updated_at`

	written := 0
	for _, rec := range records {
		if strings.TrimSpace(rec.ChunkID) == "" {
			continue
		}
		if strings.TrimSpace(rec.Name) == "" {
			return 0, fmt.Errorf("invalid embedding identity for chunk %s", rec.ChunkID)
		}
		if rec.Dimension <= 0 {
			return 0, fmt.Errorf("invalid embedding dimension for chunk %s", rec.ChunkID)
		}
		if len(rec.Vector) != rec.Dimension {
			return 0, fmt.Errorf("embedding dimension mismatch for chunk %s", rec.ChunkID)
		}
		blob := encodeFloat32Vector(rec.Vector)
		if _, err := tx.ExecContext(ctx, q, rec.ChunkID, rec.Name, rec.Dimension, blob, now); err != nil {
			return 0, fmt.Errorf("upsert embedding %s: %w", rec.ChunkID, err)
		}
		written++
	}

	return written, nil
}

// DeleteDocumentsNotIn removes every document whose id is not listed, with its chunks,
// vectors and full-text rows. The full-text table is not covered by the foreign keys, so
// its rows are deleted explicitly; left behind, they would duplicate a chunk's lexical hit
// once a document with the same chunk ids is indexed again.
func DeleteDocumentsNotIn(ctx context.Context, database Executor, keepIDs []string) (int64, error) {
	if isNilHandle(database) {
		return 0, fmt.Errorf("database is nil")
	}

	clean := make([]string, 0, len(keepIDs))
	for _, id := range keepIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			clean = append(clean, id)
		}
	}
	sort.Strings(clean)

	if len(clean) == 0 {
		return deleteDocumentsWhere(ctx, database, "1=1")
	}

	args := make([]any, len(clean))
	for i, id := range clean {
		args[i] = id
	}

	return deleteDocumentsWhere(ctx, database, "id NOT IN ("+questionMarks(len(clean))+")", args...)
}

// DeleteSourceDocumentsNotIn removes the documents the listed sources hold that are not in
// keepIDs, with their chunks, vectors and full-text rows. Documents of any other source are
// never touched. An empty keepIDs clears the listed sources, which is how a source whose
// scan found nothing left ends up empty while the others stay intact.
func DeleteSourceDocumentsNotIn(ctx context.Context, database Executor, sourceIDs []string, keepIDs []string) (int64, error) {
	if isNilHandle(database) {
		return 0, fmt.Errorf("database is nil")
	}

	sources := make([]any, 0, len(sourceIDs))
	for _, id := range sourceIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			sources = append(sources, id)
		}
	}
	if len(sources) == 0 {
		return 0, fmt.Errorf("no source ids given: refusing to delete outside a source")
	}

	keep := make([]any, 0, len(keepIDs))
	for _, id := range keepIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			keep = append(keep, id)
		}
	}

	predicate := "source_id IN (" + questionMarks(len(sources)) + ")"
	args := sources
	if len(keep) > 0 {
		predicate += " AND id NOT IN (" + questionMarks(len(keep)) + ")"
		args = append(args, keep...)
	}

	return deleteDocumentsWhere(ctx, database, predicate, args...)
}

// ErrSourceNotFound is returned by RemoveSourceDocuments when the index holds no
// document from the requested source.
var ErrSourceNotFound = errors.New("no documents from that source")

// SourceRemoval is the outcome of RemoveSourceDocuments.
type SourceRemoval struct {
	// Deleted counts the documents removed, and Remaining the documents the other sources
	// still hold, both read in the transaction that removed them.
	Deleted   int64
	Remaining int64
	// Known maps every source id the index holds to its document count. It is only set
	// with ErrSourceNotFound, so the caller can name the sources that do exist.
	Known map[string]int
}

// RemoveSourceDocuments removes every document one source contributed, with its chunks,
// vectors and full-text rows, and leaves the other sources alone.
//
// Everything happens in one transaction, and the delete comes first: that takes the
// write lock before anything is read, so a concurrent removal or indexing run cannot
// change the counts between the check and the deletion. Two removals of the same source
// cannot both succeed, and the remaining count describes the index as this removal left it.
func RemoveSourceDocuments(ctx context.Context, database *sql.DB, sourceID string) (SourceRemoval, error) {
	if database == nil {
		return SourceRemoval{}, fmt.Errorf("database is nil")
	}
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return SourceRemoval{}, fmt.Errorf("source id is empty")
	}

	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return SourceRemoval{}, fmt.Errorf("begin remove tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	deleted, err := deleteDocumentsInTx(ctx, tx, "source_id = ?", sourceID)
	if err != nil {
		return SourceRemoval{}, err
	}

	stateRows, err := deleteSourceState(ctx, tx, sourceID)
	if err != nil {
		return SourceRemoval{}, err
	}

	// A source with no documents left still has a record of its last result, so it is
	// known, and removing it clears that record.
	if deleted == 0 && stateRows == 0 {
		known, err := sourceCounts(ctx, tx)
		if err != nil {
			return SourceRemoval{}, err
		}
		// A source with a committed result but no documents can be removed too, so it is
		// one of the ids worth naming.
		states, err := ListSourceStates(ctx, tx)
		if err != nil {
			return SourceRemoval{}, err
		}
		for _, state := range states {
			if _, ok := known[state.SourceID]; !ok {
				known[state.SourceID] = 0
			}
		}
		return SourceRemoval{Known: known}, ErrSourceNotFound
	}

	var remaining int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents`).Scan(&remaining); err != nil {
		return SourceRemoval{}, fmt.Errorf("count remaining documents: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return SourceRemoval{}, fmt.Errorf("commit remove tx: %w", err)
	}

	return SourceRemoval{Deleted: deleted, Remaining: remaining}, nil
}

// deleteDocumentsWhere deletes the documents a predicate selects, together with their
// full-text rows, in one transaction so an interruption cannot leave one without the
// other. The predicate is written against the documents table.
func deleteDocumentsWhere(ctx context.Context, database Executor, predicate string, args ...any) (int64, error) {
	var rows int64
	err := withTransaction(ctx, database, func(tx *sql.Tx) error {
		var err error
		rows, err = deleteDocumentsInTx(ctx, tx, predicate, args...)
		return err
	})

	return rows, err
}

// deleteDocumentsInTx deletes the documents a predicate selects and their full-text rows,
// which no foreign key covers, inside the caller's transaction.
func deleteDocumentsInTx(ctx context.Context, tx *sql.Tx, predicate string, args ...any) (int64, error) {
	const ftsDelete = `DELETE FROM chunks_fts WHERE chunk_id IN (
SELECT c.id FROM chunks c WHERE c.document_id IN (SELECT id FROM documents WHERE %s))`
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(ftsDelete, predicate), args...); err != nil {
		return 0, fmt.Errorf("delete full-text rows: %w", err)
	}

	res, err := tx.ExecContext(ctx, "DELETE FROM documents WHERE "+predicate, args...)
	if err != nil {
		return 0, fmt.Errorf("delete documents: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected deleting documents: %w", err)
	}

	return rows, nil
}

// SourceDocumentCounts reports how many documents each source holds, keyed by source id.
func SourceDocumentCounts(ctx context.Context, database *sql.DB) (map[string]int, error) {
	if database == nil {
		return nil, fmt.Errorf("database is nil")
	}

	return sourceCounts(ctx, database)
}

// DistinctContainers returns the sorted, non-empty container keys the index holds. It is
// empty, not nil, when no document carries one.
func DistinctContainers(ctx context.Context, database *sql.DB) ([]string, error) {
	if database == nil {
		return nil, fmt.Errorf("database is nil")
	}

	rows, err := database.QueryContext(ctx, `SELECT DISTINCT container_key FROM documents WHERE container_key <> '' ORDER BY container_key`)
	if err != nil {
		return nil, fmt.Errorf("query container keys: %w", err)
	}
	defer func() { _ = rows.Close() }()

	containers := []string{}
	for rows.Next() {
		var container string
		if err := rows.Scan(&container); err != nil {
			return nil, fmt.Errorf("scan container key: %w", err)
		}
		containers = append(containers, container)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read container keys: %w", err)
	}

	return containers, nil
}

// queryer is what both a database and a transaction offer for reading rows.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func sourceCounts(ctx context.Context, q queryer) (map[string]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT source_id, COUNT(*) FROM documents GROUP BY source_id`)
	if err != nil {
		return nil, fmt.Errorf("count documents per source: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]int{}
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, fmt.Errorf("scan source count: %w", err)
		}
		counts[id] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate source counts: %w", err)
	}

	return counts, nil
}
func SearchLexical(ctx context.Context, database Executor, queryText string, filters SearchFilters) ([]Candidate, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}
	queryText = strings.TrimSpace(queryText)
	if queryText == "" {
		return nil, nil
	}
	if filters.Candidate <= 0 {
		filters.Candidate = 50
	}

	expression := BuildMatchExpression(queryText)
	if expression == "" {
		return nil, nil
	}

	where, filterArgs, err := filterClauses(filters)
	if err != nil {
		return nil, fmt.Errorf("lexical query: %w", err)
	}
	args := append([]any{expression}, filterArgs...)

	q := fmt.Sprintf(`
SELECT %s, bm25(chunks_fts, %s) as bm
FROM chunks_fts
JOIN chunks c ON c.id = chunks_fts.chunk_id
JOIN documents d ON d.id = c.document_id
WHERE chunks_fts MATCH ? AND %s
ORDER BY bm25(chunks_fts, %s)
LIMIT ?`, candidateColumns, ftsBM25Weights, strings.Join(where, " AND "), ftsBM25Weights)
	args = append(args, filters.Candidate)

	rows, err := database.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("lexical query: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	out := make([]Candidate, 0, filters.Candidate)
	for rows.Next() {
		var raw float64
		c, err := scanCandidate(rows, &raw)
		if err != nil {
			return nil, fmt.Errorf("scan lexical row: %w", err)
		}
		// bm25 lower is better; convert to higher-is-better positive score.
		c.LexicalScoreRaw = -raw
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate lexical rows: %w", err)
	}

	return out, nil
}

// SearchVector returns the vector channel's candidates for a query vector.
//
// It runs in two phases. The scan reads only chunk ids, dimensions and vectors: the
// joins stay because filters are predicates on the joined rows, but the 19-column
// candidate projection is what dominated the query (see docs/performance.md). The
// retained chunkK chunks are then hydrated in one follow-up query, which keeps the
// returned Candidate values identical to the lexical channel's.
func SearchVector(ctx context.Context, database Executor, queryVector []float32, filters SearchFilters) ([]Candidate, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}
	if len(queryVector) == 0 {
		return nil, nil
	}
	if filters.Candidate <= 0 {
		filters.Candidate = 50
	}

	where, args, err := filterClauses(filters)
	if err != nil {
		return nil, fmt.Errorf("vector query: %w", err)
	}
	if name := strings.TrimSpace(filters.EmbeddingName); name != "" {
		where = append(where, "e.name = ?")
		args = append(args, name)
	}

	q := fmt.Sprintf(`
SELECT e.chunk_id, e.dimension, e.vector
FROM embeddings e
JOIN chunks c ON c.id = e.chunk_id
JOIN documents d ON d.id = c.document_id
WHERE %s`, strings.Join(where, " AND "))

	rows, err := database.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("vector query: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	type scoredChunk struct {
		chunkID string
		score   float64
	}

	scored := make([]scoredChunk, 0, 1024)
	for rows.Next() {
		var chunkID string
		var dim int
		var blob []byte
		if err := rows.Scan(&chunkID, &dim, &blob); err != nil {
			return nil, fmt.Errorf("scan vector row: %w", err)
		}
		vec := decodeFloat32Vector(blob, dim)
		if len(vec) == 0 {
			continue
		}
		scored = append(scored, scoredChunk{chunkID: chunkID, score: cosine(queryVector, vec)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate vector rows: %w", err)
	}

	// Same total order as before: score descending, then chunk id ascending. Chunk
	// ids are unique, so the retained set and its order are identical to sorting the
	// hydrated candidates.
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return scored[i].chunkID < scored[j].chunkID
		}
		return scored[i].score > scored[j].score
	})
	if len(scored) > filters.Candidate {
		scored = scored[:filters.Candidate]
	}

	if len(scored) == 0 {
		return []Candidate{}, nil
	}

	chunkIDs := make([]string, 0, len(scored))
	for _, item := range scored {
		chunkIDs = append(chunkIDs, item.chunkID)
	}

	hydrated, err := hydrateCandidates(ctx, database, chunkIDs)
	if err != nil {
		return nil, err
	}

	out := make([]Candidate, 0, len(scored))
	for _, item := range scored {
		candidate, ok := hydrated[item.chunkID]
		if !ok {
			// The chunk disappeared between the scan and the hydration query.
			continue
		}
		candidate.VectorScoreRaw = item.score
		out = append(out, candidate)
	}

	return out, nil
}

// hydrationBatchSize bounds the IN list of a hydration query. The default candidate
// count is far smaller; this only matters when a caller raises candidateK.
const hydrationBatchSize = 500

// hydrateCandidates loads the full candidate projection for the given chunk ids, so
// the scan can stay limited to ids and vectors. Ids that no longer exist are simply
// absent from the result.
func hydrateCandidates(ctx context.Context, database Executor, chunkIDs []string) (map[string]Candidate, error) {
	hydrated := make(map[string]Candidate, len(chunkIDs))

	for start := 0; start < len(chunkIDs); start += hydrationBatchSize {
		batch := chunkIDs[start:min(start+hydrationBatchSize, len(chunkIDs))]

		q := fmt.Sprintf(`
SELECT %s
FROM chunks c
JOIN documents d ON d.id = c.document_id
WHERE c.id IN (%s)`, candidateColumns, questionMarks(len(batch)))

		args := make([]any, 0, len(batch))
		for _, chunkID := range batch {
			args = append(args, chunkID)
		}

		rows, err := database.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("hydrate vector candidates: %w", err)
		}

		for rows.Next() {
			candidate, err := scanCandidate(rows)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan hydrated candidate: %w", err)
			}
			hydrated[candidate.ChunkID] = candidate
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate hydrated candidates: %w", err)
		}
		_ = rows.Close()
	}

	return hydrated, nil
}

func FetchChunkWindow(ctx context.Context, database Executor, documentID string, centerIndex int, expand int) ([]ChunkWindowItem, error) {
	if isNilHandle(database) {
		return nil, fmt.Errorf("database is nil")
	}
	documentID = strings.TrimSpace(documentID)
	if documentID == "" {
		return nil, fmt.Errorf("document id is empty")
	}
	if expand < 0 {
		expand = 0
	}

	start := max(centerIndex-expand, 0)
	end := centerIndex + expand

	rows, err := database.QueryContext(ctx, `
SELECT chunk_index, text
FROM chunks
WHERE document_id = ?
  AND chunk_index >= ?
  AND chunk_index <= ?
ORDER BY chunk_index ASC`, documentID, start, end)
	if err != nil {
		return nil, fmt.Errorf("fetch chunk window: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	out := make([]ChunkWindowItem, 0, end-start+1)
	for rows.Next() {
		var item ChunkWindowItem
		if err := rows.Scan(&item.ChunkIndex, &item.Text); err != nil {
			return nil, fmt.Errorf("scan chunk window row: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chunk window rows: %w", err)
	}

	return out, nil
}

// rowScanner is the subset of *sql.Row and *sql.Rows that scanCandidate needs.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanCandidate reads one row projected with candidateColumns plus the trailing
// channel-specific destinations, so the projection and the scan never drift apart. The
// stored attributes object is decoded with numbers kept as json.Number, so an integer
// attribute is returned as the integer it was stored as.
func scanCandidate(row rowScanner, extra ...any) (Candidate, error) {
	var c Candidate
	var attributes string

	dest := []any{
		&c.ChunkID, &c.DocumentID, &c.ExternalID, &c.Title, &c.LocalPath, &c.ContainerKey, &c.SourceURL,
		&c.LastModifiedAt, &c.ChunkText, &c.ChunkIndex, &c.Host, &c.CanonicalURL,
		&c.CreatedByName, &c.ModifiedByName, &c.Attachments, &c.Comments,
		&c.SourceID, &c.SourceType, &c.Revision,
		&c.CreatedAt, &c.ParentID, &attributes, &c.Section, &c.SectionIndex,
	}
	dest = append(dest, extra...)

	if err := row.Scan(dest...); err != nil {
		return Candidate{}, err
	}
	decoded, err := decodeAttributes(attributes)
	if err != nil {
		return Candidate{}, err
	}
	c.Attributes = decoded

	return c, nil
}

func encodeFloat32Vector(vector []float32) []byte {
	buf := make([]byte, len(vector)*4)
	for i, v := range vector {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func decodeFloat32Vector(blob []byte, dim int) []float32 {
	if dim <= 0 || len(blob) != dim*4 {
		return nil
	}
	out := make([]float32, dim)
	for i := range dim {
		bits := binary.LittleEndian.Uint32(blob[i*4:])
		out[i] = math.Float32frombits(bits)
	}
	return out
}

func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		av := float64(a[i])
		bv := float64(b[i])
		dot += av * bv
		na += av * av
		nb += bv * bv
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func randomID(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CountChunksOutsideSourcesWithoutEmbedding counts the chunks of documents that belong to
// none of the listed sources and have no vector for the named identity.
func CountChunksOutsideSourcesWithoutEmbedding(ctx context.Context, database *sql.DB, sourceIDs []string, name string) (int, error) {
	if database == nil {
		return 0, fmt.Errorf("database is nil")
	}
	if len(sourceIDs) == 0 {
		return 0, fmt.Errorf("no source ids given")
	}

	args := make([]any, 0, len(sourceIDs)+1)
	args = append(args, name)
	for _, id := range sourceIDs {
		args = append(args, id)
	}

	const query = `SELECT COUNT(*) FROM chunks c JOIN documents d ON d.id = c.document_id
WHERE NOT EXISTS (SELECT 1 FROM embeddings e WHERE e.chunk_id = c.id AND e.name = ?)
  AND d.source_id NOT IN (`
	var count int
	if err := database.QueryRowContext(ctx, query+questionMarks(len(sourceIDs))+`)`, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("count chunks outside sources without embeddings: %w", err)
	}

	return count, nil
}
