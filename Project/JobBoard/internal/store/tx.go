package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type Queries = db.Queries

func (s *Store) WriteTx(ctx context.Context, fn func(q *Queries) error) error {
	return s.Task.write(ctx, fn)
}

func (s *Store) ReadTx(ctx context.Context, fn func(q *Queries) error) error {
	return runTx(ctx, s.Task.Reader, &sql.TxOptions{ReadOnly: true}, fn)
}

func (s *Store) SecurityWriteTx(ctx context.Context, fn func(q *Queries) error) error {
	return s.Security.write(ctx, fn)
}

func (s *Store) SecurityReadTx(ctx context.Context, fn func(q *Queries) error) error {
	return runTx(ctx, s.Security.Reader, &sql.TxOptions{ReadOnly: true}, fn)
}

func runTx(ctx context.Context, pool *sql.DB, opts *sql.TxOptions, fn func(q *Queries) error) error {
	return withTx(ctx, pool, opts, func(tx *sql.Tx) error { return fn(db.New(tx)) })
}

func withTx(ctx context.Context, pool *sql.DB, opts *sql.TxOptions, fn func(tx *sql.Tx) error) (err error) {
	tx, err := pool.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("store: begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("store: rollback: %w", rollbackErr))
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	committed = true
	return nil
}
