package postgres

import (
	"context"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/stats-service/internal/service"
	"gorm.io/gorm"
)

var _ service.StatsStore = (*StatsReadsRepository)(nil)

// StatsReadsRepository reads counters and match history.
type StatsReadsRepository struct {
	db *gorm.DB
}

// NewStatsReads returns a read store on db (see NewORM).
func NewStatsReads(db *gorm.DB) *StatsReadsRepository {
	return &StatsReadsRepository{db: db}
}

// Counters implements service.StatsStore. A user with no row has zero counters.
func (r *StatsReadsRepository) Counters(ctx context.Context, userID int64) (int, int, int, error) {
	var row userStatsRow
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Take(&row).Error
	if notFound(err) {
		return 0, 0, 0, nil
	}
	if err != nil {
		return 0, 0, 0, classify(err)
	}

	return row.Wins, row.Losses, row.PenaltyPoints, nil
}

// historyRow is one match from the reading user's side.
type historyRow struct {
	GameID     int64
	RoomID     int64
	Team       string
	Role       string
	Winner     string
	EndReason  string
	ScoreRed   int
	ScoreBlue  int
	FinishedAt time.Time
}

// MatchHistory implements service.StatsStore: the user's matches, newest first,
// each with the other team's players in user_id order. One query reads the
// page, a second reads the opponents of every match on it.
func (r *StatsReadsRepository) MatchHistory(ctx context.Context, userID int64, limit int, before *time.Time) ([]service.MatchSummary, error) {
	db := r.db.WithContext(ctx)
	page := db.Model(&participantRow{}).
		Select("m.game_id, m.room_id, match_participants.team, match_participants.role, m.winner, m.end_reason, "+
			"m.score_red, m.score_blue, m.finished_at").
		Joins("JOIN matches m ON m.game_id = match_participants.game_id").
		Where("match_participants.user_id = ?", userID)
	if before != nil {
		page = page.Where("m.finished_at < ?", *before)
	}
	var rows []historyRow
	if err := page.Order("m.finished_at DESC").Order("m.game_id DESC").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, classify(err)
	}

	matches := make([]service.MatchSummary, 0, len(rows))
	if len(rows) == 0 {
		return matches, nil
	}
	gameIDs := make([]int64, len(rows))
	for i, row := range rows {
		gameIDs[i] = row.GameID
	}
	var players []participantRow
	if err := db.Where("game_id IN ?", gameIDs).Order("game_id").Order("user_id").Find(&players).Error; err != nil {
		return nil, classify(err)
	}
	byGame := map[int64][]participantRow{}
	for _, player := range players {
		byGame[player.GameID] = append(byGame[player.GameID], player)
	}

	for _, row := range rows {
		match := service.MatchSummary{
			GameID: row.GameID, RoomID: row.RoomID, Team: row.Team, Role: row.Role, Result: "LOSS",
			EndReason: row.EndReason, ScoreRed: row.ScoreRed, ScoreBlue: row.ScoreBlue, FinishedAt: row.FinishedAt,
			Opponents: []service.Opponent{},
		}
		if row.Team == row.Winner {
			match.Result = "WIN"
		}
		for _, player := range byGame[row.GameID] {
			if player.Team != row.Team {
				match.Opponents = append(match.Opponents, service.Opponent{UserID: player.UserID, Username: player.Username})
			}
		}
		matches = append(matches, match)
	}

	return matches, nil
}
