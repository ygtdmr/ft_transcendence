package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/melmut-42/ft_transcendence/backend/stats-service/internal/service"
	"gorm.io/gorm"
)

const deletedUsername = "deleted_user"

var _ service.CleanupStore = (*AccountCleanupRepository)(nil)

// AccountCleanupRepository removes deleted users from Stats records.
type AccountCleanupRepository struct {
	db *gorm.DB
}

// NewAccountCleanup returns a cleanup store on db (see NewORM).
func NewAccountCleanup(db *gorm.DB) *AccountCleanupRepository {
	return &AccountCleanupRepository{db: db}
}

// CleanUp implements service.CleanupStore.
func (r *AccountCleanupRepository) CleanUp(ctx context.Context, operationID string, userID int64) (service.CleanupReceipt, bool, error) {
	var receipt service.CleanupReceipt
	var created bool
	err := inTransaction(ctx, r.db, func(tx *gorm.DB) error {
		var err error
		receipt, created, err = applyCleanup(tx, operationID, userID)
		return err
	})
	if err != nil {
		return service.CleanupReceipt{}, false, cleanupError(err)
	}

	return receipt, created, nil
}

func applyCleanup(tx *gorm.DB, operationID string, userID int64) (service.CleanupReceipt, bool, error) {
	if err := lockUser(tx, userID); err != nil {
		return service.CleanupReceipt{}, false, err
	}
	receipt := service.CleanupReceipt{OperationID: operationID, UserID: userID}
	var stored deletedUserRow
	err := tx.Where("operation_id = ?", operationID).Take(&stored).Error
	if err == nil {
		if stored.UserID != userID {
			return service.CleanupReceipt{}, false, service.ErrOperationConflict
		}
		receipt.CompletedAt = stored.CompletedAt
		return receipt, false, nil
	}
	if !notFound(err) {
		return service.CleanupReceipt{}, false, err
	}
	deleted, err := isDeleted(tx, userID)
	if err != nil {
		return service.CleanupReceipt{}, false, err
	}
	if deleted {
		return service.CleanupReceipt{}, false, service.ErrDeletionConflict
	}

	row := deletedUserRow{UserID: userID, OperationID: operationID}
	if err := tx.Create(&row).Error; err != nil {
		return service.CleanupReceipt{}, false, err
	}
	receipt.CompletedAt = row.CompletedAt
	if err := tx.Where("user_id = ?", userID).Delete(&userStatsRow{}).Error; err != nil {
		return service.CleanupReceipt{}, false, err
	}
	if err := tx.Model(&participantRow{}).Where("user_id = ?", userID).
		Updates(map[string]any{"user_id": nil, "username": deletedUsername}).Error; err != nil {
		return service.CleanupReceipt{}, false, err
	}
	if err := tx.Model(&penaltyRow{}).Where("user_id = ?", userID).Update("user_id", nil).Error; err != nil {
		return service.CleanupReceipt{}, false, err
	}

	return receipt, true, nil
}

func cleanupError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "deleted_users_operation_unique" {
		return service.ErrOperationConflict
	}

	return classify(err)
}

// lockUser serializes cleanup and event ingestion for one user until the
// transaction ends. Callers holding several users lock them in user_id order.
// PostgreSQL advisory locks have no ORM form, so this one statement is SQL.
func lockUser(tx *gorm.DB, userID int64) error {
	return tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('stats-user:' || ?::bigint::text, 0))`, userID).Error
}

func isDeleted(tx *gorm.DB, userID int64) (bool, error) {
	var count int64
	err := tx.Model(&deletedUserRow{}).Where("user_id = ?", userID).Limit(1).Count(&count).Error

	return count > 0, err
}
