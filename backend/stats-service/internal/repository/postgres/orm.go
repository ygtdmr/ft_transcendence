package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// NewORM returns the GORM handle every repository uses. It runs on pool, so the
// connections keep the pool's limits and the search_path limited to Schema;
// closing pool closes it too.
//
// Errors:
//
//   - GORM could not initialize the dialector on the pool.
func NewORM(pool *pgxpool.Pool) (*gorm.DB, error) {
	return gorm.Open(postgres.New(postgres.Config{Conn: stdlib.OpenDBFromPool(pool)}), &gorm.Config{
		Logger:                 logger.Discard,
		SkipDefaultTransaction: true,
		DisableAutomaticPing:   true,
		NowFunc:                func() time.Time { return time.Now().UTC() },
	})
}

// inTransaction runs fn in one transaction and rolls it back when fn fails or
// ctx ends.
func inTransaction(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	return db.WithContext(ctx).Transaction(fn)
}

func notFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}
