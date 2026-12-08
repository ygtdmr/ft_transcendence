package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.UsernameStore = (*UsernameRepository)(nil)

// UsernameRepository renames profiles and records their outbox events.
type UsernameRepository struct {
	db *gorm.DB
}

// NewUsernames returns a username store on db (see NewORM).
func NewUsernames(db *gorm.DB) *UsernameRepository {
	return &UsernameRepository{db: db}
}

// Rename implements service.UsernameStore.
//
// Under the account lock that provisioning, avatar changes and deletion take,
// it updates the username and records user.profile.updated in the same
// transaction. An identical username changes nothing and records no event.
// The case-insensitive unique index decides concurrent renames to one name:
// the loser gets service.ErrUsernameTaken.
func (r *UsernameRepository) Rename(ctx context.Context, userID int64, username string,
	event service.ProfileEventBuilder) error {
	err := runTx(ctx, r.db, func(tx *gorm.DB) error {
		return rename(tx, userID, username, event)
	})
	if err == nil {
		return nil
	}
	var commit *commitError
	switch {
	case isUniqueViolation(err, usernameKey):
		return service.ErrUsernameTaken
	case errors.As(err, &commit):
		return fmt.Errorf("%w: %w", service.ErrOutcomeUnknown, classify(commit.err))
	}

	return classify(err)
}

func rename(tx *gorm.DB, userID int64, username string, event service.ProfileEventBuilder) error {
	if err := lockAccount(tx, userID); err != nil {
		return err
	}
	if err := ensureNotDeleted(tx, userID); err != nil {
		return err
	}
	row, err := lockedProfile(tx, userID)
	if err != nil || row.Username == username {
		return err
	}
	if err := tx.Model(&profileRow{}).Where("user_id = ?", userID).Update("username", username).Error; err != nil {
		return err
	}
	recipients, err := profileRecipients(tx, userID)
	if err != nil {
		return err
	}
	profile := service.StoredProfile{UserID: userID, Username: username, AvatarKind: row.AvatarKind, AvatarRef: row.ref()}
	_, err = AppendEvent(tx, event(profile, recipients))

	return err
}

// lockedProfile reads the profile and holds its row against concurrent updates
// until the transaction ends.
func lockedProfile(tx *gorm.DB, userID int64) (profileRow, error) {
	var row profileRow
	err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Where("user_id = ?", userID).Take(&row).Error
	if notFound(err) {
		return profileRow{}, service.ErrUserNotFound
	}

	return row, err
}
