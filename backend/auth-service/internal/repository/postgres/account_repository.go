package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/model"
	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	_ service.AuthRepository = (*AuthRepository)(nil)
	_ service.AuthTx         = (*authTx)(nil)
)

type AuthRepository struct {
	db *gorm.DB
}

// NewAuth returns a PostgreSQL repository on db (see NewORM).
func NewAuth(db *gorm.DB) *AuthRepository {
	return &AuthRepository{db: db}
}

// WithTransaction executes account writes in one database transaction.
//
// Parameters:
//
//   - ctx: Controls transaction begin, commit and rollback operations.
//   - fn: Callback receiving the transaction; it must not retain or use it after returning.
//
// It returns nil after a successful commit.
//
// Errors:
//
//   - Begin errors: A transaction could not be started.
//   - Callback errors: fn failed; rollback is attempted and the callback error is returned.
//   - Commit errors: The transaction could not be committed.
func (r *AuthRepository) WithTransaction(ctx context.Context, fn func(service.AuthTx) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&authTx{tx: tx})
	})
}

type authTx struct {
	tx *gorm.DB
}

// in returns the transaction bound to ctx.
func (t *authTx) in(ctx context.Context) *gorm.DB {
	return t.tx.WithContext(ctx)
}

// CreateUser inserts an account within the current transaction.
//
// Parameters:
//
//   - ctx: Controls the insert query.
//   - user: Account email, username and already hashed password.
//
// It returns the stored user with its generated ID and UTC timestamps,
// or a zero User on failure.
//
// Errors:
//
//   - service.ErrEmailTaken: The unique email constraint was violated.
//   - Database errors: The insert or result scan failed, including context cancellation and deadlines.
func (t *authTx) CreateUser(ctx context.Context, user model.User) (model.User, error) {
	row := userRow{Email: user.Email, Username: user.Username, Status: user.Status}
	if row.Status == "" {
		row.Status = model.AccountActive
	}
	if user.PasswordHash != "" {
		row.PasswordHash = &user.PasswordHash
	}
	err := t.in(ctx).Select("email", "username", "password_hash", "status").
		Clauses(clause.Returning{}).Create(&row).Error
	if err != nil {
		return model.User{}, accountError(err)
	}

	return row.user(), nil
}

// CreateSession inserts a session only for an ACTIVE account. The account row
// is share-locked until commit, so a concurrent deletion Begin either waits and
// then revokes this session, or commits first and this insert is refused.
//
// Errors:
//
//   - service.ErrAccountUnavailable: the account is missing or not ACTIVE.
//   - Database errors.
func (t *authTx) CreateSession(ctx context.Context, session model.Session) error {
	tx := t.in(ctx)
	var account userRow
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("status").
		Where("id = ?", session.UserID).Take(&account).Error
	if notFound(err) || (err == nil && account.Status != model.AccountActive) {
		return service.ErrAccountUnavailable
	}
	if err != nil {
		return err
	}

	return tx.Create(&sessionRow{ID: session.ID, UserID: session.UserID, CreatedAt: session.CreatedAt}).Error
}

func (t *authTx) CreateRefreshToken(ctx context.Context, token model.RefreshToken) error {
	return t.in(ctx).Select("id", "session_id", "token_hash", "created_at", "expires_at").
		Create(&refreshTokenRow{ID: token.ID, SessionID: token.SessionID, TokenHash: token.TokenHash,
			CreatedAt: token.CreatedAt, ExpiresAt: token.ExpiresAt}).Error
}

func accountError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_unique" {
		return service.ErrEmailTaken
	}

	return err
}
