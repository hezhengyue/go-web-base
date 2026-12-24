package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/platform/audit"
	"github.com/your-org/go-web-base/internal/platform/dberr"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/platform/session"
	"github.com/your-org/go-web-base/internal/store"
)

// Sentinel errors map cleanly onto 4xx responses.
var (
	ErrDuplicateUsername = errors.New("用户名已存在")
	ErrDuplicateEmail    = errors.New("邮箱已被其他账号使用")
	ErrUnknownRole       = errors.New("所选角色不存在")
	ErrInvalidPassword   = errors.New("当前密码不正确")
	ErrPasswordMismatch  = errors.New("两次输入的新密码不一致")
	ErrInvalidInput      = errors.New("输入不合法")
	ErrUserNotFound      = errors.New("用户不存在")
	// ErrLastAdmin protects the system from losing all active administrators.
	ErrLastAdmin = errors.New("不能停用或降级最后一个启用的超级管理员")

	// RBAC 管理相关的错误。
	ErrSystemRole        = errors.New("内置超级管理员角色受保护：不能改名、改权限或删除")
	ErrRoleInUse         = errors.New("该角色仍被账号使用，请先解除分配再删除")
	ErrDuplicateRoleName = errors.New("角色名称已存在，请换一个")
	ErrRoleNameImmutable = errors.New("角色名称创建后不可修改；如需换名，请删除后重建")
	ErrRoleNotFound      = errors.New("角色不存在")

	// 越权相关。规则只有两条：不能操作超级管理员账号，不能授出自己没有的权限。
	ErrForbidden = errors.New("权限不足：不能操作超级管理员账号")
	// ErrGrantScope 表示试图授予/分配超出自己权限范围的角色。
	ErrGrantScope = errors.New("不能授予超出自己权限范围的角色或权限点")
	// ErrSystemRoleAssignment 表示非超级管理员试图分配内置 admin 角色。
	ErrSystemRoleAssignment = errors.New("只有超级管理员可以分配超级管理员角色")

	// ErrDeleteAdmin 表示试图删除内置超级管理员账号。删除是不可逆的，
	// 账号被删掉后连审计里的 actor 也只剩名字快照，所以直接禁止，改用停用。
	ErrDeleteAdmin = errors.New("内置超级管理员账号不可删除；如需收回权限，请改用「停用」")
)

// Actor 描述执行操作的账号：身份、来源信息，以及当前的角色与权限。
// 一个账号只对应一个角色，权限来自该角色。
type Actor struct {
	ID          int64
	Name        string
	IP          string
	UserAgent   string
	RequestID   string
	Role        string
	Permissions []string
}

// IsAdmin 报告操作者是否持有内置超级管理员角色。
func (a Actor) IsAdmin() bool { return a.Role == rbac.SystemAdminCode }

// Can 报告操作者是否拥有某个权限点（管理包含查看）。
func (a Actor) Can(p string) bool { return a.IsAdmin() || rbac.Allows(a.Permissions, p) }

// guardLastAdmin refuses to disable or demote the final active admin.
// It runs inside the caller's transaction so concurrent operators cannot both
// slip past the check.
func guardLastAdmin(ctx context.Context, qt *store.Queries, user store.User, roleBefore, roleAfter string) error {
	if user.Status != "active" || roleBefore != rbac.SystemAdminCode {
		return nil
	}
	if roleAfter == rbac.SystemAdminCode {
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

// requireUserWrite 是所有用户管理写操作的统一入口校验：超级管理员天然通过，
// 其余账号必须持有 users:write。
//
// 路由层已经用 Require(users:write) 挡过一次，这里再挡一次：以后新增的
// Handler、后台任务或脚本直接调用服务层时，也不会因为忘了挂中间件而越权。
func requireUserWrite(actor Actor) error {
	if actor.IsAdmin() || rbac.Allows(actor.Permissions, rbac.PermUsersWrite) {
		return nil
	}
	return ErrForbidden
}

// roleAndPermissions 返回目标账号的角色代码与生效权限。
func roleAndPermissions(ctx context.Context, qt *store.Queries, userID int64) (string, []string, error) {
	codes, err := qt.ListRoleCodesForUser(ctx, userID)
	if err != nil {
		return "", nil, fmt.Errorf("lookup target role: %w", err)
	}
	role := ""
	if len(codes) > 0 {
		role = codes[0]
	}
	stored, err := qt.ListPermissionsForUser(ctx, userID)
	if err != nil {
		return "", nil, fmt.Errorf("lookup target permissions: %w", err)
	}
	return role, rbac.EffectivePermissions(role, stored), nil
}

// guardTarget 阻止操作者动"超级管理员账号"以及权限高于自己的账号。
//
// 规则很朴素：目标是超级管理员时，操作者也必须是超级管理员；否则目标角色
// 的权限必须是操作者权限的子集 —— 重置密码、停用、改资料、改角色共用它。
func guardTarget(ctx context.Context, qt *store.Queries, actor Actor, userID int64) (string, error) {
	role, perms, err := roleAndPermissions(ctx, qt, userID)
	if err != nil {
		return "", err
	}
	if role == rbac.SystemAdminCode && !actor.IsAdmin() {
		return "", ErrForbidden
	}
	if !actor.IsAdmin() && !rbac.Covers(actor.Permissions, perms) {
		return "", ErrForbidden
	}
	return role, nil
}

// assignableRole 校验某个角色能否由 actor 分配。角色以主键 ID 定位，
// 因为 role.Code 只是内部自动生成的稳定键，界面上并不出现。
func assignableRole(ctx context.Context, qt *store.Queries, actor Actor, roleID int64) (store.Role, error) {
	role, err := qt.GetRoleByID(ctx, roleID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return store.Role{}, ErrUnknownRole
		}
		return store.Role{}, fmt.Errorf("lookup role: %w", err)
	}
	if role.Code == rbac.SystemAdminCode {
		if !actor.IsAdmin() {
			return store.Role{}, ErrSystemRoleAssignment
		}
		return role, nil
	}
	if !actor.IsAdmin() {
		rows, err := qt.ListRolePermissions(ctx, role.ID)
		if err != nil {
			return store.Role{}, fmt.Errorf("lookup role permissions: %w", err)
		}
		perms := make([]string, 0, len(rows))
		for _, row := range rows {
			perms = append(perms, row.Permission)
		}
		if !rbac.Covers(actor.Permissions, perms) {
			return store.Role{}, fmt.Errorf("%w：角色 %s", ErrGrantScope, role.Name)
		}
	}
	return role, nil
}

// CreateUserInput carries the data needed by the atomic create-user operation.
type CreateUserInput struct {
	Username    string
	DisplayName string
	// Email 是收件地址，可为空；非空时全局唯一。批量导入要求必填，因为
	// 初始密码只通过邮件下发。
	Email    string
	Password string
	// RoleID 是建号时同时分配的角色主键，0 表示暂不分配。
	RoleID int64
	// SkipFirstLoginChange 为 true 表示这个账号拿到的是长期密码，不强制
	// 首次改密；默认 false（强制改密），与模板原有行为一致。
	SkipFirstLoginChange bool
	Actor                Actor
}

// CreateUserTx writes users + user_roles + audit_logs in one transaction.
// 建号时可以同时指定一个角色，但该角色必须能被操作者分配（见 assignableRole）。
func CreateUserTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger, in CreateUserInput) (int64, error) {
	if err := requireUserWrite(in.Actor); err != nil {
		return 0, err
	}
	if err := security.ValidatePasswordForUser(in.Password, in.Username); err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := security.ValidateUsername(in.Username); err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := security.ValidateDisplayName(in.DisplayName); err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := security.ValidateEmail(in.Email); err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	in.Username = security.NormaliseUsername(in.Username)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Email = security.NormaliseEmail(in.Email)
	if _, err := q.GetUserByUsername(ctx, in.Username); err == nil {
		return 0, ErrDuplicateUsername
	} else if !dberr.IsNotFound(err) {
		return 0, fmt.Errorf("check username: %w", err)
	}
	if in.Email != "" {
		if _, err := q.GetUserByEmail(ctx, in.Email); err == nil {
			return 0, ErrDuplicateEmail
		} else if !dberr.IsNotFound(err) {
			return 0, fmt.Errorf("check email: %w", err)
		}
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
	// 角色校验放在事务里，避免校验与写入之间角色权限被改。
	var role store.Role
	if in.RoleID != 0 {
		role, err = assignableRole(ctx, qt, in.Actor, in.RoleID)
		if err != nil {
			return 0, err
		}
	}
	now := time.Now().Unix()
	// 管理员建号默认给临时密码：首次登录必须改密。取消勾选「首次登录必须
	// 修改密码」时，才把初始密码当长期密码使用。
	mustChange := int64(1)
	if in.SkipFirstLoginChange {
		mustChange = 0
	}
	user, err := qt.CreateUser(ctx, store.CreateUserParams{
		Username: in.Username, DisplayName: in.DisplayName, Email: in.Email,
		// 应对「管理员设置的是临时密码」：默认首次登录必须改密，和初始化
		// 管理员、管理员重置密码保持同一套规则；设置页可关掉这个强制。
		PasswordHash: hash, Status: "active", MustChangePassword: mustChange,
		CreatedAt: now, UpdatedAt: now, PasswordChangedAt: now,
	})
	if err != nil {
		if dberr.IsUnique(err) {
			// users 上有两个唯一约束：用户名和（非空的）邮箱。邮箱唯一索引
			// 的名字直接写在错误里，用它区分是哪一条冲突。
			if strings.Contains(err.Error(), "idx_users_email_unique") {
				return 0, ErrDuplicateEmail
			}
			return 0, ErrDuplicateUsername
		}
		return 0, fmt.Errorf("insert user: %w", err)
	}
	if role.Code != "" {
		if err := qt.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: user.ID, RoleID: role.ID}); err != nil {
			return 0, fmt.Errorf("assign role: %w", err)
		}
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "users", Action: "create", Outcome: audit.OutcomeSuccess,
		ActorID: in.Actor.ID, ActorName: in.Actor.Name, IP: in.Actor.IP,
		UserAgent: in.Actor.UserAgent, RequestID: in.Actor.RequestID,
		TargetType: "user", TargetID: fmt.Sprint(user.ID), TargetName: user.Username,
		Detail: map[string]any{"username": user.Username, "role_name": role.Name},
	}); err != nil {
		return 0, fmt.Errorf("audit create user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit create user: %w", err)
	}
	return user.ID, nil
}

// UpdateProfileTx 修改用户资料（显示名与邮箱），事务内写审计。
func UpdateProfileTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, displayName, email string, actor Actor) error {
	if err := requireUserWrite(actor); err != nil {
		return err
	}
	if err := security.ValidateDisplayName(displayName); err != nil {
		return fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := security.ValidateEmail(email); err != nil {
		return fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	displayName = strings.TrimSpace(displayName)
	email = security.NormaliseEmail(email)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update profile: %w", err)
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
	if _, err := guardTarget(ctx, qt, actor, userID); err != nil {
		return err
	}
	if email != "" {
		if other, err := qt.GetUserByEmail(ctx, email); err == nil && other.ID != userID {
			return ErrDuplicateEmail
		} else if err != nil && !dberr.IsNotFound(err) {
			return fmt.Errorf("check email: %w", err)
		}
	}
	if err := qt.UpdateUserProfile(ctx, store.UpdateUserProfileParams{
		DisplayName: displayName, Email: email, UpdatedAt: time.Now().Unix(), ID: userID,
	}); err != nil {
		if dberr.IsUnique(err) {
			return ErrDuplicateEmail
		}
		return fmt.Errorf("update profile: %w", err)
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "users", Action: "update", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP,
		UserAgent: actor.UserAgent, RequestID: actor.RequestID,
		TargetType: "user", TargetID: fmt.Sprint(userID), TargetName: user.Username,
		Detail: map[string]any{"username": user.Username, "display_name": displayName, "email": email},
	}); err != nil {
		return fmt.Errorf("audit update profile: %w", err)
	}
	return tx.Commit()
}

// SetStatusTx changes a user's status, revokes all sessions and writes the
// audit row atomically.
func SetStatusTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, status string, actor Actor) error {
	if err := requireUserWrite(actor); err != nil {
		return err
	}
	if status != "active" && status != "disabled" {
		return fmt.Errorf("%w：状态值不合法", ErrInvalidInput)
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
	role, err := guardTarget(ctx, qt, actor, userID)
	if err != nil {
		return err
	}
	if status == "disabled" {
		if err := guardLastAdmin(ctx, qt, user, role, ""); err != nil {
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
		EventType: audit.EventDataChange, Module: "users", Action: action, Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP,
		UserAgent: actor.UserAgent, RequestID: actor.RequestID,
		TargetType: "user", TargetID: fmt.Sprint(userID), TargetName: user.Username,
		Detail: map[string]any{"previous_status": user.Status, "new_status": status},
	}); err != nil {
		return fmt.Errorf("audit status change: %w", err)
	}
	return tx.Commit()
}

// DeleteUserTx 硬删除一个账号。users 上的 sessions / user_roles 都是
// ON DELETE CASCADE，所以会话和角色绑定会一起消失；audit_logs 没有外键，
// 只存 actor_name / target_name 快照，删号不会影响历史审计。
// 内置超级管理员账号、当前登录账号一律不允许删除。
func DeleteUserTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, actor Actor) error {
	if err := requireUserWrite(actor); err != nil {
		return err
	}
	if userID == actor.ID {
		return fmt.Errorf("%w：不能删除当前登录的账号", ErrInvalidInput)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete user: %w", err)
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
	// 普通管理员不能动超级管理员账号；超级管理员也不能删内置 admin。
	role, err := guardTarget(ctx, qt, actor, userID)
	if err != nil {
		return err
	}
	if role == rbac.SystemAdminCode {
		return ErrDeleteAdmin
	}
	roleName, err := roleNameByCode(ctx, qt, role)
	if err != nil {
		return err
	}
	affected, err := qt.DeleteUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "users", Action: "delete", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP,
		UserAgent: actor.UserAgent, RequestID: actor.RequestID,
		TargetType: "user", TargetID: fmt.Sprint(userID), TargetName: user.Username,
		Detail: map[string]any{"role_name": roleName, "previous_status": user.Status},
	}); err != nil {
		return fmt.Errorf("audit delete user: %w", err)
	}
	return tx.Commit()
}

// UnlockUserTx 清除账号的失败计数与锁定时间，并写安全审计。
// 重置密码本身也会清锁（UpdateUserPassword 同步清零），这个入口用于
// 「只解锁、不改密码」的场景。
func UnlockUserTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, actor Actor) error {
	if err := requireUserWrite(actor); err != nil {
		return err
	}
	user, err := q.GetUserByID(ctx, userID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lookup user: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin unlock: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	if _, err := guardTarget(ctx, qt, actor, userID); err != nil {
		return err
	}
	if err := qt.ClearLoginFailures(ctx, store.ClearLoginFailuresParams{
		UpdatedAt: time.Now().Unix(), ID: userID,
	}); err != nil {
		return fmt.Errorf("unlock user: %w", err)
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventSecurity, Module: "users", Action: "unlock", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP, UserAgent: actor.UserAgent,
		TargetType: "user", TargetID: strconv.FormatInt(userID, 10), TargetName: user.Username,
		Detail: map[string]any{"username": user.Username},
	}); err != nil {
		return fmt.Errorf("audit unlock: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit unlock: %w", err)
	}
	return nil
}

// ResetPasswordTx changes another user's password, optionally forcing a change
// on next login, kicks all sessions and audits the operation in one transaction.
//
// forceChange 由调用方决定：勾选“下次登录要求修改密码”时传 true（新密码是
// 临时密码），不勾选则直接把新密码当长期密码使用。
func ResetPasswordTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, password string, forceChange bool, actor Actor) error {
	return resetPasswordTx(ctx, db, q, log, userID, password, forceChange, actor, true)
}

// ResetPasswordUncheckedTx is the CLI-only escape hatch. It hashes the fixed
// factory password without applying the user-facing composition policy. It
// must never be called from an HTTP handler.
func ResetPasswordUncheckedTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, password string, forceChange bool, actor Actor) error {
	return resetPasswordTx(ctx, db, q, log, userID, password, forceChange, actor, false)
}

func resetPasswordTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, password string, forceChange bool, actor Actor, validate bool) error {
	if err := requireUserWrite(actor); err != nil {
		return err
	}
	user, err := q.GetUserByID(ctx, userID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrUserNotFound
		}
		return fmt.Errorf("lookup user: %w", err)
	}
	var hash string
	if validate {
		if err := security.ValidatePasswordForUser(password, user.Username); err != nil {
			return fmt.Errorf("%w：%v", ErrInvalidInput, err)
		}
		hash, err = security.HashPassword(password)
	} else {
		hash, err = security.HashPasswordRaw(password)
	}
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reset password: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	if _, err := guardTarget(ctx, qt, actor, userID); err != nil {
		return err
	}
	mustChange := int64(0)
	if forceChange {
		mustChange = 1
	}
	if err := qt.UpdateUserPassword(ctx, store.UpdateUserPasswordParams{
		PasswordHash: hash, PasswordChangedAt: time.Now().Unix(),
		MustChangePassword: mustChange, UpdatedAt: time.Now().Unix(), ID: userID,
	}); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if err := qt.DeleteSessionsForUser(ctx, userID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "users", Action: "reset_password", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP,
		UserAgent: actor.UserAgent, RequestID: actor.RequestID,
		TargetType: "user", TargetID: fmt.Sprint(userID), TargetName: user.Username,
		Detail: map[string]any{"username": user.Username, "must_change_password": forceChange},
	}); err != nil {
		return fmt.Errorf("audit reset password: %w", err)
	}
	return tx.Commit()
}

// SetRoleTx 设置用户的唯一角色。roleID 传 0 表示取消角色。
//
// 规则：只有超级管理员能碰超级管理员账号；普通管理员不能修改自己的角色；
// 只能分配"现有且每一项都不超过自己有效权限"的普通角色；超级管理员角色
// 只有超级管理员能分配；不能降级最后一个启用的管理员。
func SetRoleTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, roleID int64, actor Actor) error {
	if err := requireUserWrite(actor); err != nil {
		return err
	}
	// 普通用户不能修改自己的角色：否则拿到 users:write 的人可以给自己换一个
	// 权限更高的角色（哪怕该角色不是 admin）。
	if userID == actor.ID && !actor.IsAdmin() {
		return ErrForbidden
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin set role: %w", err)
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
	before, err := guardTarget(ctx, qt, actor, userID)
	if err != nil {
		return err
	}
	var role store.Role
	if roleID != 0 {
		role, err = assignableRole(ctx, qt, actor, roleID)
		if err != nil {
			return err
		}
	}
	if err := guardLastAdmin(ctx, qt, user, before, role.Code); err != nil {
		return err
	}
	if role.Code == "" {
		if err := qt.DeleteUserRoles(ctx, userID); err != nil {
			return fmt.Errorf("clear roles: %w", err)
		}
	} else if err := qt.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: userID, RoleID: role.ID}); err != nil {
		return fmt.Errorf("assign role: %w", err)
	}
	beforeName, err := roleNameByCode(ctx, qt, before)
	if err != nil {
		return err
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "users", Action: "assign_role", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP,
		UserAgent: actor.UserAgent, RequestID: actor.RequestID,
		TargetType: "user", TargetID: fmt.Sprint(userID), TargetName: user.Username,
		Detail: map[string]any{
			"username":      user.Username,
			"previous_role": beforeName,
			"new_role":      role.Name,
		},
	}); err != nil {
		return fmt.Errorf("audit set role: %w", err)
	}
	return tx.Commit()
}

// roleNameByCode 把内部角色代码翻成角色名称，供审计明细展示；代码为空时返回空串。
func roleNameByCode(ctx context.Context, qt *store.Queries, code string) (string, error) {
	if code == "" {
		return "", nil
	}
	role, err := qt.GetRoleByCode(ctx, code)
	if err != nil {
		if dberr.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("lookup role name: %w", err)
	}
	return role.Name, nil
}

// ChangePasswordTx verifies the current password, updates the hash, clears
// must_change_password, revokes old sessions, issues a new one and audits it —
// all in one transaction. The returned token/csrf are used to set the cookie
// only after the commit succeeds.
//
// 校验用事务外的旧哈希，更新时再带 `password_hash = 旧哈希` 条件：如果期间
// 管理员重置了密码，受影响行数为 0，本次改密失败而不是覆盖管理员的新密码。
func ChangePasswordTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	userID int64, current, next, ip, ua string, sm *session.Manager) (string, string, error) {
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
		return "", "", fmt.Errorf("%w：新密码不能与当前密码相同", ErrInvalidInput)
	}
	if err := security.ValidatePasswordForUser(next, user.Username); err != nil {
		return "", "", fmt.Errorf("%w：%v", ErrInvalidInput, err)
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
	affected, err := qt.UpdateUserPasswordIfCurrent(ctx, store.UpdateUserPasswordIfCurrentParams{
		PasswordHash: hash, PasswordChangedAt: time.Now().Unix(), MustChangePassword: 0,
		UpdatedAt: time.Now().Unix(), ID: userID, ExpectedHash: user.PasswordHash,
	})
	if err != nil {
		return "", "", fmt.Errorf("update password: %w", err)
	}
	if affected == 0 {
		// 密码已被并发修改（多为管理员重置）：要求用户重新登录后再改。
		return "", "", ErrInvalidPassword
	}
	if err := qt.DeleteSessionsForUser(ctx, userID); err != nil {
		return "", "", fmt.Errorf("revoke sessions: %w", err)
	}
	// 复用请求里已经配置好动态 TTL / 单账号会话数上限的管理器，只把它绑到
	// 当前事务的 querier 上；否则会退回写死的 12 小时，和 Cookie 对不上。
	smTx := sm.WithQuerier(qt)
	token, csrf, err := smTx.Create(ctx, userID, ip, ua)
	if err != nil {
		return "", "", err
	}
	if err := audit.New(qt, log).Record(ctx, audit.Event{
		EventType: audit.EventAuthentication, Module: "auth", Action: "change_password", Outcome: audit.OutcomeSuccess,
		ActorID: userID, ActorName: user.Username, IP: ip, UserAgent: ua,
		TargetType: "user", TargetID: fmt.Sprint(userID), TargetName: user.Username,
	}); err != nil {
		return "", "", fmt.Errorf("audit change password: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", fmt.Errorf("commit change password: %w", err)
	}
	return token, csrf, nil
}
