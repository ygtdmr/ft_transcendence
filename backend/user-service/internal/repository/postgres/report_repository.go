package postgres

import (
	"context"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
	"gorm.io/gorm"
)

var _ service.ReportStore = (*ReportRepository)(nil)

// ReportRepository stores reports.
type ReportRepository struct {
	db *gorm.DB
}

// NewReports returns a report store on db (see NewORM).
func NewReports(db *gorm.DB) *ReportRepository {
	return &ReportRepository{db: db}
}

// fileReportResult is the row users.file_report returns.
type fileReportResult struct {
	ReportID          *int64     `gorm:"column:out_report_id"`
	CreatedAt         *time.Time `gorm:"column:out_created_at"`
	RetryAfterSeconds *int64     `gorm:"column:retry_after_seconds"`
}

// FileReport implements service.ReportStore. users.file_report checks the
// window and inserts under one lock, so racing reports store one row. The
// target is not locked, because a report outlives the profile it names.
func (r *ReportRepository) FileReport(ctx context.Context, report service.NewReport) (service.StoredReport, error) {
	db := r.db.WithContext(ctx)
	deleting := db.Session(&gorm.Session{NewDB: true}).Model(&deletionRow{}).Select("1").
		Where("deletion_operations.user_id = profiles.user_id")
	available, err := exists(db, &profileRow{}, "user_id = ? AND NOT EXISTS (?)", report.TargetID, deleting)
	if err != nil {
		return service.StoredReport{}, classify(err)
	}
	if !available {
		return service.StoredReport{}, service.ErrUserNotFound
	}

	// The window check and the insert share one lock inside a SQL function,
	// which GORM calls as a table source.
	var result fileReportResult
	err = db.Table("file_report(?, ?, ?, ?, ?, make_interval(secs => ?))",
		report.ReporterID, report.TargetID, report.Reason, report.Details, report.RoomID, report.Window.Seconds()).
		Select("out_report_id, out_created_at, retry_after_seconds").Scan(&result).Error
	if err != nil {
		return service.StoredReport{}, classify(err)
	}
	if result.ReportID == nil {
		return service.StoredReport{}, &service.AlreadyReportedError{RetryAfterSeconds: *result.RetryAfterSeconds}
	}

	return service.StoredReport{ID: *result.ReportID, CreatedAt: result.CreatedAt.UTC()}, nil
}
