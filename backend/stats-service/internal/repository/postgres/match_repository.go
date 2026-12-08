package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/melmut-42/ft_transcendence/backend/stats-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.MatchStore = (*MatchRepository)(nil)

// MatchRepository stores finalized matches and their counters.
type MatchRepository struct {
	db *gorm.DB
}

// NewMatches returns a match store on db (see NewORM).
func NewMatches(db *gorm.DB) *MatchRepository {
	return &MatchRepository{db: db}
}

// RecordFinalizedMatch implements service.MatchStore.
//
// The primary key on game_id decides the winner of a race: a second delivery
// waits for the first to commit and then inserts nothing. Counters are updated
// in user_id order, so two matches sharing players cannot deadlock.
func (r *MatchRepository) RecordFinalizedMatch(ctx context.Context, match service.MatchFinalized) (bool, error) {
	var recorded bool
	err := inTransaction(ctx, r.db, func(tx *gorm.DB) error {
		var err error
		recorded, err = applyMatch(tx, match)
		return err
	})
	if err != nil {
		return false, classify(err)
	}

	return recorded, nil
}

func applyMatch(tx *gorm.DB, match service.MatchFinalized) (bool, error) {
	inserted := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "game_id"}}, DoNothing: true}).
		Create(&matchRow{
			GameID: match.GameID, RoomID: match.RoomID, Winner: match.Winner, Loser: match.Loser,
			EndReason: match.EndReason, ScoreRed: match.Score.Red, ScoreBlue: match.Score.Blue,
			StartedAt: match.StartedAt, FinishedAt: match.FinishedAt,
		})
	if inserted.Error != nil {
		return false, inserted.Error
	}
	if inserted.RowsAffected == 0 {
		return false, nil
	}

	players := slices.Clone(match.Players)
	slices.SortFunc(players, func(a, b service.FinalizedPlayer) int { return cmp.Compare(a.UserID, b.UserID) })
	for _, player := range players {
		if err := lockUser(tx, player.UserID); err != nil {
			return false, err
		}
		deleted, err := isDeleted(tx, player.UserID)
		if err != nil {
			return false, err
		}
		participant := participantRow{GameID: match.GameID, Username: deletedUsername, Team: player.Team, Role: player.Role}
		if !deleted {
			participant.UserID, participant.Username = &player.UserID, player.Username
		}
		if err := tx.Create(&participant).Error; err != nil {
			return false, err
		}
		if deleted {
			continue
		}
		wins, losses := 0, 1
		if player.Team == match.Winner {
			wins, losses = 1, 0
		}
		if err := addCounters(tx, userStatsRow{UserID: player.UserID, Wins: wins, Losses: losses}, "wins", "losses"); err != nil {
			return false, err
		}
	}

	return true, nil
}

// addCounters inserts row, or adds its named counters to the existing row.
func addCounters(tx *gorm.DB, row userStatsRow, counters ...string) error {
	updates := map[string]any{"updated_at": gorm.Expr("now()")}
	for _, counter := range counters {
		updates[counter] = gorm.Expr("user_stats." + counter + " + EXCLUDED." + counter)
	}

	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.Assignments(updates),
	}).Create(&row).Error
}

// classify marks connection failures as service.ErrUnavailable.
func classify(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case len(pgErr.Code) == 5 && pgErr.Code[:2] == "08",
			pgErr.Code == "53300", pgErr.Code == "57P01", pgErr.Code == "57P02", pgErr.Code == "57P03":
			return fmt.Errorf("%w: %w", service.ErrUnavailable, err)
		}
		return err
	}
	var connectErr *pgconn.ConnectError
	var netErr net.Error
	if errors.As(err, &connectErr) || errors.As(err, &netErr) || pgconn.SafeToRetry(err) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", service.ErrUnavailable, err)
	}

	return err
}
