package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"goweb/internal/platform/audit"
	"goweb/internal/platform/dberr"
	"goweb/internal/platform/security"
	"goweb/internal/platform/session"
	"goweb/internal/store"
)

// Sentinel errors map cleanly onto 4xx responses.
var (
	ErrDuplicateUsername = errors.New("username already exists")
	ErrUnknownRole       = errors.New("unknown role")
	ErrInvalidPassword   = errors.New("invalid current password")
	ErrInvalidInput      = errors.New("invalid input")
	ErrUserNotFound      = errors.New("user not found")
	// ErrLastAdmin protects the system from losing all active administrators.
	ErrLastAdmin = errors.New("cannot disable or demote the last active administrator")
)

// guardLastAdmin refuses to disable or demote the final active admin. It runs
// inside the caller's transaction (via qt) so concurrent operators cannot both
// slip past the check. codesBefore is the user's current role set and
// codesAfter the set they will hold afterwards; demotion is only relevant when
// admin is dropped from an active admin.
func guardLastAdmin(ctx context.Context, qt *store.Queries, user store.User, codesBefore, codesAfter []string) error {
	if user.Status != "active" || !containsCode(codesBefore, "admin") {
		return nil
	}
	if containsCode(codesAfter, "admin") {
		return nil
	}
	count, err := qt.CountActiveAdmins(ctx)
	if err != nil {
		return fmt.Errorf("count active admins: %w", err)
	}
	if count <= 1 {
		return ErrLastAdmin
	}
	return nil
}

func containsCode(codes []string, want string) bool {
	for _, c := range codes {
		if c == want {
			return true
		}
	}
	return false
}

// CreateUserInput carries the data needed by the atomic create-user operation.
type CreateUserInput struct {
	Username    string
	DisplayName string
	Password    string
	RoleCodes   []string
	ActorID     int64
	ActorName   string
	IP          string
	UserAgent   string
	RequestID   string
}

// CreateUserTx writes users + user_roles + audit_logs in one transaction.
// Any failure (including an unknown role) rolls back all three.
func CreateUserTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger, in CreateUserInput) (int64, error) {
	if err := security.ValidatePasswordStrength(in.Password); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if err := security.ValidateUsername(in.Username); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if err := security.ValidateDisplayName(in.DisplayName); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	// ValidateDisplayName checks the trimmed value, so store exactly what was
	// validated; otherwise leading/trailing whitespace leaks into the database.
	in.Username = security.NormaliseUsername(in.Username)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.RoleCodes = security.NormaliseRoleCodes(in.RoleCodes)
	if _, err := q.GetUserByUsername(ctx, in.Username); err == nil {
		return 0, ErrDuplicateUsername
	} else if !dberr.IsNotFound(err) {
		return 0, fmt.Errorf("check username: %w", err)
	}
	hash, err := security.HashPassword(in.Password)
	if err != nil {
		return 0, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin create user: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	now := time.Now().Unix()
	user, err := qt.CreateUser(ctx, store.CreateUserParams{
		Username: in.Username, DisplayName: in.DisplayName,
		PasswordHash: hash, Status: "active", MustChangePassword: 0,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		if dberr.IsUnique(err) {
			return 0, ErrDuplicateUsername
		}
		return 0, fmt.Errorf("insert user: %w", err)
	}
	for _, code := range in.RoleCodes {
		role, err := qt.GetRoleByCode(ctx, code)
		if err != nil {
			if dberr.IsNotFound(err) {
				return 0, fmt.Errorf("%w: %s", ErrUnknownRole, code)
			}
			return 0, fmt.Errorf("lookup role: %w", err)
		}
		if err := qt.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: user.ID, RoleID: role.ID}); err != nil {
			return 0, fmt.Errorf("assign role: %w", err)
		}
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: "data_change", Module: "users", Action: "create", Outcome: "success",
		ActorID: in.ActorID, ActorName: in.ActorName, IP: in.IP, UserAgent: in.UserAgent,
		RequestID: in.RequestID, TargetType: "user", TargetID: fmt.Sprint(user.ID),
		Detail: map[string]any{"username": user.Username, "roles": in.RoleCodes},
	}); err != nil {
		return 0, fmt.Errorf("audit create user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit create user: %w", err)
	}
	return user.ID, nil
}

// SetStatusTx changes a user's status, revokes all sessions and writes the
// audit row atomically.
func SetStatusTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, status string, actorID int64, actorName, ip, ua, requestID string) error {
	if status != "active" && status != "disabled" {
		return fmt.Errorf("%w: invalid status", ErrInvalidInput)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin status change: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	user, err := qt.GetUserByID(ctx, userID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lookup user: %w", err)
	}
	if status == "disabled" {
		before, err := qt.ListRoleCodesForUser(ctx, userID)
		if err != nil {
			return fmt.Errorf("check roles before disable: %w", err)
		}
		if err := guardLastAdmin(ctx, qt, user, before, nil); err != nil {
			return err
		}
	}
	if err := qt.UpdateUserStatus(ctx, store.UpdateUserStatusParams{
		Status: status, UpdatedAt: time.Now().Unix(), ID: userID,
	}); err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	if status == "disabled" {
		if err := qt.DeleteSessionsForUser(ctx, userID); err != nil {
			return fmt.Errorf("revoke sessions: %w", err)
		}
	}
	action := "enable"
	if status == "disabled" {
		action = "disable"
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: "data_change", Module: "users", Action: action, Outcome: "success",
		ActorID: actorID, ActorName: actorName, IP: ip, UserAgent: ua, RequestID: requestID,
		TargetType: "user", TargetID: fmt.Sprint(userID),
		Detail: map[string]any{"previous_status": user.Status, "new_status": status},
	}); err != nil {
		return fmt.Errorf("audit status change: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit status change: %w", err)
	}
	return nil
}

// ResetPasswordTx changes another user's password, forces a change on next
// login, kicks all sessions and audits the operation in one transaction.
func ResetPasswordTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, password string, actorID int64, actorName, ip, ua, requestID string) error {
	if err := security.ValidatePasswordStrength(password); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	user, err := q.GetUserByID(ctx, userID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lookup user: %w", err)
	}
	hash, err := security.HashPassword(password)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reset password: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	if err := qt.UpdateUserPassword(ctx, store.UpdateUserPasswordParams{
		PasswordHash: hash, MustChangePassword: 1, UpdatedAt: time.Now().Unix(), ID: userID,
	}); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if err := qt.DeleteSessionsForUser(ctx, userID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: "data_change", Module: "users", Action: "reset_password", Outcome: "success",
		ActorID: actorID, ActorName: actorName, IP: ip, UserAgent: ua, RequestID: requestID,
		TargetType: "user", TargetID: fmt.Sprint(userID),
		Detail: map[string]any{"username": user.Username},
	}); err != nil {
		return fmt.Errorf("audit reset password: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reset password: %w", err)
	}
	return nil
}

// UpdateRolesTx replaces a user's role assignments atomically with an audit row.
func UpdateRolesTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, codes []string, actorID int64, actorName, ip, ua, requestID string) error {
	codes = security.NormaliseRoleCodes(codes)
	roles := make([]store.Role, 0, len(codes))
	for _, code := range codes {
		role, err := q.GetRoleByCode(ctx, code)
		if err != nil {
			if dberr.IsNotFound(err) {
				return fmt.Errorf("%w: %s", ErrUnknownRole, code)
			}
			return fmt.Errorf("lookup role: %w", err)
		}
		roles = append(roles, role)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update roles: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	user, err := qt.GetUserByID(ctx, userID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lookup user: %w", err)
	}
	before, err := qt.ListRoleCodesForUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("check roles before update: %w", err)
	}
	if err := guardLastAdmin(ctx, qt, user, before, codes); err != nil {
		return err
	}
	if err := qt.DeleteUserRoles(ctx, userID); err != nil {
		return fmt.Errorf("clear roles: %w", err)
	}
	for _, role := range roles {
		if err := qt.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: userID, RoleID: role.ID}); err != nil {
			return fmt.Errorf("assign role: %w", err)
		}
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: "data_change", Module: "roles", Action: "update", Outcome: "success",
		ActorID: actorID, ActorName: actorName, IP: ip, UserAgent: ua, RequestID: requestID,
		TargetType: "user", TargetID: fmt.Sprint(userID),
		Detail: map[string]any{"username": user.Username, "roles": codes},
	}); err != nil {
		return fmt.Errorf("audit update roles: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update roles: %w", err)
	}
	return nil
}

// ChangePasswordTx verifies the current password, updates the hash, clears
// must_change_password, revokes old sessions, issues a new one and audits it —
// all in one transaction. The returned token/csrf are used to set the cookie
// only after the commit succeeds.
func ChangePasswordTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, current, next, ip, ua string, ttl time.Duration, secure bool) (string, string, error) {
	user, err := q.GetUserByID(ctx, userID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return "", "", ErrUserNotFound
		}
		return "", "", fmt.Errorf("lookup user: %w", err)
	}
	if !security.VerifyPassword(user.PasswordHash, current) {
		return "", "", ErrInvalidPassword
	}
	if current == next {
		return "", "", fmt.Errorf("%w: new password must differ from current password", ErrInvalidInput)
	}
	if err := security.ValidatePasswordStrength(next); err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	hash, err := security.HashPassword(next)
	if err != nil {
		return "", "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", fmt.Errorf("begin change password: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	if err := qt.UpdateUserPassword(ctx, store.UpdateUserPasswordParams{
		PasswordHash: hash, MustChangePassword: 0, UpdatedAt: time.Now().Unix(), ID: userID,
	}); err != nil {
		return "", "", fmt.Errorf("update password: %w", err)
	}
	if err := qt.DeleteSessionsForUser(ctx, userID); err != nil {
		return "", "", fmt.Errorf("revoke sessions: %w", err)
	}
	sm := session.New(qt, ttl, secure)
	token, csrf, err := sm.Create(ctx, userID, ip, ua)
	if err != nil {
		return "", "", err
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: "authentication", Module: "auth", Action: "update", Outcome: "success",
		ActorID: userID, ActorName: user.Username, IP: ip, UserAgent: ua,
		TargetType: "user", TargetID: fmt.Sprint(userID),
	}); err != nil {
		return "", "", fmt.Errorf("audit change password: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", fmt.Errorf("commit change password: %w", err)
	}
	return token, csrf, nil
}
