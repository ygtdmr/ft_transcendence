package postgres

import (
	"context"
	"errors"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	_ service.ProvisioningRepository = (*AuthRepository)(nil)
	_ service.ProvisioningTx         = (*authTx)(nil)
)

// CreateProvisioningOperation stores the operation in the account's creation transaction.
func (t *authTx) CreateProvisioningOperation(ctx context.Context, operation model.ProvisioningOperation) error {
	return t.in(ctx).Select("user_id", "operation_id", "username", "account_created_at").
		Create(&provisioningRow{UserID: operation.UserID, OperationID: operation.OperationID,
			Username: operation.Username, AccountCreatedAt: operation.AccountCreatedAt}).Error
}

// ProvisioningOperation reads the stored operation for userID.
//
// Errors:
//
//   - service.ErrNotFound: no operation exists for userID.
//   - service.ErrUnavailable or other database errors.
func (r *AuthRepository) ProvisioningOperation(ctx context.Context, userID int64) (model.ProvisioningOperation, error) {
	var row provisioningRow
	if err := r.db.WithContext(ctx).Where("user_id = ?", userID).Take(&row).Error; err != nil {
		return model.ProvisioningOperation{}, sessionError(err)
	}

	return model.ProvisioningOperation{UserID: row.UserID, OperationID: row.OperationID, Username: row.Username,
		AccountCreatedAt: row.AccountCreatedAt.UTC(), State: row.State, Attempts: row.Attempts}, nil
}

// ActivateProvisionedAccount completes the operation and activates the account atomically.
//
// It locks the operation, then marks it COMPLETED and moves the account from
// PROVISIONING to ACTIVE. Repeating it for an ACTIVE account is a no-op.
//
// Errors:
//
//   - service.ErrNotFound: the operation does not match, is FAILED, or the
//     account is gone or DELETING.
//   - service.ErrUnavailable or other database errors.
func (r *AuthRepository) ActivateProvisionedAccount(ctx context.Context, userID int64, operationID string) (model.User, error) {
	var user model.User
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation provisioningRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("state").
			Where("user_id = ? AND operation_id = ?", userID, operationID).Take(&operation).Error; err != nil {
			return err
		}
		if operation.State == model.ProvisioningFailed {
			return service.ErrNotFound
		}
		if err := tx.Model(&provisioningRow{}).Where("user_id = ?", userID).Updates(map[string]any{
			"state":        model.ProvisioningCompleted,
			"completed_at": gorm.Expr("COALESCE(completed_at, now())"),
			"updated_at":   gorm.Expr("now()"),
			"last_error":   nil,
		}).Error; err != nil {
			return err
		}
		var rows []userRow
		if err := tx.Model(&rows).Clauses(clause.Returning{}).
			Where("id = ? AND status IN ?", userID, []string{model.AccountProvisioning, model.AccountActive}).
			Updates(map[string]any{
				"status":     model.AccountActive,
				"updated_at": gorm.Expr("CASE WHEN status = ? THEN updated_at ELSE now() END", model.AccountActive),
			}).Error; err != nil {
			return err
		}
		if len(rows) != 1 {
			return service.ErrNotFound
		}
		user = rows[0].user()
		return nil
	})
	if notFound(err) || errors.Is(err, service.ErrNotFound) {
		return model.User{}, service.ErrNotFound
	}
	if err != nil {
		return model.User{}, classifyUnavailable(err)
	}

	return user, nil
}

// RecordProvisioningAttempt counts an unsuccessful attempt for a PENDING operation.
func (r *AuthRepository) RecordProvisioningAttempt(ctx context.Context, userID int64, code string, terminal bool) error {
	updates := map[string]any{
		"attempts":   gorm.Expr("attempts + 1"),
		"last_error": code,
		"updated_at": gorm.Expr("now()"),
	}
	if terminal {
		updates["state"] = model.ProvisioningFailed
	}
	err := r.db.WithContext(ctx).Model(&provisioningRow{}).
		Where("user_id = ? AND state = ?", userID, model.ProvisioningPending).Updates(updates).Error

	return classifyUnavailable(err)
}

// DiscardProvisionalAccount deletes a PROVISIONING account; its operation is
// removed with it. ACTIVE and DELETING accounts are never touched.
func (r *AuthRepository) DiscardProvisionalAccount(ctx context.Context, userID int64) error {
	err := r.db.WithContext(ctx).Where("id = ? AND status = ?", userID, model.AccountProvisioning).
		Delete(&userRow{}).Error

	return classifyUnavailable(err)
}
