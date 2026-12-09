package unit_test

import (
	"context"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/client/authclient"
)

// testSessions accepts only "valid", as user 42.
type testSessions struct{}

func (testSessions) ValidateSession(_ context.Context, session string) (int64, error) {
	if session != "valid" {
		return 0, authclient.ErrSessionInvalid
	}
	return 42, nil
}
