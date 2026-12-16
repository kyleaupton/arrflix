package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	apperrors "github.com/kyleaupton/arrflix/internal/errors"
)

// Batch makes the transactions of the context it is put on record their
// configuration events under ID.
type Batch struct {
	ID uuid.UUID
	// Around runs in the transaction, around the write, and must call write
	// unless it refuses.
	Around func(ctx context.Context, r *Repository, write func() error) error
}

type batchKey struct{}

// WithBatch returns ctx carrying b, for InTx to apply.
func WithBatch(ctx context.Context, b Batch) context.Context {
	return context.WithValue(ctx, batchKey{}, b)
}

// newBatchID is where a transaction's batch id comes from: every configuration
// event one transaction records shares it.
func newBatchID() uuid.UUID { return uuid.New() }

// InTx runs fn inside a database transaction.
//
// The *Repository passed to fn is a transactional view of the receiver: its Q
// is bound to the transaction, so every Q-backed repo method called on it
// participates in the same tx. Pool is carried through unchanged, so any code
// that reaches for a fresh connection via Pool bypasses the tx — use Q-backed
// methods (i.e., the regular repo methods) for everything that should be
// atomic.
//
// If fn returns nil, the tx is committed; any commit error is wrapped via
// apperrors.FromPg. If fn returns non-nil, the tx is rolled back and fn's
// error is returned unchanged (it's already typed by the callee). The
// BeginTx error is also wrapped via apperrors.FromPg.
//
// A Batch on ctx (WithBatch) names the transaction's batch and wraps fn;
// otherwise the transaction is a batch of its own.
//
// Default isolation is pgx's default (read committed), which is the right
// choice for the common case. If a callsite needs Serializable, add a
// dedicated helper rather than parameterizing this one.
func (r *Repository) InTx(ctx context.Context, fn func(*Repository) error) error {
	tx, err := r.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return apperrors.FromPg(err, "begin tx")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	txRepo := &Repository{
		Pool:    r.Pool,
		Q:       r.Q.WithTx(tx),
		inTx:    true,
		batchID: newBatchID(),
	}

	write := func() error { return fn(txRepo) }
	if batch, ok := ctx.Value(batchKey{}).(Batch); ok {
		txRepo.batchID = batch.ID
		err = batch.Around(ctx, txRepo, write)
	} else {
		err = write()
	}
	if err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return apperrors.FromPg(err, "commit tx")
	}
	return nil
}
