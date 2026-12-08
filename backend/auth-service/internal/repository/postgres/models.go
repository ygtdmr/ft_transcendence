package postgres

import (
	"time"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
)

// The GORM models of the Auth schema. Migrations under migrations/ own the
// schema; these structs only map the columns the repositories read and write.
// A column the database fills is read back, never written by GORM.

type userRow struct {
	ID           int64     `gorm:"column:id;primaryKey;autoIncrement"`
	Email        string    `gorm:"column:email"`
	Username     string    `gorm:"column:username"`
	PasswordHash *string   `gorm:"column:password_hash"`
	Status       string    `gorm:"column:status"`
	CreatedAt    time.Time `gorm:"column:created_at;autoCreateTime:false;default:now()"`
	UpdatedAt    time.Time `gorm:"column:updated_at;autoUpdateTime:false;default:now()"`
}

func (userRow) TableName() string { return "users" }

func (row userRow) user() model.User {
	user := model.User{ID: row.ID, Email: row.Email, Username: row.Username, Status: row.Status,
		CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}
	if row.PasswordHash != nil {
		user.PasswordHash = *row.PasswordHash
	}

	return user
}

type sessionRow struct {
	ID        string     `gorm:"column:id;primaryKey"`
	UserID    int64      `gorm:"column:user_id"`
	CreatedAt time.Time  `gorm:"column:created_at;autoCreateTime:false"`
	RevokedAt *time.Time `gorm:"column:revoked_at"`
}

func (sessionRow) TableName() string { return "sessions" }

func (row sessionRow) session() model.Session {
	return model.Session{ID: row.ID, UserID: row.UserID, CreatedAt: row.CreatedAt.UTC(), RevokedAt: utc(row.RevokedAt)}
}

type refreshTokenRow struct {
	ID         string     `gorm:"column:id;primaryKey"`
	SessionID  string     `gorm:"column:session_id"`
	TokenHash  string     `gorm:"column:token_hash"`
	CreatedAt  time.Time  `gorm:"column:created_at;autoCreateTime:false"`
	ExpiresAt  time.Time  `gorm:"column:expires_at"`
	RotatedAt  *time.Time `gorm:"column:rotated_at"`
	ReplacedBy *string    `gorm:"column:replaced_by"`
	RevokedAt  *time.Time `gorm:"column:revoked_at"`
}

func (refreshTokenRow) TableName() string { return "refresh_tokens" }

func (row refreshTokenRow) token() model.RefreshToken {
	return model.RefreshToken{ID: row.ID, SessionID: row.SessionID, TokenHash: row.TokenHash,
		CreatedAt: row.CreatedAt.UTC(), ExpiresAt: row.ExpiresAt.UTC(), RotatedAt: utc(row.RotatedAt),
		ReplacedBy: row.ReplacedBy, RevokedAt: utc(row.RevokedAt)}
}

type sessionRevocationRow struct {
	SessionID     string     `gorm:"column:session_id;primaryKey"`
	UserID        int64      `gorm:"column:user_id"`
	Cause         string     `gorm:"column:cause"`
	RevokedAt     time.Time  `gorm:"column:revoked_at"`
	NextAttemptAt time.Time  `gorm:"column:next_attempt_at"`
	DeliveredAt   *time.Time `gorm:"column:delivered_at"`
}

func (sessionRevocationRow) TableName() string { return "session_revocations" }

type provisioningRow struct {
	UserID           int64     `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	OperationID      string    `gorm:"column:operation_id"`
	Username         string    `gorm:"column:username"`
	AccountCreatedAt time.Time `gorm:"column:account_created_at"`
	State            string    `gorm:"column:state;default:PENDING"`
	Attempts         int       `gorm:"column:attempts;default:0"`
}

func (provisioningRow) TableName() string { return "provisioning_operations" }

type oauthStateRow struct {
	StateHash  string     `gorm:"column:state_hash;primaryKey"`
	ExpiresAt  time.Time  `gorm:"column:expires_at"`
	ConsumedAt *time.Time `gorm:"column:consumed_at"`
}

func (oauthStateRow) TableName() string { return "oauth_states" }

type oauthLinkRow struct {
	Provider string `gorm:"column:provider"`
	Subject  string `gorm:"column:subject"`
	UserID   int64  `gorm:"column:user_id"`
}

func (oauthLinkRow) TableName() string { return "oauth_links" }

type accountDeletionRow struct {
	UserID      int64      `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	OperationID string     `gorm:"column:operation_id"`
	State       string     `gorm:"column:state"`
	BegunAt     time.Time  `gorm:"column:begun_at;default:now()"`
	CompletedAt *time.Time `gorm:"column:completed_at"`
}

func (accountDeletionRow) TableName() string { return "account_deletions" }

func (row accountDeletionRow) deletion() model.AccountDeletion {
	return model.AccountDeletion{OperationID: row.OperationID, UserID: row.UserID, State: row.State,
		BegunAt: row.BegunAt.UTC(), CompletedAt: utc(row.CompletedAt)}
}

// utc returns value in UTC, keeping nil.
func utc(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	converted := value.UTC()

	return &converted
}
