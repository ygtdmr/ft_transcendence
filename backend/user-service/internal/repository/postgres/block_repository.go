package postgres

import (
	"context"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.BlockStore = (*BlockRepository)(nil)

// BlockRepository stores blocks and their outbox events.
type BlockRepository struct {
	db *gorm.DB
}

// NewBlocks returns a block store on db (see NewORM).
func NewBlocks(db *gorm.DB) *BlockRepository {
	return &BlockRepository{db: db}
}

// PlaceBlock implements service.BlockStore.
//
// The blocks_apply trigger cancels the pending request and suspends the
// friendship, so both are read first. Every writer of those rows takes the
// pair lock, which keeps them unchanged until the insert.
func (r *BlockRepository) PlaceBlock(ctx context.Context, blockerID, blockedID int64,
	events service.BlockEventBuilder) (time.Time, error) {
	var blockedAt time.Time
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		if err := lockPair(tx, blockerID, blockedID); err != nil {
			return err
		}
		blocker, blocked, err := loadPair(tx, blockerID, blockedID)
		if err != nil {
			return err
		}
		placement := service.BlockPlacement{Blocker: blocker, Blocked: blocked}
		if err := readBlockEffects(tx, &placement); err != nil {
			return err
		}
		row := blockRow{BlockerID: blockerID, BlockedID: blockedID}
		inserted := tx.Select("blocker_id", "blocked_id").
			Clauses(clause.OnConflict{DoNothing: true}, clause.Returning{Columns: []clause.Column{{Name: "created_at"}}}).
			Create(&row)
		if inserted.Error != nil {
			return inserted.Error
		}
		if inserted.RowsAffected == 0 {
			// The block already exists: it changes nothing and records no event.
			if err := tx.Select("created_at").Where("blocker_id = ? AND blocked_id = ?", blockerID, blockedID).
				Take(&row).Error; err != nil {
				return err
			}
			blockedAt = row.CreatedAt
			return nil
		}
		blockedAt = row.CreatedAt

		return appendEvents(tx, events(placement))
	})
	if err != nil {
		return time.Time{}, err
	}

	return blockedAt.UTC(), nil
}

// readBlockEffects fills in what a new block between the pair is about to change.
func readBlockEffects(tx *gorm.DB, placement *service.BlockPlacement) error {
	blockerID, blockedID := placement.Blocker.UserID, placement.Blocked.UserID
	suspended, err := activeFriendship(tx, blockerID, blockedID)
	if err != nil {
		return err
	}
	placement.FriendshipSuspended = suspended

	pending, found, err := pendingBetween(tx, blockerID, blockedID)
	if err != nil || !found {
		return err
	}
	request := service.StoredFriendRequest{ID: pending.ID, State: service.FriendRequestCancelled,
		From: placement.Blocker, To: placement.Blocked, CreatedAt: pending.CreatedAt.UTC()}
	if pending.RequesterID == blockedID {
		request.From, request.To = placement.Blocked, placement.Blocker
	}
	placement.CancelledRequest = &request

	return nil
}

// LiftBlock implements service.BlockStore.
//
// The blocks_release trigger reactivates the friendship only when no block
// remains, and an active friendship cannot exist beside a block. So a friendship
// that is active after this delete was restored by it.
func (r *BlockRepository) LiftBlock(ctx context.Context, blockerID, blockedID int64,
	events service.RestoreEventBuilder) error {
	return inTx(ctx, r.db, func(tx *gorm.DB) error {
		if err := lockPair(tx, blockerID, blockedID); err != nil {
			return err
		}
		blocker, blocked, err := loadPair(tx, blockerID, blockedID)
		if err != nil {
			return err
		}
		removed := tx.Where("blocker_id = ? AND blocked_id = ?", blockerID, blockedID).Delete(&blockRow{})
		if removed.Error != nil || removed.RowsAffected == 0 {
			return removed.Error
		}
		restored, err := activeFriendship(tx, blockerID, blockedID)
		if err != nil || !restored {
			return err
		}

		return appendEvents(tx, events(blocker, blocked))
	})
}

func appendEvents(tx *gorm.DB, events []service.OutboxEvent) error {
	for _, event := range events {
		if _, err := AppendEvent(tx, event); err != nil {
			return err
		}
	}

	return nil
}
