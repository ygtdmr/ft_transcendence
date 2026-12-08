package postgres

import "time"

// The GORM models of the users schema. Migrations under migrations/ own the
// schema, its triggers and its functions; these structs only map the columns
// the repositories read and write. A column the database fills (identity ids,
// generated columns, defaults read back) is tagged so GORM never writes it.

type profileRow struct {
	UserID     int64     `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	Username   string    `gorm:"column:username"`
	AvatarKind string    `gorm:"column:avatar_kind"`
	AvatarRef  *string   `gorm:"column:avatar_ref"`
	CreatedAt  time.Time `gorm:"column:created_at;autoCreateTime:false"`
	UpdatedAt  time.Time `gorm:"column:updated_at;->"`
}

func (profileRow) TableName() string { return "profiles" }

// ref returns avatar_ref with NULL as "".
func (p profileRow) ref() string {
	if p.AvatarRef == nil {
		return ""
	}
	return *p.AvatarRef
}

type provisioningRow struct {
	OperationID        string     `gorm:"column:operation_id;primaryKey"`
	UserID             int64      `gorm:"column:user_id"`
	State              string     `gorm:"column:state"`
	PayloadFingerprint string     `gorm:"column:payload_fingerprint"`
	CompletedAt        *time.Time `gorm:"column:completed_at"`
}

func (provisioningRow) TableName() string { return "provisioning_operations" }

type deletionRow struct {
	OperationID    string     `gorm:"column:operation_id;primaryKey"`
	UserID         int64      `gorm:"column:user_id"`
	State          string     `gorm:"column:state;default:pending"`
	Attempts       int        `gorm:"column:attempts;default:0"`
	AuthBegunAt    *time.Time `gorm:"column:auth_begun_at"`
	GameCleanedAt  *time.Time `gorm:"column:game_cleaned_at"`
	StatsCleanedAt *time.Time `gorm:"column:stats_cleaned_at"`
	UserCleanedAt  *time.Time `gorm:"column:user_cleaned_at"`
}

func (deletionRow) TableName() string { return "deletion_operations" }

type friendshipRow struct {
	UserLow     int64 `gorm:"column:user_low"`
	UserHigh    int64 `gorm:"column:user_high"`
	InitiatedBy int64 `gorm:"column:initiated_by"`
	Active      bool  `gorm:"column:active;default:true"`
}

func (friendshipRow) TableName() string { return "friendships" }

type friendRequestRow struct {
	ID          int64      `gorm:"column:id;primaryKey;autoIncrement"`
	RequesterID int64      `gorm:"column:requester_id"`
	AddresseeID int64      `gorm:"column:addressee_id"`
	UserLow     int64      `gorm:"column:user_low;->"`
	UserHigh    int64      `gorm:"column:user_high;->"`
	State       string     `gorm:"column:state;default:pending"`
	CreatedAt   time.Time  `gorm:"column:created_at;default:now()"`
	ResolvedAt  *time.Time `gorm:"column:resolved_at"`
}

func (friendRequestRow) TableName() string { return "friend_requests" }

type blockRow struct {
	BlockerID int64     `gorm:"column:blocker_id"`
	BlockedID int64     `gorm:"column:blocked_id"`
	CreatedAt time.Time `gorm:"column:created_at;default:now()"`
}

func (blockRow) TableName() string { return "blocks" }

type reportRow struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ReporterID int64  `gorm:"column:reporter_id"`
	TargetID   int64  `gorm:"column:target_id"`
	Details    string `gorm:"column:details"`
}

func (reportRow) TableName() string { return "reports" }

type outboxRow struct {
	ID            int64      `gorm:"column:id;primaryKey;autoIncrement"`
	EventID       string     `gorm:"column:event_id;default:gen_random_uuid()"`
	AggregateType string     `gorm:"column:aggregate_type"`
	AggregateID   string     `gorm:"column:aggregate_id"`
	EventType     string     `gorm:"column:event_type"`
	Payload       string     `gorm:"column:payload;type:jsonb"`
	PublishedAt   *time.Time `gorm:"column:published_at"`
	Attempts      int        `gorm:"column:attempts;default:0"`
}

func (outboxRow) TableName() string { return "outbox" }
