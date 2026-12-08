package postgres

import (
	"context"

	"github.com/melmut-42/ft_transcendence/backend/stats-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.PenaltyStore = (*PenaltyRepository)(nil)

// PenaltyRepository stores leave penalties and their running total.
type PenaltyRepository struct {
	db *gorm.DB
}

// NewPenalties returns a penalty store on db (see NewORM).
func NewPenalties(db *gorm.DB) *PenaltyRepository {
	return &PenaltyRepository{db: db}
}

// RecordPenalty implements service.PenaltyStore. The primary key on event_id
// decides a race: a second delivery waits for the first and inserts nothing.
func (r *PenaltyRepository) RecordPenalty(ctx context.Context, eventID string, penalty service.PlayerPenalized) (bool, error) {
	var recorded bool
	err := inTransaction(ctx, r.db, func(tx *gorm.DB) error {
		if err := lockUser(tx, penalty.UserID); err != nil {
			return err
		}
		deleted, err := isDeleted(tx, penalty.UserID)
		if err != nil {
			return err
		}
		row := penaltyRow{
			EventID: eventID, RoomID: penalty.RoomID, GameID: penalty.GameID, Role: penalty.Role,
			Reason: penalty.Reason, Points: int(*penalty.Points), PenalizedAt: penalty.PenalizedAt,
		}
		if !deleted {
			row.UserID = &penalty.UserID
		}
		inserted := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(&row)
		if inserted.Error != nil {
			return inserted.Error
		}
		if inserted.RowsAffected == 0 {
			return nil
		}
		recorded = true
		if deleted {
			return nil
		}

		return addCounters(tx, userStatsRow{UserID: penalty.UserID, PenaltyPoints: row.Points}, "penalty_points")
	})
	if err != nil {
		return false, classify(err)
	}

	return recorded, nil
}
