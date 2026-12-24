package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/your-org/go-web-base/internal/platform/dberr"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
)

// ErrBatchSuperAdmin 表示批量选择中包含内置超级管理员账号。
// 超级管理员只能通过单条操作处理，且仍受服务层原有保护规则约束。
var ErrBatchSuperAdmin = errors.New("所选账号包含超级管理员，不能批量操作")

// BatchUsers 对多个账号执行统一的启用、停用或删除。
// 先完整校验所有目标（存在、不是超级管理员、操作者有权管理），再执行变更，
// 尽量避免执行到一半才发现某个目标不允许操作。
func BatchUsers(ctx context.Context, db *sql.DB, q *store.Queries, log *slog.Logger,
	ids []int64, action string, actor Actor) (int, error) {
	if err := requireUserWrite(actor); err != nil {
		return 0, err
	}
	action = strings.TrimSpace(action)
	if action != "enable" && action != "disable" && action != "delete" {
		return 0, fmt.Errorf("%w：批量动作不合法", ErrInvalidInput)
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("%w：请先选择账号", ErrInvalidInput)
	}
	seen := make(map[int64]bool, len(ids))
	targets := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		targets = append(targets, id)
	}
	if len(targets) == 0 {
		return 0, fmt.Errorf("%w：请先选择账号", ErrInvalidInput)
	}
	if len(targets) > 500 {
		return 0, fmt.Errorf("%w：单次最多操作 500 个账号", ErrInvalidInput)
	}

	preflight := q
	for _, id := range targets {
		if _, err := preflight.GetUserByID(ctx, id); err != nil {
			if dberr.IsNotFound(err) {
				return 0, ErrUserNotFound
			}
			return 0, fmt.Errorf("lookup batch target: %w", err)
		}
		role, _, err := roleAndPermissions(ctx, preflight, id)
		if err != nil {
			return 0, err
		}
		if role == rbac.SystemAdminCode {
			return 0, ErrBatchSuperAdmin
		}
		if _, err := guardTarget(ctx, preflight, actor, id); err != nil {
			return 0, err
		}
		if action == "delete" && id == actor.ID {
			return 0, fmt.Errorf("%w：不能删除当前登录的账号", ErrInvalidInput)
		}
	}

	done := 0
	for _, id := range targets {
		var err error
		switch action {
		case "enable":
			err = SetStatusTx(ctx, db, q, log, id, "active", actor)
		case "disable":
			err = SetStatusTx(ctx, db, q, log, id, "disabled", actor)
		case "delete":
			err = DeleteUserTx(ctx, db, q, log, id, actor)
		}
		if err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}
