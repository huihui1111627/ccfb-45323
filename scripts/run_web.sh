#!/usr/bin/env bash
# 启动网页（默认使用 data/demo 精选演示仓库；不存在则自动生成）。
set -euo pipefail
cd "$(dirname "$0")/.."

ADDR="${ADDR:-:8080}"
if [ ! -f data/demo/repo.json ]; then
  echo "演示仓库不存在，先用固定种子生成 ..."
  go run ./cmd/genrepo --out data/demo
fi

# 若已跑过完整自测，把自测报告挂到网页“自测报告”页。
SELFTEST_DIR=""
[ -f data/selftest/verification-report.json ] && SELFTEST_DIR="--selftest-dir data/selftest"

echo "网页地址: http://localhost${ADDR}"
# shellcheck disable=SC2086
exec go run ./cmd/solver serve \
  --repo data/demo/repo.json \
  --repos-dir data/demo \
  --examples data/demo/examples.json \
  $SELFTEST_DIR \
  --addr "$ADDR"
