package integration_test

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"gorm.io/gorm"

	userpostgres "github.com/melmut-42/ft_transcendence/backend/user-service/internal/repository/postgres"
)

// testORM returns the GORM handle the repositories use, on the test's pool.
func testORM(pool *pgxpool.Pool) *gorm.DB {
	db, err := userpostgres.NewORM(pool)
	if err != nil {
		panic(err)
	}
	return db
}
