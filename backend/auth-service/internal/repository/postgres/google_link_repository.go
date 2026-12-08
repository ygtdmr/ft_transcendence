package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm/clause"
)

var (
	_ service.GoogleAccountStore = (*AuthRepository)(nil)
	_ service.OAuthStateConsumer = (*AuthRepository)(nil)
	_ service.GoogleLinkTx       = (*authTx)(nil)
)

const providerGoogle = "google"

// ConsumeOAuthState marks an unexpired, unused state as consumed exactly once.
func (r *AuthRepository) ConsumeOAuthState(ctx context.Context, stateHash string) (bool, error) {
	result := r.db.WithContext(ctx).Model(&oauthStateRow{}).
		Where("state_hash = ? AND consumed_at IS NULL AND expires_at > now()", stateHash).
		Update("consumed_at", clause.Expr{SQL: "now()"})
	if result.Error != nil {
		return false, classifyUnavailable(result.Error)
	}

	return result.RowsAffected == 1, nil
}

// FindGoogleUser returns the account linked to a Google subject.
//
// Errors:
//
//   - service.ErrNotFound: no account is linked to subject.
func (r *AuthRepository) FindGoogleUser(ctx context.Context, subject string) (model.User, error) {
	return findUser(r.db.WithContext(ctx).Table("oauth_links AS l").Select("u.*").
		Joins("JOIN users u ON u.id = l.user_id").Where("l.provider = ? AND l.subject = ?", providerGoogle, subject))
}

// LinkGoogle links subject to an existing account.
//
// Errors:
//
//   - service.ErrGoogleSubjectTaken: subject is linked to another account.
//   - service.ErrGoogleAccountLinked: the account is linked to another subject.
func (r *AuthRepository) LinkGoogle(ctx context.Context, subject string, userID int64) error {
	db := r.db.WithContext(ctx)
	result := db.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&oauthLinkRow{Provider: providerGoogle, Subject: subject, UserID: userID})
	if result.Error != nil {
		return classifyUnavailable(result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var linked oauthLinkRow
	err := db.Select("user_id").Where("provider = ? AND subject = ?", providerGoogle, subject).Take(&linked).Error
	switch {
	case err == nil && linked.UserID == userID:
		return nil
	case err == nil:
		return service.ErrGoogleSubjectTaken
	case notFound(err):
		return service.ErrGoogleAccountLinked
	default:
		return classifyUnavailable(err)
	}
}

// CreateGoogleLink links subject to an account created in the same transaction.
func (t *authTx) CreateGoogleLink(ctx context.Context, subject string, userID int64) error {
	err := t.in(ctx).Create(&oauthLinkRow{Provider: providerGoogle, Subject: subject, UserID: userID}).Error
	if isUniqueViolation(err) {
		return service.ErrGoogleSubjectTaken
	}

	return err
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
