package integration_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	userpostgres "github.com/melmut-42/ft_transcendence/backend/user-service/internal/repository/postgres"
	"github.com/melmut-42/ft_transcendence/backend/user-service/migrations"
)

// TestMigrationRemovesBlocksAndReports checks migration 10 on data written
// under migration 9.
//
// Flow:
//
//  1. Migrate a fresh database to version 9.
//  2. Store an active friendship, a friendship suspended by a block, a pending
//     request, a request the block cancelled and a report.
//  3. Migrate to the latest version.
//
// Expected output:
//
//   - The suspended friendship is deleted; the active one stays.
//   - Requests keep their states; the cancelled one is not reopened.
//   - The blocks and reports tables, file_report and the active column are gone.
//   - A new request beside the remaining friendship is still refused.
//   - The down migration restores the old schema and the up migration
//     applies again.
func TestMigrationRemovesBlocksAndReports(t *testing.T) {
	dsn := freshDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	raw, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, raw, "CREATE SCHEMA users")
	raw.Close()
	scoped, err := userpostgres.DSNWithSchema(dsn)
	if err != nil {
		t.Fatal(err)
	}
	source, err := iofs.New(migrations.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrate.NewWithSourceInstance("iofs", source, "pgx5://"+scoped[strings.Index(scoped, "://")+3:])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = runner.Close() }()
	if err := runner.Migrate(9); err != nil {
		t.Fatalf("migrate to 9: %v", err)
	}

	pool, err := pgxpool.New(ctx, scoped)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	seedProfiles(t, pool, 1, 2, 3, 4, 5, 6)
	mustExec(t, pool, "INSERT INTO friendships (user_low, user_high, initiated_by) VALUES (1, 2, 1), (3, 4, 3)")
	mustExec(t, pool, "INSERT INTO friend_requests (requester_id, addressee_id) VALUES (5, 6), (1, 5)")
	mustExec(t, pool, "INSERT INTO blocks (blocker_id, blocked_id) VALUES (3, 4), (1, 5)")
	mustExec(t, pool, "INSERT INTO reports (reporter_id, target_id, reason) VALUES (1, 2, 'spam')")

	if err := userpostgres.Migrate(ctx, dsn); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	if got := count(t, pool, "SELECT count(*) FROM friendships WHERE user_low = 1 AND user_high = 2"); got != 1 {
		t.Fatalf("active friendship rows = %d, want 1", got)
	}
	if got := count(t, pool, "SELECT count(*) FROM friendships WHERE user_low = 3"); got != 0 {
		t.Fatalf("suspended friendship rows = %d, want 0", got)
	}
	if got := count(t, pool, "SELECT count(*) FROM friend_requests WHERE requester_id = 5 AND state = 'pending'"); got != 1 {
		t.Fatalf("pending requests = %d, want 1", got)
	}
	if got := count(t, pool, "SELECT count(*) FROM friend_requests WHERE requester_id = 1 AND state = 'cancelled'"); got != 1 {
		t.Fatalf("cancelled requests = %d, want 1", got)
	}
	for _, check := range []string{
		"SELECT count(*) FROM pg_tables WHERE schemaname = 'users' AND tablename IN ('blocks', 'reports')",
		"SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'users' AND p.proname IN ('file_report', 'blocks_apply', 'blocks_release')",
		"SELECT count(*) FROM information_schema.columns WHERE table_schema = 'users' AND table_name = 'friendships' AND column_name = 'active'",
	} {
		if got := count(t, pool, check); got != 0 {
			t.Fatalf("%s = %d, want 0", check, got)
		}
	}
	wantViolation(t, exec(pool, "INSERT INTO friend_requests (requester_id, addressee_id) VALUES (2, 1)"),
		codeCheck, "friend_requests_no_active_friendship")

	// The down migration brings the empty tables back and the up migration runs again.
	if err := runner.Migrate(9); err != nil {
		t.Fatalf("migrate down to 9: %v", err)
	}
	if got := count(t, pool, "SELECT count(*) FROM friendships WHERE active"); got != 1 {
		t.Fatalf("friendships after down = %d, want 1 active", got)
	}
	mustExec(t, pool, "INSERT INTO blocks (blocker_id, blocked_id) VALUES (1, 2)")
	if got := count(t, pool, "SELECT count(*) FROM friendships WHERE NOT active"); got != 1 {
		t.Fatal("a block after the down migration must suspend the friendship")
	}
	if err := userpostgres.Migrate(ctx, dsn); err != nil {
		t.Fatalf("Migrate() after down error = %v", err)
	}
	if got := count(t, pool, "SELECT count(*) FROM friendships"); got != 0 {
		t.Fatalf("friendships after the second up = %d, want 0", got)
	}
}
