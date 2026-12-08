package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.RevocationRepository = (*AuthRepository)(nil)

// enqueueSessionRevocations queues one notification per revoked session in ids.
// A session already queued keeps its first notification. An empty cause keeps
// the column default.
func enqueueSessionRevocations(tx *gorm.DB, ids []string, cause string) error {
	var sessions []sessionRow
	if err := tx.Where("id IN ?", ids).Find(&sessions).Error; err != nil || len(sessions) == 0 {
		return err
	}
	rows := make([]sessionRevocationRow, 0, len(sessions))
	for _, session := range sessions {
		rows = append(rows, sessionRevocationRow{SessionID: session.ID, UserID: session.UserID,
			Cause: cause, RevokedAt: *session.RevokedAt})
	}
	columns := []string{"session_id", "user_id", "revoked_at"}
	if cause != "" {
		columns = append(columns, "cause")
	}

	return tx.Select(columns).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "session_id"}}, DoNothing: true}).
		Create(&rows).Error
}

// PendingSessionRevocations reads a bounded batch for idempotent delivery.
func (r *AuthRepository) PendingSessionRevocations(ctx context.Context, limit int) ([]service.SessionRevocation, error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("revocation batch limit must be between 1 and 1000")
	}
	var rows []sessionRevocationRow
	if err := r.db.WithContext(ctx).Where("delivered_at IS NULL AND next_attempt_at <= now()").
		Order("next_attempt_at, revoked_at, session_id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	var pending []service.SessionRevocation
	for _, row := range rows {
		pending = append(pending, service.SessionRevocation{SessionID: row.SessionID, UserID: row.UserID,
			Cause: row.Cause, RevokedAt: row.RevokedAt.UTC(), NextAttemptAt: row.NextAttemptAt.UTC()})
	}
	return pending, nil
}

// MarkSessionRevocationDelivered retains the first successful delivery timestamp.
func (r *AuthRepository) MarkSessionRevocationDelivered(ctx context.Context, id string) error {
	return oneRow(r.db.WithContext(ctx).Model(&sessionRevocationRow{}).Where("session_id = ?", id).
		Update("delivered_at", gorm.Expr("COALESCE(delivered_at, now())")))
}

// ScheduleSessionRevocationRetry delays a pending event without changing delivered events.
func (r *AuthRepository) ScheduleSessionRevocationRetry(ctx context.Context, id string, next time.Time) error {
	return oneRow(r.db.WithContext(ctx).Model(&sessionRevocationRow{}).Where("session_id = ?", id).
		Update("next_attempt_at", gorm.Expr("CASE WHEN delivered_at IS NULL THEN ? ELSE next_attempt_at END", next)))
}

// oneRow returns service.ErrNotFound unless result changed exactly one row.
func oneRow(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return service.ErrNotFound
	}
	return nil
}
