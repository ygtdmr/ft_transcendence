package integration_test

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"gorm.io/gorm"

	repository "github.com/melmut-42/ft_transcendence/backend/auth-service/internal/repository/postgres"
)

// testORM returns the GORM handle the repositories use, on the test's pool.
func testORM(pool *pgxpool.Pool) *gorm.DB {
	db, err := repository.NewORM(pool)
	if err != nil {
		panic(err)
	}
	return db
}
