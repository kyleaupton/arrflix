package repo

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
)

type Repository struct {
	Pool *pgxpool.Pool
	Q    *dbgen.Queries

	// inTx marks a repository handed out by InTx.
	inTx bool
	// batchID is the batch every configuration event recorded through this
	// repository belongs to: one per InTx.
	batchID uuid.UUID
	// undoesBatchID is set on an undo's transaction: the batch it reverses.
	undoesBatchID *uuid.UUID
}

// InTransaction reports whether r is the transactional view InTx hands to its
// callback. Writes that must commit or roll back with the change they describe
// (activity events) refuse a repository that isn't.
func (r *Repository) InTransaction() bool { return r.inTx }

// BatchID is the batch the configuration events recorded through r belong to.
// InTx gives each transaction a fresh one unless its context carries a Batch; it is uuid.Nil outside a
// transaction.
func (r *Repository) BatchID() uuid.UUID { return r.batchID }

// UndoesBatchID is the batch this transaction is undoing, or nil.
func (r *Repository) UndoesBatchID() *uuid.UUID { return r.undoesBatchID }

// MarkUndoOf records that this transaction undoes batch, so the events it
// records name it.
func (r *Repository) MarkUndoOf(batch uuid.UUID) { r.undoesBatchID = &batch }

func New(pool *pgxpool.Pool) *Repository {
	return &Repository{
		Pool: pool,
		Q:    dbgen.New(pool),
	}
}
