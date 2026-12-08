package postgres

import "time"

// The GORM models of the Stats schema. Migrations under migrations/ own the
// schema; these structs only map its columns. Columns with a database default
// (recorded_at, updated_at, completed_at) are read-only here.

type matchRow struct {
	GameID     int64     `gorm:"column:game_id;primaryKey;autoIncrement:false"`
	RoomID     int64     `gorm:"column:room_id"`
	Winner     string    `gorm:"column:winner"`
	Loser      string    `gorm:"column:loser"`
	EndReason  string    `gorm:"column:end_reason"`
	ScoreRed   int       `gorm:"column:score_red"`
	ScoreBlue  int       `gorm:"column:score_blue"`
	StartedAt  time.Time `gorm:"column:started_at"`
	FinishedAt time.Time `gorm:"column:finished_at"`
	RecordedAt time.Time `gorm:"column:recorded_at;->"`
}

func (matchRow) TableName() string { return "matches" }

type participantRow struct {
	GameID   int64  `gorm:"column:game_id"`
	UserID   *int64 `gorm:"column:user_id"`
	Username string `gorm:"column:username"`
	Team     string `gorm:"column:team"`
	Role     string `gorm:"column:role"`
}

func (participantRow) TableName() string { return "match_participants" }

type userStatsRow struct {
	UserID        int64     `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	Wins          int       `gorm:"column:wins"`
	Losses        int       `gorm:"column:losses"`
	PenaltyPoints int       `gorm:"column:penalty_points"`
	UpdatedAt     time.Time `gorm:"column:updated_at;->"`
}

func (userStatsRow) TableName() string { return "user_stats" }

type penaltyRow struct {
	EventID     string    `gorm:"column:event_id;primaryKey"`
	UserID      *int64    `gorm:"column:user_id"`
	RoomID      int64     `gorm:"column:room_id"`
	GameID      int64     `gorm:"column:game_id"`
	Role        string    `gorm:"column:role"`
	Reason      string    `gorm:"column:reason"`
	Points      int       `gorm:"column:points"`
	PenalizedAt time.Time `gorm:"column:penalized_at"`
	RecordedAt  time.Time `gorm:"column:recorded_at;->"`
}

func (penaltyRow) TableName() string { return "penalties" }

type deletedUserRow struct {
	UserID      int64     `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	OperationID string    `gorm:"column:operation_id"`
	CompletedAt time.Time `gorm:"column:completed_at;default:now()"`
}

func (deletedUserRow) TableName() string { return "deleted_users" }
