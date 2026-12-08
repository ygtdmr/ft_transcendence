package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.DeletionStore = (*DeletionRepository)(nil)

// maxDeletionError bounds last_error to the column constraint.
const maxDeletionError = 2000

// stepColumns maps each coordinator step to its progress column.
var stepColumns = map[string]string{
	service.StepAuthBegin:    "auth_begun_at",
	service.StepGameCleanup:  "game_cleaned_at",
	service.StepStatsCleanup: "stats_cleaned_at",
	service.StepUserCleanup:  "user_cleaned_at",
}

// DeletionRepository stores deletion operations and applies User's cleanup.
type DeletionRepository struct {
	db *gorm.DB
}

// NewDeletions returns a deletion store on db (see NewORM).
func NewDeletions(db *gorm.DB) *DeletionRepository {
	return &DeletionRepository{db: db}
}

func (row deletionRow) operation() service.DeletionOperation {
	return service.DeletionOperation{
		OperationID: row.OperationID, UserID: row.UserID, State: row.State, Attempts: row.Attempts,
		AuthBegun: row.AuthBegunAt != nil, GameCleaned: row.GameCleanedAt != nil,
		StatsCleaned: row.StatsCleanedAt != nil, UserCleaned: row.UserCleanedAt != nil,
	}
}

// Start implements service.DeletionStore. The account lock is the one
// provisioning and avatar changes take, so a deletion never interleaves with
// them; the operation_id comes from gen_random_uuid().
func (r *DeletionRepository) Start(ctx context.Context, userID int64) (service.DeletionOperation, bool, error) {
	var op service.DeletionOperation
	var created bool
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		if err := lockAccount(tx, userID); err != nil {
			return err
		}
		var row deletionRow
		err := tx.Where("user_id = ?", userID).Take(&row).Error
		if err == nil {
			op = row.operation()
			return nil
		}
		if !notFound(err) {
			return err
		}
		if err := tx.Model(&deletionRow{}).Create(map[string]any{
			"operation_id": gorm.Expr("gen_random_uuid()"), "user_id": userID,
		}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Take(&row).Error; err != nil {
			return err
		}
		op, created = row.operation(), true
		return nil
	})
	if err != nil {
		return service.DeletionOperation{}, false, err
	}

	return op, created, nil
}

// Operation implements service.DeletionStore.
func (r *DeletionRepository) Operation(ctx context.Context, userID int64) (service.DeletionOperation, error) {
	var row deletionRow
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Take(&row).Error
	if notFound(err) {
		return service.DeletionOperation{}, service.ErrUserNotFound
	}
	if err != nil {
		return service.DeletionOperation{}, classify(err)
	}

	return row.operation(), nil
}

// unfinished selects the operation unless it is completed.
func unfinished(db *gorm.DB, operationID string) *gorm.DB {
	return db.Model(&deletionRow{}).Where("operation_id = ? AND state <> ?", operationID, "completed")
}

// MarkStep implements service.DeletionStore. The first confirmation time is kept.
func (r *DeletionRepository) MarkStep(ctx context.Context, operationID, step string) error {
	column, ok := stepColumns[step]
	if !ok {
		return fmt.Errorf("unknown deletion step %q", step)
	}
	err := unfinished(r.db.WithContext(ctx), operationID).Updates(map[string]any{
		column:  gorm.Expr("COALESCE(?, now())", clause.Column{Name: column}),
		"state": "in_progress",
	}).Error

	return classify(err)
}

// CleanUpUser implements service.DeletionStore.
//
// Under the operation row lock and the account lock it reads the active
// friends and pending requests for the events, then deletes the user's
// friendships, blocks, friend requests, profile and provisioning record. The
// user stays refused by the recorded deletion. Reports the user filed or was
// named in are kept as moderation records with reason and time only: their
// free-text details are cleared. The ids in them are never reassigned and no
// longer lead to a profile, an account or a match participant.
func (r *DeletionRepository) CleanUpUser(ctx context.Context, operationID string,
	events service.DeletionEventBuilder) (service.UserCleanup, error) {
	var cleanup service.UserCleanup
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		var op deletionRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("user_id", "user_cleaned_at").
			Where("operation_id = ?", operationID).Take(&op).Error; err != nil || op.UserCleanedAt != nil {
			return err
		}
		userID := op.UserID
		if err := lockAccount(tx, userID); err != nil {
			return err
		}
		var profiles []profileRow
		if err := tx.Select("avatar_kind", "avatar_ref").Where("user_id = ?", userID).
			Limit(1).Find(&profiles).Error; err != nil {
			return err
		}
		if len(profiles) == 1 && profiles[0].AvatarKind == service.AvatarUpload {
			cleanup.UploadKey = profiles[0].ref()
		}
		friendIDs, err := activeFriendIDs(tx, userID)
		if err != nil {
			return err
		}
		requests, err := pendingRequests(tx, userID)
		if err != nil {
			return err
		}
		if err := appendEvents(tx, events(userID, friendIDs, requests)); err != nil {
			return err
		}
		// Friendships go before blocks, so the blocks_release trigger finds no
		// friendship of this user to reactivate.
		for _, step := range []func() *gorm.DB{
			func() *gorm.DB {
				return tx.Where("user_low = ? OR user_high = ?", userID, userID).Delete(&friendshipRow{})
			},
			func() *gorm.DB {
				return tx.Where("blocker_id = ? OR blocked_id = ?", userID, userID).Delete(&blockRow{})
			},
			func() *gorm.DB {
				return tx.Where("requester_id = ? OR addressee_id = ?", userID, userID).Delete(&friendRequestRow{})
			},
			func() *gorm.DB { return tx.Where("user_id = ?", userID).Delete(&profileRow{}) },
			func() *gorm.DB { return tx.Where("user_id = ?", userID).Delete(&provisioningRow{}) },
			func() *gorm.DB {
				return tx.Model(&reportRow{}).Where("(reporter_id = ? OR target_id = ?) AND details <> ''", userID, userID).
					Update("details", "")
			},
		} {
			if err := step().Error; err != nil {
				return err
			}
		}
		return tx.Model(&deletionRow{}).Where("operation_id = ?", operationID).
			Updates(map[string]any{"user_cleaned_at": gorm.Expr("now()"), "state": "in_progress"}).Error
	})
	if err != nil {
		return service.UserCleanup{}, err
	}

	return cleanup, nil
}

func pendingRequests(tx *gorm.DB, userID int64) ([]service.StoredFriendRequest, error) {
	var rows []friendRequestRow
	if err := tx.Select("id", "requester_id", "addressee_id", "created_at").
		Where("(requester_id = ? OR addressee_id = ?) AND state = ?", userID, userID, service.FriendRequestPending).
		Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	requests := make([]service.StoredFriendRequest, 0, len(rows))
	for _, row := range rows {
		requests = append(requests, service.StoredFriendRequest{ID: row.ID, State: service.FriendRequestPending,
			From: service.StoredProfile{UserID: row.RequesterID}, To: service.StoredProfile{UserID: row.AddresseeID},
			CreatedAt: row.CreatedAt})
	}

	return requests, nil
}

// Complete implements service.DeletionStore.
func (r *DeletionRepository) Complete(ctx context.Context, operationID string) error {
	err := r.db.WithContext(ctx).Model(&deletionRow{}).Where("operation_id = ?", operationID).
		Updates(map[string]any{
			"state":        service.DeletionCompleted,
			"completed_at": gorm.Expr("COALESCE(completed_at, now())"),
			"last_error":   nil,
		}).Error

	return classify(err)
}

// RecordFailure implements service.DeletionStore.
func (r *DeletionRepository) RecordFailure(ctx context.Context, operationID, message string, next time.Time,
	permanent bool) error {
	if len(message) > maxDeletionError {
		message = message[:maxDeletionError]
	}
	state := "in_progress"
	if permanent {
		state = service.DeletionFailed
	}
	err := unfinished(r.db.WithContext(ctx), operationID).Updates(map[string]any{
		"attempts":        gorm.Expr("attempts + 1"),
		"last_error":      message,
		"next_attempt_at": next,
		"state":           state,
	}).Error

	return classify(err)
}

// Due implements service.DeletionStore.
func (r *DeletionRepository) Due(ctx context.Context, limit int) ([]service.DeletionOperation, error) {
	var rows []deletionRow
	if err := r.db.WithContext(ctx).
		Where("state IN ? AND next_attempt_at <= now()", []string{"pending", "in_progress"}).
		Order("next_attempt_at").Limit(limit).Find(&rows).Error; err != nil {
		return nil, classify(err)
	}
	ops := make([]service.DeletionOperation, 0, len(rows))
	for _, row := range rows {
		ops = append(ops, row.operation())
	}

	return ops, nil
}
