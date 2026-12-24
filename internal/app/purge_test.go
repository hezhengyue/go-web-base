package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/store"
)

// 删除过期审计和写清理审计必须同事务：审计插入失败时，已删的记录要回滚。
func TestPurgeAuditLogsAtomic(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "purge.db")
	cfg := config.Config{
		DBPath:      dbPath,
		DBDSN:       config.SQLiteDSN(dbPath),
		ConnTimeout: 5 * time.Second,
	}
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	q := store.New(db)
	ctx := context.Background()
	old := time.Now().AddDate(0, 0, -200).Unix()
	if err := q.CreateAuditLog(ctx, store.CreateAuditLogParams{
		EventType: "system", Module: "old", Action: "event", Outcome: "success",
		ActorName: "tester", Detail: "{}", CreatedAt: old,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER block_purge_audit
		BEFORE INSERT ON audit_logs BEGIN SELECT RAISE(FAIL, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cutoff := time.Now().AddDate(0, 0, -180).Unix()
	if _, err := purgeAuditLogsOnce(ctx, db, log, 180, cutoff); err == nil {
		t.Fatal("purge succeeded even though the audit insert was blocked")
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("deleted audit rows were not rolled back: %d rows left, want 1", rows)
	}

	if _, err := db.ExecContext(ctx, `DROP TRIGGER block_purge_audit`); err != nil {
		t.Fatal(err)
	}
	deleted, err := purgeAuditLogsOnce(ctx, db, log, 180, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("audit rows = %d, want only the purge event", rows)
	}
	var action string
	if err := db.QueryRowContext(ctx, `SELECT action FROM audit_logs`).Scan(&action); err != nil {
		t.Fatal(err)
	}
	if action != "purge" {
		t.Fatalf("remaining audit action = %q, want purge", action)
	}
}
