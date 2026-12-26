# Base 版本、升级与自动更新说明

## 1. 发布模型

- Git 仓库：每个产品独立维护（Base 与各业务项目分别使用独立仓库，互不合并）。
- Go Module：Base 模块路径为 `github.com/hezhengyue/go-web-base`；业务项目独立 Go Module。
- 公共代码：只在 Base 维护一份；业务项目不复制 Base 公共实现。
- Base 发布：通过 Git Tag/Release 发布正式语义化版本（`vMAJOR.MINOR.PATCH`）。
- 业务项目通过 `go.mod` 引用正式版本：

```go
require github.com/hezhengyue/go-web-base vX.Y.Z
```

`vX.Y.Z` 必须是 Base 已实际发布的 Git Tag；当前可引用版本为 `v0.2.0`。

## 2. Base 发布前检查

1. 确认 `go.mod` 模块路径为 `github.com/hezhengyue/go-web-base`。
2. 运行 `make check-release`、`gofmt`、`go vet ./...`、`go test ./...`、`go build ./...`、`make check-generated`。
3. 运行 `make test-external`（独立外部模块消费测试）。
4. 更新 `CHANGELOG.md`，在 GitHub 创建 Tag/Release；安全修复在 Release 说明与 GitHub Security Advisory 标注。
5. 不在 Base 仓库中合并任何业务项目代码。
6. 发布后使用独立临时模块实际拉取正式版本（不使用 `replace`）完成外部消费验收：`make verify-external-release VERSION=v0.2.0`（或运行 `bash scripts/verify-external-version.sh v0.2.0`，GitHub Actions 的 `external-consumer` 工作流也可手动填写版本触发）。

> 当前状态：`v0.2.0` 为当前发布版本，已通过独立临时模块正式版本消费验证（`make verify-external-release VERSION=v0.2.0`，不使用 `replace`）和 GitHub Actions `external-consumer` 手动触发运行（基于发布提交 `9ef5a2d`，结论 `success`）；`v0.1.1`（历史验证通过）与 `v0.1.0` Tag 保持原样。后续修复使用新的提交和版本发布，不要移动已推送的 Tag。若默认 Go 代理网络不可达，可按 `docs/integration.md` 第 1 节说明设置 `GOPROXY` / `GOSUMDB` 后执行同一命令。

## 3. 业务项目升级流程

Base 发新版本后，业务项目按以下顺序升级：

1. Dependabot（或人工）检查 `go.mod` 中 `github.com/hezhengyue/go-web-base` 新版本并创建 PR。
2. CI 自动运行：编译、单元测试、公共功能回归测试、权限检查、业务迁移测试、依赖漏洞扫描。
3. 检查通过后合并 PR，重新编译、独立打包、独立部署。
4. **只发布新 Base 版本不会改变正在运行业务项目的二进制**；必须升级依赖、重新构建并部署才真正获得修复。

### Dependabot 配置（每个业务仓库）

```yaml
# .github/dependabot.yml
version: 2
updates:
  - package-ecosystem: gomod
    directory: /
    schedule:
      interval: daily
```

Base 仓库当前为 Public，业务仓库的 Dependabot 与 CI 通常无需额外私有凭据即可读取 `github.com/hezhengyue/go-web-base`。如果以后改回私有仓库，再配置 `GOPRIVATE=github.com/hezhengyue/*`，并在 GitHub Actions 中使用可读私有仓库的 `GITHUB_TOKEN`（或只读 deploy key）；Dependabot 若无法读取私有 Go 依赖，可退化为人工升级 + 定时任务/脚本检查：

```bash
go list -m -u github.com/hezhengyue/go-web-base
```

这是标准 Go Module + Git Tag + Dependabot + CI 方案，不引入自研更新管理系统。

### 业务 CI 最低检查

```yaml
steps:
  - run: go build ./...
  - run: go test ./... -count=1
  - run: go vet ./...
  - run: go install golang.org/x/vuln/cmd/govulncheck@latest && govulncheck ./...
```

CI 应使用 `go 1.26.x` 的最新补丁版本（例如通过 `actions/setup-go` 的 `go-version: '1.26.x'` + `check-latest: true`），避免固定到含已知标准库漏洞的旧补丁版本。Base 自身 CI 已按此配置执行 `govulncheck`。

业务项目自身还应覆盖：登录/权限回归、业务迁移从旧版本升级、独立 Windows/Linux 构建、独立打包部署检查。

## 4. 版本兼容策略

- `v0.x`：公共 API 仍在稳定过程中；破坏兼容变更提升次版本并在 `CHANGELOG.md` / Release 写明迁移方法。
- `v1.0.0` 起遵循 SemVer：兼容新增升 patch/minor，破坏性变更加主版本。
- 公共 API 不得导出 Base `internal/*` 类型；内部实现可自由调整。
- 业务数据库迁移与 Base 核心迁移分表跟踪（Base 使用 `goose_db_version`，业务使用 `goose_<module>_db_version`）；业务不得修改或删除 Base 的 `goose_db_version` 记录，迁移归属与旧库接管边界以 [database-migrations.md](database-migrations.md) 为准。v0.2.0 不提供旧数据库接管 API。

## 5. 安全更新

- Base 安全修复优先通过 GitHub Security Advisory / Release 通知；修复版本使用 patch 或明确的高优先级版本。
- 下游项目收到安全升级 PR 时优先合并、优先构建与部署。
- 业务项目不得复制 Base 代码后自行长期维护，避免安全修复遗漏。