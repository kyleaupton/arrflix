package repo

import (
	"github.com/jackc/pgx/v5/pgxpool"
	dbgen "github.com/kyleaupton/arrflix/internal/db/sqlc"
)

type Repository struct {
	Pool *pgxpool.Pool
	Q    *dbgen.Queries

	// inTx marks a repository handed out by InTx.
	inTx bool
}

// InTransaction reports whether r is the transactional view InTx hands to its
// callback. Writes that must commit or roll back with the change they describe
// (activity events) refuse a repository that isn't.
func (r *Repository) InTransaction() bool { return r.inTx }

func New(pool *pgxpool.Pool) *Repository {
	return &Repository{
		Pool: pool,
		Q:    dbgen.New(pool),
	}
}
