#!/usr/bin/env bash
# eval_recall.sh — LoCoMo-style recall eval on both targets:
#   1. TS reference:  pnpm eval:recall        (tests/eval/recall.ts)
#   2. Go port:       go test ./internal/eval/ -run TestRecall -count=1
# Both gate on accuracy@5 >= 15% (regression threshold) and exit non-zero
# on failure. QA pairs live in tests/eval/recall.ts and
# go/internal/eval/recall_test.go — keep them in sync.
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== TS recall eval =="
pnpm eval:recall

echo "== Go recall eval =="
(cd go && go test ./internal/eval/ -run TestRecall -count=1)

echo "== both targets passed =="
