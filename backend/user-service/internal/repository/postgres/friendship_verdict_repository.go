package postgres

import (
	"context"
	"database/sql"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
)

var _ service.FriendshipVerdictReader = (*FriendshipVerdictRepository)(nil)

// FriendshipVerdictRepository reads the active-friend verdict.
type FriendshipVerdictRepository struct {
	db *gorm.DB
}

// NewFriendshipVerdicts returns a verdict reader on db (see NewORM).
func NewFriendshipVerdicts(db *gorm.DB) *FriendshipVerdictRepository {
	return &FriendshipVerdictRepository{db: db}
}

// ActiveFriendship implements service.FriendshipVerdictReader. Every condition
// is read from the same snapshot. The block check does not trust the
// friendship's active flag alone.
func (r *FriendshipVerdictRepository) ActiveFriendship(ctx context.Context, firstID, secondID int64) (bool, error) {
	var active bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		friends, err := activeFriendship(tx, firstID, secondID)
		if err != nil || !friends {
			return err
		}
		blocked, err := pairBlocked(tx, firstID, secondID)
		if err != nil || blocked {
			return err
		}
		deleting, err := exists(tx, &deletionRow{}, "user_id IN ?", []int64{firstID, secondID})
		active = !deleting
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return false, classify(err)
	}

	return active, nil
}
