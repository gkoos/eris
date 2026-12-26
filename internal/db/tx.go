package db

import (
	"context"
	"database/sql"
	"fmt"
)

// Executor is the part of *sql.DB and *sql.Tx the store's helpers use. A helper given a
// *sql.Tx joins the caller's transaction, so several of them publish or roll back together;
// given a *sql.DB it commits on its own.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// isNilHandle reports whether an Executor is missing. A nil *sql.DB or *sql.Tx stored in the
// interface is not == nil, so the check looks inside it.
func isNilHandle(ex Executor) bool {
	if ex == nil {
		return true
	}
	switch handle := ex.(type) {
	case *sql.DB:
		return handle == nil
	case *sql.Tx:
		return handle == nil
	case *sql.Conn:
		return handle == nil
	}

	return false
}

// InTransaction runs fn in one write transaction and commits only when fn returns nil.
// Everything fn does must go through tx: a statement on the database itself would wait for
// this transaction's write lock and fail with a busy error.
func InTransaction(ctx context.Context, database *sql.DB, fn func(tx *sql.Tx) error) error {
	if database == nil {
		return fmt.Errorf("database is nil")
	}

	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}

	return nil
}

// InReadSnapshot runs fn against one consistent view of the index: every read inside it sees
// the same committed state, even when a publish lands in between. It uses a deferred
// transaction on a dedicated connection, so it never takes the write lock that
// BeginTx's immediate mode would, and a reader cannot block a publish. Do not call a
// network service from fn, because the snapshot would be held open meanwhile.
func InReadSnapshot(ctx context.Context, database *sql.DB, fn func(ex Executor) error) error {
	if database == nil {
		return fmt.Errorf("database is nil")
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		return fmt.Errorf("take read connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		return fmt.Errorf("begin read snapshot: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") }()

	return fn(conn)
}

// withTransaction runs fn in the caller's transaction when ex is one, and in a transaction
// of its own when ex is a database.
func withTransaction(ctx context.Context, ex Executor, fn func(tx *sql.Tx) error) error {
	if isNilHandle(ex) {
		return fmt.Errorf("database is nil")
	}

	switch handle := ex.(type) {
	case *sql.Tx:
		return fn(handle)
	case *sql.DB:
		return InTransaction(ctx, handle, fn)
	default:
		return fmt.Errorf("unsupported database handle %T", ex)
	}
}
