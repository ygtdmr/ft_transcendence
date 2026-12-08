package postgres

import (
	"context"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
)

var _ service.AvatarReferences = (*AvatarRepository)(nil)

// ReferencedUploads implements service.AvatarReferences.
func (r *AvatarRepository) ReferencedUploads(ctx context.Context, keys []string) (map[string]bool, error) {
	var refs []string
	if err := r.db.WithContext(ctx).Model(&profileRow{}).
		Where("avatar_kind = ? AND avatar_ref IN ?", service.AvatarUpload, keys).
		Pluck("avatar_ref", &refs).Error; err != nil {
		return nil, classify(err)
	}
	referenced := make(map[string]bool, len(refs))
	for _, ref := range refs {
		referenced[ref] = true
	}

	return referenced, nil
}
