package postgres

import (
	"context"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// forUpdate locks the selected rows until the transaction ends.
var forUpdate = clause.Locking{Strength: "UPDATE"}

// FindRefreshToken locks the family first, then rereads and locks its token.
// This ordering serializes rotation, reuse detection and logout without deadlocks.
func (t *authTx) FindRefreshToken(ctx context.Context, hash string) (model.RefreshToken, model.Session, error) {
	tx := t.in(ctx)
	var family refreshTokenRow
	if err := tx.Select("session_id").Where("token_hash = ?", hash).Take(&family).Error; err != nil {
		return model.RefreshToken{}, model.Session{}, sessionError(err)
	}
	var session sessionRow
	if err := tx.Clauses(forUpdate).Where("id = ?", family.SessionID).Take(&session).Error; err != nil {
		return model.RefreshToken{}, model.Session{}, sessionError(err)
	}
	var token refreshTokenRow
	if err := tx.Clauses(forUpdate).Where("token_hash = ?", hash).Take(&token).Error; err != nil {
		return model.RefreshToken{}, model.Session{}, sessionError(err)
	}

	return token.token(), session.session(), nil
}

// RotateRefreshToken consumes a locked token after its replacement was inserted.
func (t *authTx) RotateRefreshToken(ctx context.Context, id, replacementID string, now time.Time) error {
	result := t.in(ctx).Model(&refreshTokenRow{}).
		Where("id = ? AND rotated_at IS NULL AND revoked_at IS NULL", id).
		Updates(map[string]any{"rotated_at": now, "replaced_by": replacementID, "revoked_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return service.ErrNotFound
	}
	return nil
}

// RevokeSession locks the family and preserves any earlier revocation timestamp.
func (t *authTx) RevokeSession(ctx context.Context, id string, now time.Time) error {
	tx := t.in(ctx)
	result := tx.Model(&sessionRow{}).Where("id = ?", id).
		Update("revoked_at", gorm.Expr("COALESCE(revoked_at, ?)", now))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return service.ErrNotFound
	}
	if err := tx.Model(&refreshTokenRow{}).Where("session_id = ?", id).
		Update("revoked_at", gorm.Expr("COALESCE(revoked_at, ?)", now)).Error; err != nil {
		return err
	}
	return enqueueSessionRevocations(tx, []string{id}, "")
}
