package postgres

import (
	"context"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
)

var _ service.OAuthStateStore = (*AuthRepository)(nil)

// CreateOAuthState stores one state hash and removes states that expired, in
// one transaction.
//
// Errors:
//
//   - service.ErrUnavailable or other database errors.
func (r *AuthRepository) CreateOAuthState(ctx context.Context, stateHash string, expiresAt time.Time) error {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at < now()").Delete(&oauthStateRow{}).Error; err != nil {
			return err
		}
		return tx.Select("state_hash", "expires_at").
			Create(&oauthStateRow{StateHash: stateHash, ExpiresAt: expiresAt}).Error
	})

	return classifyUnavailable(err)
}
