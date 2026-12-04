-- +goose Up
-- SQLite 的 NOCASE 只折叠 ASCII 大小写，无法与 Go 的 Unicode 忽略大小写
-- 规则完全一致。单独存一列由 Go 计算的 name_key，并让唯一索引用它。
ALTER TABLE roles ADD COLUMN name_key TEXT NOT NULL DEFAULT '';
UPDATE roles SET name_key = lower(name);
CREATE UNIQUE INDEX idx_roles_name_key_unique ON roles (name_key);

-- +goose Down
DROP INDEX IF EXISTS idx_roles_name_key_unique;
ALTER TABLE roles DROP COLUMN name_key;
