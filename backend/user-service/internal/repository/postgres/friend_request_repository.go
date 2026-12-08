package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.FriendRequestStore = (*FriendRequestRepository)(nil)

// FriendRequestRepository stores friend requests and their outbox events.
type FriendRequestRepository struct {
	db *gorm.DB
}

// NewFriendRequests returns a friend request store on db (see NewORM).
func NewFriendRequests(db *gorm.DB) *FriendRequestRepository {
	return &FriendRequestRepository{db: db}
}

// CreateFriendRequest implements service.FriendRequestStore.
//
// Under the pair lock it checks, in order: the recipient exists and is not
// being deleted, no block exists, no active friendship exists, and no request
// is pending in either direction. It then inserts the request and records its
// event in the same transaction.
func (r *FriendRequestRepository) CreateFriendRequest(ctx context.Context, senderID, recipientID int64,
	event service.FriendEventBuilder) (service.StoredFriendRequest, error) {
	var stored service.StoredFriendRequest
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		if err := lockPair(tx, senderID, recipientID); err != nil {
			return err
		}
		sender, recipient, err := loadPair(tx, senderID, recipientID)
		if err != nil {
			return err
		}
		if err := refuseSend(tx, senderID, recipientID); err != nil {
			return err
		}
		row := friendRequestRow{RequesterID: senderID, AddresseeID: recipientID}
		if err := tx.Select("requester_id", "addressee_id").
			Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}, {Name: "created_at"}}}).
			Create(&row).Error; err != nil {
			return err
		}
		stored = service.StoredFriendRequest{ID: row.ID, From: sender, To: recipient,
			State: service.FriendRequestPending, CreatedAt: row.CreatedAt.UTC()}
		_, err = AppendEvent(tx, event(stored))
		return err
	})
	if err != nil {
		return service.StoredFriendRequest{}, err
	}

	return stored, nil
}

// pendingBetween reads the pending request of the pair, if any.
func pendingBetween(tx *gorm.DB, first, second int64) (friendRequestRow, bool, error) {
	low, high := pair(first, second)
	var rows []friendRequestRow
	err := tx.Where("user_low = ? AND user_high = ? AND state = ?", low, high, service.FriendRequestPending).
		Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return friendRequestRow{}, false, err
	}

	return rows[0], true, nil
}

// refuseSend returns why the pair cannot have a new request, or nil.
func refuseSend(tx *gorm.DB, senderID, recipientID int64) error {
	blocked, err := pairBlocked(tx, senderID, recipientID)
	if err != nil {
		return err
	}
	if blocked {
		return service.ErrRelationshipBlocked
	}
	friends, err := activeFriendship(tx, senderID, recipientID)
	if err != nil {
		return err
	}
	if friends {
		return service.ErrAlreadyFriends
	}
	pending, found, err := pendingBetween(tx, senderID, recipientID)
	if err != nil || !found {
		return err
	}

	return &service.PendingRequestError{RequestID: pending.ID, Outgoing: pending.RequesterID == senderID}
}

// ResolveFriendRequest implements service.FriendRequestStore.
//
// The pair ids never change, so they are read first to take the pair lock, and
// the state is decided on the locked row. Racing resolutions therefore make one
// transition and record one event; the others find the request not pending.
// Accepting updates the request before inserting the friendship, as the
// friend_requests guard requires.
func (r *FriendRequestRepository) ResolveFriendRequest(ctx context.Context, requestID, callerID int64, state string,
	event service.FriendEventBuilder) (service.StoredFriendRequest, error) {
	var stored service.StoredFriendRequest
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		var ids friendRequestRow
		err := tx.Select("requester_id", "addressee_id").Where("id = ?", requestID).Take(&ids).Error
		if notFound(err) {
			return service.ErrRequestNotFound
		}
		if err != nil {
			return err
		}
		requesterID, addresseeID := ids.RequesterID, ids.AddresseeID
		owner := addresseeID
		if state == service.FriendRequestCancelled {
			owner = requesterID
		}
		if owner != callerID {
			return service.ErrRequestNotFound
		}
		if err := lockPair(tx, requesterID, addresseeID); err != nil {
			return err
		}

		if state == service.FriendRequestAccepted {
			// A block cancels pending requests, so this comes before the state check.
			blocked, err := pairBlocked(tx, requesterID, addresseeID)
			if err != nil {
				return err
			}
			if blocked {
				return service.ErrRelationshipBlocked
			}
		}

		var current friendRequestRow
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("state", "created_at").
			Where("id = ?", requestID).Take(&current).Error
		if notFound(err) {
			return service.ErrRequestNotFound
		}
		if err != nil {
			return err
		}
		if current.State != service.FriendRequestPending {
			return service.ErrRequestNotFound
		}
		// A user being deleted cannot gain a friend, but their request can
		// still be declined or cancelled.
		load := loadPairForResolution
		if state == service.FriendRequestAccepted {
			load = loadPair
		}
		stored.From, stored.To, err = load(tx, requesterID, addresseeID)
		if errors.Is(err, service.ErrUserNotFound) {
			return service.ErrRequestNotFound
		}
		if err != nil {
			return err
		}

		if err := tx.Model(&friendRequestRow{}).Where("id = ?", requestID).
			Updates(map[string]any{"state": state, "resolved_at": gorm.Expr("clock_timestamp()")}).Error; err != nil {
			return err
		}
		if state == service.FriendRequestAccepted {
			low, high := pair(requesterID, addresseeID)
			friendship := friendshipRow{UserLow: low, UserHigh: high, InitiatedBy: requesterID}
			if err := tx.Select("user_low", "user_high", "initiated_by").Create(&friendship).Error; err != nil {
				return err
			}
		}
		stored.ID, stored.State, stored.CreatedAt = requestID, state, current.CreatedAt.UTC()
		_, err = AppendEvent(tx, event(stored))
		return err
	})
	if err != nil {
		return service.StoredFriendRequest{}, err
	}

	return stored, nil
}

// pendingRequestRow is one pending request with both profiles.
type pendingRequestRow struct {
	ID             int64     `gorm:"column:id"`
	State          string    `gorm:"column:state"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	FromID         int64     `gorm:"column:from_id"`
	FromUsername   string    `gorm:"column:from_username"`
	FromAvatarKind string    `gorm:"column:from_avatar_kind"`
	FromAvatarRef  string    `gorm:"column:from_avatar_ref"`
	ToID           int64     `gorm:"column:to_id"`
	ToUsername     string    `gorm:"column:to_username"`
	ToAvatarKind   string    `gorm:"column:to_avatar_kind"`
	ToAvatarRef    string    `gorm:"column:to_avatar_ref"`
}

// PendingFriendRequests implements service.FriendRequestStore. A request whose
// other user is being deleted is withheld.
func (r *FriendRequestRepository) PendingFriendRequests(ctx context.Context, userID int64) ([]service.StoredFriendRequest, error) {
	db := r.db.WithContext(ctx)
	deleting := db.Session(&gorm.Session{NewDB: true}).Model(&deletionRow{}).Select("1").
		Where("deletion_operations.user_id IN (q.requester_id, q.addressee_id)")
	var rows []pendingRequestRow
	err := db.Table("friend_requests AS q").
		Select("q.id, q.state, q.created_at, "+
			"f.user_id AS from_id, f.username AS from_username, f.avatar_kind AS from_avatar_kind, "+
			"COALESCE(f.avatar_ref, '') AS from_avatar_ref, "+
			"t.user_id AS to_id, t.username AS to_username, t.avatar_kind AS to_avatar_kind, "+
			"COALESCE(t.avatar_ref, '') AS to_avatar_ref").
		Joins("JOIN profiles f ON f.user_id = q.requester_id").
		Joins("JOIN profiles t ON t.user_id = q.addressee_id").
		Where("q.state = ? AND (q.requester_id = ? OR q.addressee_id = ?)", service.FriendRequestPending, userID, userID).
		Where("NOT EXISTS (?)", deleting).
		Order("q.created_at DESC, q.id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, classify(err)
	}
	requests := make([]service.StoredFriendRequest, 0, len(rows))
	for _, row := range rows {
		requests = append(requests, service.StoredFriendRequest{
			ID: row.ID, State: row.State, CreatedAt: row.CreatedAt.UTC(),
			From: service.StoredProfile{UserID: row.FromID, Username: row.FromUsername,
				AvatarKind: row.FromAvatarKind, AvatarRef: row.FromAvatarRef},
			To: service.StoredProfile{UserID: row.ToID, Username: row.ToUsername,
				AvatarKind: row.ToAvatarKind, AvatarRef: row.ToAvatarRef},
		})
	}

	return requests, nil
}

// loadPair reads both profiles and keeps them from being deleted until commit.
// It returns service.ErrUserNotFound when either is missing or being deleted.
func loadPair(tx *gorm.DB, firstID, secondID int64) (first, second service.StoredProfile, err error) {
	deleting, err := exists(tx, &deletionRow{}, "user_id IN ?", []int64{firstID, secondID})
	if err != nil {
		return first, second, err
	}
	if deleting {
		return first, second, service.ErrUserNotFound
	}

	return loadPairForResolution(tx, firstID, secondID)
}

// loadPairForResolution reads both profiles even when one is being deleted, so
// a pending request can still be declined or cancelled.
func loadPairForResolution(tx *gorm.DB, firstID, secondID int64) (first, second service.StoredProfile, err error) {
	var rows []profileRow
	if err := tx.Clauses(clause.Locking{Strength: "KEY SHARE"}).
		Where("user_id IN ?", []int64{firstID, secondID}).Find(&rows).Error; err != nil {
		return first, second, err
	}
	for _, row := range rows {
		profile := service.StoredProfile{UserID: row.UserID, Username: row.Username,
			AvatarKind: row.AvatarKind, AvatarRef: row.ref()}
		switch row.UserID {
		case firstID:
			first = profile
		case secondID:
			second = profile
		}
	}
	if first.UserID == 0 || second.UserID == 0 {
		return first, second, service.ErrUserNotFound
	}

	return first, second, nil
}
