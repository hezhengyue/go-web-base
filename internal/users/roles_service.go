package users

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/dberr"
	"github.com/hezhengyue/go-web-base/platform/rbac"
)

// RoleInput 是创建/修改角色所需的数据。
//
// 角色名称是用户可见的唯一标识：创建时自定义，创建后不可修改，也不能与
// 现有角色重名。内部的 role.Code 由系统自动生成，只给审计和内置角色判断用，
// 界面上从不出现。
type RoleInput struct {
	Name        string
	Description string
	Permissions []string
	Actor       Actor
}

// CreateRoleTx 在一个事务里写入角色、权限授权和审计记录。
//
// 调用者必须持有 roles:write；非超级管理员只能授出自己已拥有的权限点，
// 由 ensureRoleGrantScope 逐项校验，避免通过新建角色提权。
func CreateRoleTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger, in RoleInput) (int64, error) {
	if !in.Actor.Can(rbac.PermRolesWrite) {
		return 0, ErrForbidden
	}
	name := strings.TrimSpace(in.Name)
	desc := strings.TrimSpace(in.Description)
	if err := rbac.ValidateRoleName(name); err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := rbac.ValidateRoleDescription(desc); err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	perms, err := rbac.ValidatePermissions(in.Permissions)
	if err != nil {
		return 0, fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := ensureRoleGrantScope(in.Actor, perms); err != nil {
		return 0, err
	}
	// 名称唯一：先给一个可读的错误，再由数据库唯一索引兜底并发。
	if err := ensureRoleNameFree(ctx, q, name, 0); err != nil {
		return 0, err
	}
	code, err := newRoleCode()
	if err != nil {
		return 0, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin create role: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	id, err := qt.CreateRole(ctx, store.CreateRoleParams{
		Code: code, Name: name, NameKey: rbac.RoleNameKey(name), Description: desc,
	})
	if err != nil {
		if dberr.IsUnique(err) {
			return 0, ErrDuplicateRoleName
		}
		return 0, fmt.Errorf("insert role: %w", err)
	}
	if err := grantPermissions(ctx, qt, id, perms); err != nil {
		return 0, err
	}
	if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "roles", Action: "create", Outcome: audit.OutcomeSuccess,
		ActorID: in.Actor.ID, ActorName: in.Actor.Name, IP: in.Actor.IP,
		UserAgent: in.Actor.UserAgent, RequestID: in.Actor.RequestID,
		TargetType: "role", TargetID: fmt.Sprint(id), TargetName: name,
		Detail: map[string]any{"role_name": name, "permissions": perms},
	}); err != nil {
		return 0, fmt.Errorf("audit create role: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit create role: %w", err)
	}
	return id, nil
}

// UpdateRoleTx 修改角色的说明与权限集合。角色名称创建后不可修改，避免历史
// 审计、日志与账号认知失去指向；要换名字只能删除后重建（仍有账号使用时禁止
// 删除，需先解除分配）。内置 admin 角色不允许修改。
func UpdateRoleTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	roleID int64, in RoleInput) error {
	if !in.Actor.Can(rbac.PermRolesWrite) {
		return ErrForbidden
	}
	name := strings.TrimSpace(in.Name)
	desc := strings.TrimSpace(in.Description)
	if err := rbac.ValidateRoleName(name); err != nil {
		return fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	if err := rbac.ValidateRoleDescription(desc); err != nil {
		return fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}
	perms, err := rbac.ValidatePermissions(in.Permissions)
	if err != nil {
		return fmt.Errorf("%w：%v", ErrInvalidInput, err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update role: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	role, err := qt.GetRoleByID(ctx, roleID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrRoleNotFound
		}
		return fmt.Errorf("lookup role: %w", err)
	}
	if rbac.IsSystemRole(role.Code) {
		return ErrSystemRole
	}
	if !in.Actor.IsAdmin() && role.Code == in.Actor.Role {
		return ErrForbidden
	}
	if name != role.Name {
		return ErrRoleNameImmutable
	}
	before, err := rolePermissions(ctx, qt, roleID)
	if err != nil {
		return err
	}
	if err := ensureRoleGrantScope(in.Actor, before); err != nil {
		return err
	}
	if err := ensureRoleGrantScope(in.Actor, perms); err != nil {
		return err
	}
	if err := qt.UpdateRole(ctx, store.UpdateRoleParams{
		Name: role.Name, NameKey: rbac.RoleNameKey(role.Name), Description: desc, ID: roleID,
	}); err != nil {
		return fmt.Errorf("update role: %w", err)
	}
	if err := qt.DeleteRolePermissions(ctx, roleID); err != nil {
		return fmt.Errorf("clear role permissions: %w", err)
	}
	if err := grantPermissions(ctx, qt, roleID, perms); err != nil {
		return err
	}
	if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "roles", Action: "update", Outcome: audit.OutcomeSuccess,
		ActorID: in.Actor.ID, ActorName: in.Actor.Name, IP: in.Actor.IP,
		UserAgent: in.Actor.UserAgent, RequestID: in.Actor.RequestID,
		TargetType: "role", TargetID: fmt.Sprint(roleID), TargetName: role.Name,
		Detail: map[string]any{
			"role_name":   role.Name,
			"permissions": perms, "previous_permissions": before,
		},
	}); err != nil {
		return fmt.Errorf("audit update role: %w", err)
	}
	return tx.Commit()
}

// DeleteRoleTx 删除角色。仍在被账号使用的角色不允许删除，必须先解除分配。
func DeleteRoleTx(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	roleID int64, actor Actor) error {
	if !actor.Can(rbac.PermRolesWrite) {
		return ErrForbidden
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete role: %w", err)
	}
	defer tx.Rollback()
	qt := q.WithTx(tx)
	role, err := qt.GetRoleByID(ctx, roleID)
	if err != nil {
		if dberr.IsNotFound(err) {
			return ErrRoleNotFound
		}
		return fmt.Errorf("lookup role: %w", err)
	}
	if rbac.IsSystemRole(role.Code) {
		return ErrSystemRole
	}
	if !actor.IsAdmin() && role.Code == actor.Role {
		return ErrForbidden
	}
	current, err := rolePermissions(ctx, qt, roleID)
	if err != nil {
		return err
	}
	if err := ensureRoleGrantScope(actor, current); err != nil {
		return err
	}
	inUse, err := qt.CountRoleUsers(ctx, roleID)
	if err != nil {
		return fmt.Errorf("count role users: %w", err)
	}
	if inUse > 0 {
		return fmt.Errorf("%w（当前 %d 个账号）", ErrRoleInUse, inUse)
	}
	if err := qt.DeleteRolePermissions(ctx, roleID); err != nil {
		return fmt.Errorf("delete role permissions: %w", err)
	}
	if err := qt.DeleteRole(ctx, roleID); err != nil {
		return fmt.Errorf("delete role: %w", err)
	}
	if err := audit.NewTx(tx, log).Record(ctx, audit.Event{
		EventType: audit.EventDataChange, Module: "roles", Action: "delete", Outcome: audit.OutcomeSuccess,
		ActorID: actor.ID, ActorName: actor.Name, IP: actor.IP,
		UserAgent: actor.UserAgent, RequestID: actor.RequestID,
		TargetType: "role", TargetID: fmt.Sprint(roleID), TargetName: role.Name,
		Detail: map[string]any{"role_name": role.Name},
	}); err != nil {
		return fmt.Errorf("audit delete role: %w", err)
	}
	return tx.Commit()
}

// ensureRoleGrantScope 保证非超级管理员只能授出自己已经拥有的权限点。
func ensureRoleGrantScope(actor Actor, perms []string) error {
	if actor.IsAdmin() || rbac.Covers(actor.Permissions, perms) {
		return nil
	}
	return ErrGrantScope
}

func grantPermissions(ctx context.Context, qt *store.Queries, roleID int64, codes []string) error {
	for _, code := range codes {
		if err := qt.InsertRolePermission(ctx, store.InsertRolePermissionParams{
			RoleID: roleID, Permission: code,
		}); err != nil {
			return fmt.Errorf("grant permission %s: %w", code, err)
		}
	}
	return nil
}

func rolePermissions(ctx context.Context, qt *store.Queries, roleID int64) ([]string, error) {
	rows, err := qt.ListRolePermissions(ctx, roleID)
	if err != nil {
		return nil, fmt.Errorf("list role permissions: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Permission)
	}
	return rbac.SortedByCatalog(out), nil
}

// newRoleCode 生成内部角色代码（如 role_3f9a1c0b7d）。它只是数据库与代码
// 里的稳定键，不再对用户展示，因此无需可读性，随机即可。
func newRoleCode() (string, error) {
	buf := make([]byte, 5)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate role code: %w", err)
	}
	return "role_" + hex.EncodeToString(buf), nil
}

// ensureRoleNameFree 校验角色名称未被占用（忽略大小写与首尾空白）。
// excludeID 用于将来可能的"改名"场景，目前创建时传 0。
func ensureRoleNameFree(ctx context.Context, q *store.Queries, name string, excludeID int64) error {
	roles, err := q.ListRoles(ctx)
	if err != nil {
		return fmt.Errorf("list roles: %w", err)
	}
	for _, r := range roles {
		if r.ID == excludeID {
			continue
		}
		if rbac.RoleNameKey(r.Name) == rbac.RoleNameKey(name) {
			return ErrDuplicateRoleName
		}
	}
	return nil
}
