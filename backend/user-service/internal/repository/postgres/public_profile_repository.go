package postgres

import (
	"context"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
)

// PublicProfileRepository reads one profile with the viewer's relationship facts.
type PublicProfileRepository struct {
	db *gorm.DB
}

// NewPublicProfiles returns the public profile repository on db (see NewORM).
func NewPublicProfiles(db *gorm.DB) *PublicProfileRepository {
	return &PublicProfileRepository{db: db}
}

// PublicProfile implements service.PublicProfileStore. It reads the profile and
// the viewer's relationship facts in one statement, with the same facts as
// user search.
func (r *PublicProfileRepository) PublicProfile(ctx context.Context, viewerID, userID int64) (service.StoredUserMatch, error) {
	var row matchRow
	err := matches(r.db.WithContext(ctx), viewerID).Where("p.user_id = ?", userID).Take(&row).Error
	if notFound(err) {
		return service.StoredUserMatch{}, service.ErrUserNotFound
	}
	if err != nil {
		return service.StoredUserMatch{}, classify(err)
	}

	return row.match(), nil
}
