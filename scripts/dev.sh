#!/usr/bin/env bash
# 本地开发一键启动：准备 bin/.env → 按需编译 → 运行。
#
# 程序只读取「可执行文件所在目录」的 .env（即 bin/.env），所以这里不去
# source 项目根目录的文件；进程环境变量优先，需要临时覆盖直接 export 即可。
set -euo pipefail

cd "$(dirname "$0")/.."

if [[ ! -f bin/.env && -f .env.example ]]; then
  mkdir -p bin
  cp .env.example bin/.env
  echo "已从 .env.example 生成 bin/.env，按需修改后重新运行。" >&2
fi

if [[ ! -x bin/server ]]; then
  echo "未找到 bin/server，先构建…" >&2
  CGO_ENABLED=0 go build -o bin/server ./cmd/server
fi

echo "启动 bin/server（配置见 bin/.env）" >&2
exec bin/server
