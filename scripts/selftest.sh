#!/usr/bin/env bash
# 端到端自测：Go 单元测试 -> 固定种子生成数万包仓库与数千请求 ->
# 求解器双跑确定性 + 控制变体 -> 独立 Python 检查器逐条核对 + 小仓库穷举。
set -euo pipefail
cd "$(dirname "$0")/.."

OUT="${OUT:-data/selftest}"
SEED="${SEED:-20261202}"
PACKAGES="${PACKAGES:-20000}"
REQUESTS="${REQUESTS:-2800}"
SCENARIOS="${SCENARIOS:-150}"
SMALL="${SMALL:-60}"

echo "==> [1/4] Go 单元测试（含 150 个随机小仓库 vs 穷举 oracle）"
go test -count=1 ./...

echo "==> [2/4] 构建"
go build -o bin/solver ./cmd/solver
go build -o bin/selftest ./cmd/selftest
go build -o bin/genrepo ./cmd/genrepo

echo "==> [3/4] 生成仓库/请求并求解（packages=${PACKAGES} requests=${REQUESTS} scenarios=${SCENARIOS}）"
./bin/selftest \
  --seed "$SEED" --packages "$PACKAGES" --requests "$REQUESTS" \
  --scenarios "$SCENARIOS" --small "$SMALL" --out "$OUT"

echo "==> [4/4] 独立检查程序核对（tools/verify.py）"
python3 -I tools/verify.py --dir "$OUT"

echo
echo "✅ 全部自测与独立核对通过。报告：$OUT/verification-report.md"
