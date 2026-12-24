package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// TxFunc executes a unit of work against a transaction-scoped Querier.
type TxFunc func(q store.Querier) error

// TxRunner runs callbacks inside a database transaction.
type TxRunner interface {
	WithTx(ctx context.Context, fn TxFunc) error
}

// SQLTxRunner executes transactions against a *sql.DB using sqlc Queries.
type SQLTxRunner struct {
	db *sql.DB
}

// NewSQLTxRunner constructs a SQLTxRunner backed by db.
func NewSQLTxRunner(db *sql.DB) *SQLTxRunner {
	return &SQLTxRunner{db: db}
}

// WithTx begins a transaction, runs fn with a tx-bound store.Querier, and commits or rolls back.
func (r *SQLTxRunner) WithTx(ctx context.Context, fn TxFunc) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	q := store.New(tx)
	if err := fn(q); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			return fmt.Errorf("rollback tx after %w: %w", err, rbErr)
		}
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}
