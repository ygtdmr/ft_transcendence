package postgres

import (
	"context"
	"database/sql"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
)

var _ service.FriendStore = (*FriendRepository)(nil)

// FriendRepository reads and removes active friendships.
type FriendRepository struct {
	db *gorm.DB
}

// NewFriends returns a friend store on db (see NewORM).
func NewFriends(db *gorm.DB) *FriendRepository {
	return &FriendRepository{db: db}
}

// friendsOf selects the profiles of the user's active friends who are not
// being deleted.
func friendsOf(db *gorm.DB, userID int64) *gorm.DB {
	deleting := db.Session(&gorm.Session{NewDB: true}).Model(&deletionRow{}).Select("1").
		Where("deletion_operations.user_id = p.user_id")

	return db.Table("friendships AS f").
		Joins("JOIN profiles p ON p.user_id = CASE WHEN f.user_low = ? THEN f.user_high ELSE f.user_low END", userID).
		Where("(f.user_low = ? OR f.user_high = ?) AND f.active", userID, userID).
		Where("NOT EXISTS (?)", deleting)
}

// FriendPage implements service.FriendStore. The total and the page are read
// in one snapshot, so they agree with each other.
func (r *FriendRepository) FriendPage(ctx context.Context, userID int64, limit, offset int) (service.StoredFriendPage, error) {
	page := service.StoredFriendPage{Friends: []service.StoredProfile{}}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var total int64
		if err := friendsOf(tx, userID).Count(&total).Error; err != nil {
			return err
		}
		page.Total = int(total)
		var rows []profileRow
		if err := friendsOf(tx, userID).Select("p.user_id, p.username, p.avatar_kind, p.avatar_ref").
			Order("lower(p.username), p.user_id").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			page.Friends = append(page.Friends, service.StoredProfile{UserID: row.UserID, Username: row.Username,
				AvatarKind: row.AvatarKind, AvatarRef: row.ref()})
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return service.StoredFriendPage{}, classify(err)
	}

	return page, nil
}

// RemoveFriendship implements service.FriendStore. Only an active row is
// deleted, so a friendship suspended by a block stays stored.
func (r *FriendRepository) RemoveFriendship(ctx context.Context, userID, friendID int64, event service.OutboxEvent) error {
	return inTx(ctx, r.db, func(tx *gorm.DB) error {
		if err := lockPair(tx, userID, friendID); err != nil {
			return err
		}
		low, high := pair(userID, friendID)
		removed := tx.Where("user_low = ? AND user_high = ? AND active", low, high).Delete(&friendshipRow{})
		if removed.Error != nil {
			return removed.Error
		}
		if removed.RowsAffected == 0 {
			return service.ErrNotFriends
		}
		_, err := AppendEvent(tx, event)
		return err
	})
}
