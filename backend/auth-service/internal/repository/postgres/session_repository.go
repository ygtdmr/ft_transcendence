package postgres

import (
	"context"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
)

var (
	_ service.SessionRepository = (*AuthRepository)(nil)
	_ service.SessionTx         = (*authTx)(nil)
	_ service.AccountReader     = (*AuthRepository)(nil)
)

// FindUserByEmail matches the unique case-insensitive email index.
func (r *AuthRepository) FindUserByEmail(ctx context.Context, email string) (model.User, error) {
	return findUser(r.db.WithContext(ctx).Where("lower(email) = lower(?)", email))
}

// FindAccount reads one account by id.
//
// Errors:
//
//   - service.ErrNotFound: no account has this id.
//   - service.ErrUnavailable: the database could not be reached.
//   - Other database errors.
func (r *AuthRepository) FindAccount(ctx context.Context, id int64) (model.User, error) {
	return findUser(r.db.WithContext(ctx).Where("id = ?", id))
}

func findUser(query *gorm.DB) (model.User, error) {
	var row userRow
	if err := query.Take(&row).Error; err != nil {
		return model.User{}, sessionError(err)
	}

	return row.user(), nil
}

// FindSessionUser reads session revocation state together with its account,
// in one statement.
func (r *AuthRepository) FindSessionUser(ctx context.Context, id string) (model.User, model.Session, error) {
	var row struct {
		User             userRow    `gorm:"embedded"`
		SessionID        string     `gorm:"column:session_id"`
		SessionCreatedAt time.Time  `gorm:"column:session_created_at"`
		SessionRevokedAt *time.Time `gorm:"column:session_revoked_at"`
	}
	err := r.db.WithContext(ctx).Table("sessions AS s").
		Select("u.*, s.id::text AS session_id, s.created_at AS session_created_at, s.revoked_at AS session_revoked_at").
		Joins("JOIN users u ON u.id = s.user_id").Where("s.id = ?", id).Take(&row).Error
	if err != nil {
		return model.User{}, model.Session{}, sessionError(err)
	}
	session := sessionRow{ID: row.SessionID, UserID: row.User.ID, CreatedAt: row.SessionCreatedAt,
		RevokedAt: row.SessionRevokedAt}

	return row.User.user(), session.session(), nil
}

// WithSessionTransaction uses the same transaction writes as registration.
func (r *AuthRepository) WithSessionTransaction(ctx context.Context, fn func(service.SessionTx) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&authTx{tx: tx})
	})
}

func sessionError(err error) error {
	if notFound(err) {
		return service.ErrNotFound
	}
	return classifyUnavailable(err)
}
