package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
)

var _ service.AvatarStore = (*AvatarRepository)(nil)

// AvatarRepository updates avatars and records their outbox events.
type AvatarRepository struct {
	db *gorm.DB
}

// NewAvatars returns an avatar store on db (see NewORM).
func NewAvatars(db *gorm.DB) *AvatarRepository {
	return &AvatarRepository{db: db}
}

// SetAvatar implements service.AvatarStore. It takes the account lock that
// deletion takes. Concurrent changes for one user therefore apply one at a
// time, and each sees the file the previous one installed.
func (r *AvatarRepository) SetAvatar(ctx context.Context, userID int64, kind, ref string,
	event service.AvatarEventBuilder) (service.StoredProfile, error) {
	var previous service.StoredProfile
	err := runTx(ctx, r.db, func(tx *gorm.DB) error {
		var err error
		previous, err = applyAvatar(tx, userID, kind, ref, event)
		return err
	})
	var commit *commitError
	if errors.As(err, &commit) {
		return service.StoredProfile{}, fmt.Errorf("%w: %w", service.ErrOutcomeUnknown, classify(commit.err))
	}
	if err != nil {
		return service.StoredProfile{}, classify(err)
	}

	return previous, nil
}

func applyAvatar(tx *gorm.DB, userID int64, kind, ref string,
	event service.AvatarEventBuilder) (service.StoredProfile, error) {
	if err := lockAccount(tx, userID); err != nil {
		return service.StoredProfile{}, err
	}
	if err := ensureNotDeleted(tx, userID); err != nil {
		return service.StoredProfile{}, err
	}
	row, err := lockedProfile(tx, userID)
	if err != nil {
		return service.StoredProfile{}, err
	}
	previous := service.StoredProfile{UserID: userID, Username: row.Username, AvatarKind: row.AvatarKind, AvatarRef: row.ref()}
	if previous.AvatarKind == kind && previous.AvatarRef == ref {
		return previous, nil
	}

	if err := tx.Model(&profileRow{}).Where("user_id = ?", userID).
		Updates(map[string]any{"avatar_kind": kind, "avatar_ref": ref}).Error; err != nil {
		return service.StoredProfile{}, err
	}
	recipients, err := profileRecipients(tx, userID)
	if err != nil {
		return service.StoredProfile{}, err
	}
	updated := previous
	updated.AvatarKind, updated.AvatarRef = kind, ref
	if _, err := AppendEvent(tx, event(updated, recipients)); err != nil {
		return service.StoredProfile{}, err
	}

	return previous, nil
}

// profileRecipients returns the user, their active friends and the other side
// of their pending requests, ascending. A block suspends the friendship and
// cancels the request, so blocked users are not included.
func profileRecipients(tx *gorm.DB, userID int64) ([]int64, error) {
	friendIDs, err := activeFriendIDs(tx, userID)
	if err != nil {
		return nil, err
	}
	var requests []friendRequestRow
	if err := tx.Select("requester_id", "addressee_id").
		Where("(requester_id = ? OR addressee_id = ?) AND state = ?", userID, userID, service.FriendRequestPending).
		Find(&requests).Error; err != nil {
		return nil, err
	}
	ids := append([]int64{userID}, friendIDs...)
	for _, request := range requests {
		other := request.RequesterID
		if other == userID {
			other = request.AddresseeID
		}
		ids = append(ids, other)
	}

	return sortedUnique(ids), nil
}

// activeFriendIDs returns the user's active friends, ascending.
func activeFriendIDs(tx *gorm.DB, userID int64) ([]int64, error) {
	var friendships []friendshipRow
	if err := tx.Select("user_low", "user_high").
		Where("(user_low = ? OR user_high = ?) AND active", userID, userID).Find(&friendships).Error; err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(friendships))
	for _, friendship := range friendships {
		other := friendship.UserLow
		if other == userID {
			other = friendship.UserHigh
		}
		ids = append(ids, other)
	}

	return sortedUnique(ids), nil
}
