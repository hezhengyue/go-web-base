#!/usr/bin/env bash
# 本地开发一键启动：source 项目根目录的 .env，然后运行二进制。
# 程序本身刻意不加载 .env；加载发生在这一层 shell，行为与容器/CI 注入一致。
set -euo pipefail

cd "$(dirname "$0")/.."

if [[ ! -f .env ]]; then
  echo "缺少 .env，正在从 .env.example 创建…" >&2
  cp .env.example .env
  echo "请编辑 .env 设置 ADMIN_INIT_PASSWORD（至少 12 位），然后重新运行。" >&2
  exit 1
fi

# 只导出 .env 里已有的键值对；跳过注释和空行。
set -a
# shellcheck disable=SC1091
source .env
set +a

if ! command -v go >/dev/null 2>&1; then
  export PATH="/c/Program Files/Go/bin:$PATH"
fi

if [[ ! -x bin/server ]] && [[ ! -f bin/server.exe ]]; then
  echo "未找到 bin/server，先构建…" >&2
  mkdir -p bin
  CGO_ENABLED=0 go build -o bin/server ./cmd/server
fi

BIN="bin/server"
[[ -f bin/server.exe ]] && BIN="bin/server.exe"

echo "启动 $BIN  (ADDR=${ADDR:-127.0.0.1:8080}, DB_PATH=${DB_PATH:-./data/goweb.db})"
exec "$BIN"
