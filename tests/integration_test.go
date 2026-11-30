package tests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"goweb/internal/platform/database"
	"goweb/internal/platform/session"
	"goweb/internal/store"
	"goweb/internal/users"
)

func TestMigrationAndIdempotentSeed(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	roles, err := q.ListRoles(ctx)
	if err != nil || len(roles) != 2 {
		t.Fatalf("roles: %v %v", roles, err)
	}
	perms, err := q.ListPermissionsForUser(ctx, 1)
	if err != nil || len(perms) == 0 {
		t.Fatalf("admin permissions: %v %v", perms, err)
	}
	if count, err := q.CountUsers(ctx); err != nil || count != 1 {
		t.Fatalf("user count = %d, %v", count, err)
	}

	// Re-running seed must not duplicate anything.
	if err := database.Seed(ctx, db, testPassword, nil); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if count, err := q.CountUsers(ctx); err != nil || count != 1 {
		t.Fatalf("seed is not idempotent: %d, %v", count, err)
	}
	if roles, err := q.ListRoles(ctx); err != nil || len(roles) != 2 {
		t.Fatalf("seed duplicated roles: %d, %v", len(roles), err)
	}
}

func TestCreateUserTransactionRollsBack(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	countRows := func() (int, int, int) {
		var usersN, rolesN, auditN int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&usersN); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_roles`).Scan(&rolesN); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&auditN); err != nil {
			t.Fatal(err)
		}
		return usersN, rolesN, auditN
	}
	beforeUsers, beforeRoles, beforeAudit := countRows()
	_, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "rollback-user", DisplayName: "Rollback", Password: testPassword,
		RoleCodes: []string{"admin", "bogus-role"}, ActorName: "admin",
	})
	if err == nil || !errors.Is(err, users.ErrUnknownRole) {
		t.Fatalf("expected unknown role error, got %v", err)
	}
	afterUsers, afterRoles, afterAudit := countRows()
	if afterUsers != beforeUsers || afterRoles != beforeRoles || afterAudit != beforeAudit {
		t.Fatalf("transaction did not roll back: before=(%d,%d,%d) after=(%d,%d,%d)",
			beforeUsers, beforeRoles, beforeAudit, afterUsers, afterRoles, afterAudit)
	}
}

func TestMultiRoleUserAggregatesToSingleRow(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "multi", DisplayName: "Multi Role", Password: testPassword,
		RoleCodes: []string{"admin", "viewer"}, ActorName: "admin",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	rows, err := q.ListUsersFiltered(ctx, store.ListUsersFilteredParams{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range rows {
		if row.ID == id {
			found++
			parts := strings.Split(row.RoleCodes, ",")
			if len(parts) != 2 || !strings.Contains(row.RoleCodes, "admin") || !strings.Contains(row.RoleCodes, "viewer") {
				t.Fatalf("incomplete role aggregation: %q / %q", row.RoleCodes, row.RoleNames)
			}
		}
	}
	if found != 1 {
		t.Fatalf("user appeared %d times, want exactly 1", found)
	}
}

func TestStatusChangeRevokesSessionsInSameTransaction(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure)
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	// The last-active-admin guard requires a second admin before disabling
	// this one.
	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "admin-two", DisplayName: "Admin Two", Password: testPassword,
		RoleCodes: []string{"admin"}, ActorName: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := users.SetStatusTx(ctx, db, q, nil, user.ID, "disabled", user.ID, "admin", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.GetSession(ctx, token); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("session survived disable: %v", err)
	}
	updated, err := q.GetUserByID(ctx, user.ID)
	if err != nil || updated.Status != "disabled" {
		t.Fatalf("status not updated: %+v %v", updated, err)
	}
	logs, err := q.ListAuditLogsFiltered(ctx, store.ListAuditLogsFilteredParams{Limit: 10})
	if err != nil || len(logs) == 0 || logs[0].Action != "disable" {
		t.Fatalf("audit action not recorded: %+v %v", logs, err)
	}
}
