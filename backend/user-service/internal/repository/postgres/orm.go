package postgres

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// NewORM returns the GORM handle every repository uses. It runs on pool, so
// the connections keep the pool's limits and the search_path limited to
// Schema; closing pool closes it too.
//
// Errors:
//
//   - GORM could not initialize the dialector on the pool.
func NewORM(pool *pgxpool.Pool) (*gorm.DB, error) {
	return gorm.Open(postgres.New(postgres.Config{Conn: stdlib.OpenDBFromPool(pool)}), &gorm.Config{
		Logger:                 logger.Discard,
		SkipDefaultTransaction: true,
		DisableAutomaticPing:   true,
		NowFunc:                func() time.Time { return time.Now().UTC() },
	})
}

// inTx runs fn in one transaction. A failure of fn or of the commit is
// classified, so a lost connection is service.ErrUnavailable.
func inTx(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	return classify(db.WithContext(ctx).Transaction(fn))
}

func notFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

// lockAccount serializes every lifecycle change of one user_id for the rest of
// the transaction. Account deletion takes the same lock, so a provisioning
// request and a deletion for the same user never interleave. PostgreSQL
// advisory locks have no ORM form, so this is one SQL statement.
func lockAccount(tx *gorm.DB, userID int64) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", accountLockKey(userID)).Error
}

// accountLockKey names the advisory lock for one user_id.
func accountLockKey(userID int64) string {
	return "users.account:" + strconv.FormatInt(userID, 10)
}

// lockPair serializes all relationship changes of one unordered user pair for
// the transaction. It always comes before any friend_requests row lock, the
// same order the block and friend request triggers use, so they cannot deadlock.
func lockPair(tx *gorm.DB, first, second int64) error {
	return tx.Exec("SELECT users.lock_user_pair(?, ?)", first, second).Error
}

// exists reports whether query on model matches a row.
func exists(tx *gorm.DB, model any, query string, args ...any) (bool, error) {
	var count int64
	err := tx.Model(model).Where(query, args...).Limit(1).Count(&count).Error

	return count > 0, err
}

// ensureNotDeleted returns *service.UserDeletedError when deletion is recorded for userID.
func ensureNotDeleted(tx *gorm.DB, userID int64) error {
	deleted, err := exists(tx, &deletionRow{}, "user_id = ?", userID)
	if err != nil {
		return err
	}
	if deleted {
		return &service.UserDeletedError{UserID: userID}
	}

	return nil
}

// pair returns the ids in the order friendships and friend_requests store them.
func pair(first, second int64) (low, high int64) {
	return min(first, second), max(first, second)
}

// pairBlocked reports a block in either direction.
func pairBlocked(tx *gorm.DB, first, second int64) (bool, error) {
	return exists(tx, &blockRow{}, "(blocker_id = ? AND blocked_id = ?) OR (blocker_id = ? AND blocked_id = ?)",
		first, second, second, first)
}

// activeFriendship reports an active friendship between the pair.
func activeFriendship(tx *gorm.DB, first, second int64) (bool, error) {
	low, high := pair(first, second)
	return exists(tx, &friendshipRow{}, "user_low = ? AND user_high = ? AND active", low, high)
}

// commitError is a failed commit: the change may or may not have been applied.
type commitError struct{ err error }

func (e *commitError) Error() string { return "commit: " + e.err.Error() }
func (e *commitError) Unwrap() error { return e.err }

// runTx runs fn in one transaction like gorm.DB.Transaction, but reports a
// failed commit as *commitError, so a caller can tell "not applied" from
// "outcome unknown".
func runTx(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	tx := db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return tx.Error
	}
	committed := false
	defer func() {
		if !committed {
			tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	committed = true
	if err := tx.Commit().Error; err != nil {
		return &commitError{err: err}
	}

	return nil
}

// sortedUnique returns ids ascending, without repeats.
func sortedUnique(ids []int64) []int64 {
	slices.Sort(ids)
	return slices.Compact(ids)
}
