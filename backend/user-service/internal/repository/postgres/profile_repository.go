package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
)

var _ service.ProfileStore = (*ProfileRepository)(nil)

const (
	codeUniqueViolation = "23505"
	usernameKey         = "profiles_username_key"
)

type ProfileRepository struct {
	db *gorm.DB
}

// NewProfile returns a profile store on db (see NewORM).
func NewProfile(db *gorm.DB) *ProfileRepository {
	return &ProfileRepository{db: db}
}

// Provision applies the contract's decision order in one transaction.
//
// Parameters:
//
//   - ctx: Controls the transaction.
//   - record: Canonical request with its fingerprint.
//
// Flow, under the account lock for record.UserID:
//
//  1. Account deletion is recorded for the user: USER_DELETED.
//  2. The operation exists: identical fingerprint replays the stored receipt;
//     a different one is OPERATION_CONFLICT.
//  3. Another operation or a profile already owns the user: USER_ALREADY_PROVISIONED.
//  4. Insert the operation record and the profile with the default avatar. A
//     username clash is USERNAME_TAKEN and rolls the operation back with it, so
//     a failed attempt never leaves a username reserved.
//
// Concurrent identical requests produce exactly one profile: the account lock
// and the operation primary key make the later one see the committed record.
// Concurrent requests for the same normalized username let at most one user
// succeed through the unique username index. Nothing is ever overwritten.
//
// Errors:
//
//   - *service.UserDeletedError, service.ErrOperationConflict,
//     service.ErrUserAlreadyProvisioned, service.ErrUsernameTaken: see the flow.
//   - service.ErrUnavailable: the database could not be reached.
//   - Other database errors: the transaction was rolled back.
func (r *ProfileRepository) Provision(ctx context.Context, record service.ProvisionRecord) (service.ProvisionResult, error) {
	var result service.ProvisionResult
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		var err error
		result, err = provision(tx, record)
		return err
	})
	if err != nil {
		return service.ProvisionResult{}, err
	}

	return result, nil
}

func provision(tx *gorm.DB, record service.ProvisionRecord) (service.ProvisionResult, error) {
	if err := lockAccount(tx, record.UserID); err != nil {
		return service.ProvisionResult{}, err
	}
	if err := ensureNotDeleted(tx, record.UserID); err != nil {
		return service.ProvisionResult{}, err
	}

	var stored provisioningRow
	err := tx.Where("operation_id = ? AND state = ?", record.OperationID, "completed").Take(&stored).Error
	switch {
	case err == nil && stored.PayloadFingerprint == record.Fingerprint:
		return service.ProvisionResult{Receipt: receiptOf(stored), Created: false}, nil
	case err == nil:
		return service.ProvisionResult{}, service.ErrOperationConflict
	case !notFound(err):
		return service.ProvisionResult{}, err
	}

	owned, err := exists(tx, &provisioningRow{}, "user_id = ?", record.UserID)
	if err == nil && !owned {
		owned, err = exists(tx, &profileRow{}, "user_id = ?", record.UserID)
	}
	if err != nil {
		return service.ProvisionResult{}, err
	}
	if owned {
		return service.ProvisionResult{}, service.ErrUserAlreadyProvisioned
	}

	operation := provisioningRow{OperationID: record.OperationID, UserID: record.UserID, State: "completed",
		PayloadFingerprint: record.Fingerprint, CompletedAt: gormNow(tx)}
	if err := tx.Create(&operation).Error; err != nil {
		// Another transaction committed the same operation id for a different
		// user between the lookup above and this insert.
		if isUniqueViolation(err, "") {
			return service.ProvisionResult{}, service.ErrOperationConflict
		}
		return service.ProvisionResult{}, err
	}

	profile := profileRow{UserID: record.UserID, Username: record.Username, CreatedAt: record.CreatedAt}
	if err := tx.Select("user_id", "username", "created_at").Create(&profile).Error; err != nil {
		if isUniqueViolation(err, usernameKey) {
			return service.ProvisionResult{}, service.ErrUsernameTaken
		}
		return service.ProvisionResult{}, err
	}

	return service.ProvisionResult{Receipt: receiptOf(operation), Created: true}, nil
}

// gormNow returns the transaction's clock reading, as now() would store it.
func gormNow(tx *gorm.DB) *time.Time {
	var now time.Time
	if err := tx.Raw("SELECT now()").Scan(&now).Error; err != nil {
		now = tx.NowFunc()
	}

	return &now
}

func receiptOf(row provisioningRow) service.Receipt {
	receipt := service.Receipt{OperationID: row.OperationID, UserID: row.UserID, Outcome: service.OutcomeProvisioned}
	if row.CompletedAt != nil {
		receipt.CompletedAt = row.CompletedAt.UTC()
	}

	return receipt
}

// ReceiptByOperation reads the receipt of one completed operation.
//
// Errors:
//
//   - service.ErrProvisioningNotFound: no completed operation has this id.
//   - *service.UserDeletedError: account deletion is recorded for its user.
//   - service.ErrUnavailable or other database errors.
func (r *ProfileRepository) ReceiptByOperation(ctx context.Context, operationID string) (service.Receipt, error) {
	receipt, err := r.readReceipt(ctx, "operation_id = ?", operationID)
	if err != nil {
		return service.Receipt{}, err
	}
	if err := ensureNotDeleted(r.db.WithContext(ctx), receipt.UserID); err != nil {
		return service.Receipt{}, classify(err)
	}

	return receipt, nil
}

// ReceiptByUser reads the receipt of the operation of record for userID.
//
// Errors:
//
//   - *service.UserDeletedError: account deletion is recorded for userID.
//   - service.ErrProvisioningNotFound: no completed operation exists for userID.
//   - service.ErrUnavailable or other database errors.
func (r *ProfileRepository) ReceiptByUser(ctx context.Context, userID int64) (service.Receipt, error) {
	if err := ensureNotDeleted(r.db.WithContext(ctx), userID); err != nil {
		return service.Receipt{}, classify(err)
	}

	return r.readReceipt(ctx, "user_id = ?", userID)
}

func (r *ProfileRepository) readReceipt(ctx context.Context, condition string, value any) (service.Receipt, error) {
	var row provisioningRow
	err := r.db.WithContext(ctx).Where("state = ?", "completed").Where(condition, value).Take(&row).Error
	if notFound(err) {
		return service.Receipt{}, service.ErrProvisioningNotFound
	}
	if err != nil {
		return service.Receipt{}, classify(err)
	}

	return receiptOf(row), nil
}

// isUniqueViolation reports a unique violation, on constraint when it is not empty.
func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) && pgErr.Code == codeUniqueViolation &&
		(constraint == "" || pgErr.ConstraintName == constraint)
}

// classify marks connectivity failures as service.ErrUnavailable so callers
// answer 503 and may retry. Domain errors and other failures pass through.
func classify(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case len(pgErr.Code) == 5 && pgErr.Code[:2] == "08", // connection exception
			pgErr.Code == "53300",                                               // too_many_connections
			pgErr.Code == "57P01", pgErr.Code == "57P02", pgErr.Code == "57P03": // shutdown, cannot connect now
			return fmt.Errorf("%w: %w", service.ErrUnavailable, err)
		}
		return err
	}
	var connectErr *pgconn.ConnectError
	var netErr net.Error
	if errors.As(err, &connectErr) || errors.As(err, &netErr) || pgconn.SafeToRetry(err) ||
		errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", service.ErrUnavailable, err)
	}

	return err
}

var _ service.ProfileReader = (*ProfileRepository)(nil)

// StoredProfile reads the current profile row and the user's deletion state together.
//
// Errors:
//
//   - *service.UserDeletedError: account deletion is recorded for userID.
//   - service.ErrUserNotFound: no profile exists for userID.
//   - service.ErrUnavailable or other database errors.
func (r *ProfileRepository) StoredProfile(ctx context.Context, userID int64) (service.StoredProfile, error) {
	var profile service.StoredProfile
	// One snapshot answers both questions, so a deletion that commits between
	// two reads cannot be missed.
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureNotDeleted(tx, userID); err != nil {
			return err
		}
		var row profileRow
		if err := tx.Where("user_id = ?", userID).Take(&row).Error; err != nil {
			if notFound(err) {
				return service.ErrUserNotFound
			}
			return err
		}
		profile = service.StoredProfile{UserID: row.UserID, Username: row.Username, AvatarKind: row.AvatarKind,
			AvatarRef: row.ref(), CreatedAt: row.CreatedAt.UTC()}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return service.StoredProfile{}, classify(err)
	}

	return profile, nil
}
