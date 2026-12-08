package postgres

import (
	"context"
	"errors"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.AccountDeletionStore = (*AuthRepository)(nil)

// BeginAccountDeletion records the operation, sets the account to DELETING and
// revokes every session and refresh-token family in one transaction.
//
// The account row is locked first, so concurrent Begins for one user and
// session creation (which share-locks the same row) are serialized.
//
// Errors:
//
//   - service.ErrDeletionOperationConflict, service.ErrDeletionConflict,
//     service.ErrNotFound: nothing was written.
//   - service.ErrUnavailable or other database errors.
func (r *AuthRepository) BeginAccountDeletion(ctx context.Context, operationID string, userID int64) (service.DeletionBegin, error) {
	var result service.DeletionBegin
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var accounts []userRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", userID).
			Limit(1).Find(&accounts).Error; err != nil {
			return err
		}

		var stored accountDeletionRow
		err := tx.Where("operation_id = ?", operationID).Take(&stored).Error
		switch {
		case err == nil && stored.UserID == userID:
			result = service.DeletionBegin{Deletion: stored.deletion()}
			return nil
		case err == nil:
			return service.ErrDeletionOperationConflict
		case !notFound(err):
			return err
		}

		var others int64
		if err := tx.Model(&accountDeletionRow{}).Where("user_id = ?", userID).Count(&others).Error; err != nil {
			return err
		}
		if others > 0 {
			return service.ErrDeletionConflict
		}
		if len(accounts) == 0 {
			return service.ErrNotFound
		}

		stored = accountDeletionRow{UserID: userID, OperationID: operationID, State: model.DeletionBegun}
		if err := tx.Select("user_id", "operation_id", "state").Clauses(clause.Returning{}).
			Create(&stored).Error; err != nil {
			if isUniqueViolation(err) {
				return service.ErrDeletionConflict
			}
			return err
		}
		if err := tx.Model(&userRow{}).Where("id = ?", userID).Updates(map[string]any{
			"status": model.AccountDeleting, "updated_at": gorm.Expr("now()"),
		}).Error; err != nil {
			return err
		}
		revoked, err := revokeAccountSessions(tx, userID)
		if err != nil {
			return err
		}
		result = service.DeletionBegin{Deletion: stored.deletion(), Created: true, RevokedSessions: revoked}
		return nil
	})
	if err != nil {
		return service.DeletionBegin{}, deletionError(err)
	}

	return result, nil
}

// revokeAccountSessions revokes every open session and refresh token of the
// account and queues one ACCOUNT_DELETED notification per newly revoked session.
// Sessions revoked earlier keep their original notification.
func revokeAccountSessions(tx *gorm.DB, userID int64) ([]string, error) {
	var sessions []sessionRow
	if err := tx.Model(&sessions).Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", gorm.Expr("now()")).Error; err != nil {
		return nil, err
	}
	revoked := make([]string, 0, len(sessions))
	for _, session := range sessions {
		revoked = append(revoked, session.ID)
	}
	family := tx.Session(&gorm.Session{NewDB: true}).Model(&sessionRow{}).Select("id").Where("user_id = ?", userID)
	if err := tx.Model(&refreshTokenRow{}).Where("session_id IN (?)", family).
		Update("revoked_at", gorm.Expr("COALESCE(revoked_at, now())")).Error; err != nil {
		return nil, err
	}
	if err := enqueueSessionRevocations(tx, revoked, "ACCOUNT_DELETED"); err != nil {
		return nil, err
	}

	return revoked, nil
}

// CompleteAccountDeletion removes the account of a BEGUN operation. Deleting
// the users row cascades to sessions, refresh tokens, the Google link and the
// provisioning operation. Queued revocation notifications are kept.
//
// Errors:
//
//   - service.ErrDeletionNotFound: Begin has not recorded operationID.
//   - service.ErrUnavailable or other database errors.
func (r *AuthRepository) CompleteAccountDeletion(ctx context.Context, operationID string) (model.AccountDeletion, error) {
	var stored accountDeletionRow
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("operation_id = ?", operationID).Take(&stored).Error
		if notFound(err) {
			return service.ErrDeletionNotFound
		}
		if err != nil || stored.State == model.DeletionCompleted {
			return err
		}
		if err := tx.Where("id = ? AND status = ?", stored.UserID, model.AccountDeleting).Delete(&userRow{}).Error; err != nil {
			return err
		}
		return tx.Model(&stored).Clauses(clause.Returning{}).Where("operation_id = ?", operationID).
			Updates(map[string]any{"state": model.DeletionCompleted, "completed_at": gorm.Expr("now()")}).Error
	})
	if err != nil {
		return model.AccountDeletion{}, deletionError(err)
	}

	return stored.deletion(), nil
}

func deletionError(err error) error {
	switch {
	case errors.Is(err, service.ErrDeletionOperationConflict),
		errors.Is(err, service.ErrDeletionConflict),
		errors.Is(err, service.ErrDeletionNotFound),
		errors.Is(err, service.ErrNotFound):
		return err
	}

	return classifyUnavailable(err)
}
