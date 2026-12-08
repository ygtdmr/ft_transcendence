package postgres

import (
	"context"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.UserSearchStore = (*UserSearchRepository)(nil)

// UserSearchRepository finds users by username.
type UserSearchRepository struct {
	db *gorm.DB
}

// NewUserSearch returns a search store on db (see NewORM).
func NewUserSearch(db *gorm.DB) *UserSearchRepository {
	return &UserSearchRepository{db: db}
}

// matchRow is one profile with the viewer's relationship facts.
type matchRow struct {
	UserID            int64  `gorm:"column:user_id"`
	Username          string `gorm:"column:username"`
	AvatarKind        string `gorm:"column:avatar_kind"`
	AvatarRef         string `gorm:"column:avatar_ref"`
	ViewerBlocks      bool   `gorm:"column:viewer_blocks"`
	Friends           bool   `gorm:"column:friends"`
	PendingRequestID  int64  `gorm:"column:pending_request_id"`
	PendingFromViewer bool   `gorm:"column:pending_from_viewer"`
}

func (row matchRow) match() service.StoredUserMatch {
	var match service.StoredUserMatch
	match.Profile = service.StoredProfile{UserID: row.UserID, Username: row.Username,
		AvatarKind: row.AvatarKind, AvatarRef: row.AvatarRef}
	match.Facts.ViewerBlocks, match.Facts.Friends = row.ViewerBlocks, row.Friends
	match.Facts.PendingRequestID, match.Facts.PendingFromViewer = row.PendingRequestID, row.PendingFromViewer

	return match
}

// matches selects profiles that are not being deleted, each with viewerID's
// relationship facts, in one statement and so from one snapshot. A pair has at
// most one pending request, so the join cannot repeat a profile.
func matches(db *gorm.DB, viewerID int64) *gorm.DB {
	scoped := db.Session(&gorm.Session{NewDB: true})
	blocks := scoped.Model(&blockRow{}).Select("1").
		Where("blocks.blocker_id = ? AND blocks.blocked_id = p.user_id", viewerID)
	friends := scoped.Model(&friendshipRow{}).Select("1").
		Where("friendships.user_low = LEAST(?::bigint, p.user_id)", viewerID).
		Where("friendships.user_high = GREATEST(?::bigint, p.user_id) AND friendships.active", viewerID)
	deleting := scoped.Model(&deletionRow{}).Select("1").Where("deletion_operations.user_id = p.user_id")

	return db.Table("profiles AS p").
		Select("p.user_id, p.username, p.avatar_kind, COALESCE(p.avatar_ref, '') AS avatar_ref, "+
			"EXISTS (?) AS viewer_blocks, EXISTS (?) AS friends, "+
			"COALESCE(q.id, 0) AS pending_request_id, COALESCE(q.requester_id = ?, false) AS pending_from_viewer",
			blocks, friends, viewerID).
		Joins("LEFT JOIN friend_requests q ON q.user_low = LEAST(?::bigint, p.user_id) "+
			"AND q.user_high = GREATEST(?::bigint, p.user_id) AND q.state = ?",
			viewerID, viewerID, service.FriendRequestPending).
		Where("NOT EXISTS (?)", deleting)
}

// SearchUsers implements service.UserSearchStore. strpos treats the query as
// plain text, so "_" and "%" match themselves. The compared key is the same one
// the username uniqueness index uses. Prefix matches come first.
func (r *UserSearchRepository) SearchUsers(ctx context.Context, viewerID int64, query string, limit, offset int) ([]service.StoredUserMatch, error) {
	var rows []matchRow
	err := matches(r.db.WithContext(ctx), viewerID).
		Where("p.user_id <> ? AND strpos(lower(btrim(p.username)), lower(?::text)) > 0", viewerID, query).
		Clauses(clause.OrderBy{Expression: clause.Expr{
			SQL:                "strpos(lower(btrim(p.username)), lower(?::text)) = 1 DESC, lower(btrim(p.username)), p.user_id",
			Vars:               []any{query},
			WithoutParentheses: true,
		}}).
		Limit(limit).Offset(offset).Find(&rows).Error
	if err != nil {
		return nil, classify(err)
	}
	found := make([]service.StoredUserMatch, 0, len(rows))
	for _, row := range rows {
		found = append(found, row.match())
	}

	return found, nil
}
