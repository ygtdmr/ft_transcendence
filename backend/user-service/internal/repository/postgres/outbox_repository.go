package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ service.OutboxStore = (*OutboxRepository)(nil)

// AppendEvent records event in tx, the transaction of the change it
// describes, so both commit or roll back together.
//
// It returns the stable event_id consumers deduplicate by.
//
// Errors:
//
//   - service.ErrInvalidEvent: unknown type, bad aggregate or non-object payload.
//   - service.ErrUnavailable or other database errors.
func AppendEvent(tx *gorm.DB, event service.OutboxEvent) (string, error) {
	if err := event.Validate(); err != nil {
		return "", err
	}
	payload, err := event.PayloadJSON()
	if err != nil {
		return "", err
	}
	row := outboxRow{AggregateType: event.AggregateType, AggregateID: event.AggregateID,
		EventType: event.EventType, Payload: string(payload)}
	err = tx.Select("aggregate_type", "aggregate_id", "event_type", "payload").
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}, {Name: "event_id"}}}).
		Create(&row).Error
	if err != nil {
		return "", classify(err)
	}

	return row.EventID, nil
}

// OutboxRepository claims and marks outbox rows for the relay.
type OutboxRepository struct {
	db *gorm.DB
}

// NewOutbox returns an outbox store on db (see NewORM).
func NewOutbox(db *gorm.DB) *OutboxRepository {
	return &OutboxRepository{db: db}
}

// claimedRow is one outbox row as the relay reads it.
type claimedRow struct {
	ID            int64     `gorm:"column:id"`
	EventID       string    `gorm:"column:event_id"`
	EventType     string    `gorm:"column:event_type"`
	AggregateType string    `gorm:"column:aggregate_type"`
	AggregateID   string    `gorm:"column:aggregate_id"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	Payload       []byte    `gorm:"column:payload"`
	Attempts      int       `gorm:"column:attempts"`
}

// claimDue selects due rows that are the oldest unpublished row of their
// aggregate. FOR UPDATE SKIP LOCKED keeps concurrent relays off rows another
// relay holds, and the head-of-aggregate rule keeps a later row of a locked or
// delayed aggregate from overtaking it.
func claimDue(tx *gorm.DB, limit int) ([]claimedRow, error) {
	older := tx.Session(&gorm.Session{NewDB: true}).Table("outbox AS p").Select("1").
		Where("p.published_at IS NULL AND p.aggregate_type = o.aggregate_type").
		Where("p.aggregate_id = o.aggregate_id AND p.id < o.id")
	var rows []claimedRow
	err := tx.Table("outbox AS o").
		Select("o.id, o.event_id::text AS event_id, o.event_type, o.aggregate_type, o.aggregate_id, "+
			"o.created_at, o.payload, o.attempts").
		Where("o.published_at IS NULL AND o.next_attempt_at <= now()").
		Where("NOT EXISTS (?)", older).
		Order("o.id").Limit(limit).
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "o"}, Options: "SKIP LOCKED"}).
		Find(&rows).Error

	return rows, err
}

// DeliverBatch implements service.OutboxStore. The rows stay locked while
// deliver publishes them, and results are written in the same transaction.
// A crash or failed commit after a broker confirm leaves the row unpublished,
// so it is delivered again with the same event_id: duplicates are possible,
// loss is not.
func (r *OutboxRepository) DeliverBatch(ctx context.Context, limit int,
	deliver func([]service.OutboxMessage) []service.DeliveryResult) (int, error) {
	if limit < 1 || limit > 500 {
		return 0, errors.New("outbox batch limit must be between 1 and 500")
	}
	var delivered int
	err := inTx(ctx, r.db, func(tx *gorm.DB) error {
		rows, err := claimDue(tx, limit)
		if err != nil || len(rows) == 0 {
			return err
		}
		batch := make([]service.OutboxMessage, 0, len(rows))
		claimed := make(map[int64]bool, len(rows))
		for _, row := range rows {
			batch = append(batch, service.OutboxMessage{ID: row.ID, EventID: row.EventID, EventType: row.EventType,
				AggregateType: row.AggregateType, AggregateID: row.AggregateID, OccurredAt: row.CreatedAt.UTC(),
				Payload: row.Payload, Attempts: row.Attempts})
			claimed[row.ID] = true
		}

		for _, result := range deliver(batch) {
			if !claimed[result.ID] {
				return fmt.Errorf("outbox result for unclaimed row %d", result.ID)
			}
			if err := recordResult(tx, result); err != nil {
				return err
			}
		}
		delivered = len(batch)
		return nil
	})
	if err != nil {
		return 0, err
	}

	return delivered, nil
}

func recordResult(tx *gorm.DB, result service.DeliveryResult) error {
	row := tx.Model(&outboxRow{}).Where("id = ?", result.ID)
	switch {
	case result.Skipped:
		return nil
	case result.Published:
		return row.Updates(map[string]any{"published_at": gorm.Expr("now()"), "last_error": nil}).Error
	default:
		return row.Updates(map[string]any{
			"attempts":        gorm.Expr("attempts + 1"),
			"last_error":      gorm.Expr("left(?, 2000)", result.Code),
			"next_attempt_at": result.RetryAt,
		}).Error
	}
}
