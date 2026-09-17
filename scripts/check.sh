#!/usr/bin/env bash
# ftps-server 质量检查三档入口，与 CONSTRAINTS.md 一一对应（该文件是唯一事实来源）：
#   fast — 编辑循环（秒级）：gofmt + build + vet
#   task — 任务收尾（≤90s）：fast + 全量测试 + 覆盖率底线
#   full — 评审/CI：task + staticcheck + gitleaks + govulncheck
set -uo pipefail
cd "$(dirname "$0")/.."

stage="${1:-fast}"
TOOLBIN="$(go env GOPATH)/bin"
COV="${TMPDIR:-/tmp}/ftps-server-cover.out"

fail() { echo "check[$stage] 失败: $1" >&2; exit 1; }

run_fast() {
	[ -z "$(gofmt -l .)" ] || fail "存在未格式化文件，运行 gofmt -w 修复"
	go build ./... || fail "编译或类型错误"
	go vet ./... || fail "go vet 报错"
}

check_coverage_floor() {
	# 基线记录在 CONSTRAINTS.md 的 ratchet 标记里，容差 0.5% 吸收无关文件漂移。
	local recorded min total
	recorded=$(sed -n 's/.*<!-- ratchet: coverage=\([0-9.]*\) -->.*/\1/p' CONSTRAINTS.md | head -1)
	[ -n "$recorded" ] || fail "CONSTRAINTS.md 缺少 coverage ratchet 标记"
	min=$(awk -v r="$recorded" 'BEGIN { print r - 0.5 }')
	total=$(go tool cover -func="$COV" | tail -1 | awk '{ gsub(/%/, "", $3); print $3 }')
	echo "项目覆盖率 ${total}%（记录 ${recorded}%，底线 ${min}%）"
	awk -v t="$total" -v m="$min" 'BEGIN { exit !(t >= m) }' || fail "覆盖率跌破底线"
}

run_task() {
	run_fast
	go test -coverprofile="$COV" ./... || fail "测试失败"
	check_coverage_floor
}

run_full() {
	run_task
	"$TOOLBIN/staticcheck" ./... || fail "staticcheck 报错"
	"$TOOLBIN/gitleaks" detect --redact --no-banner || fail "gitleaks 发现疑似秘密"
	"$TOOLBIN/govulncheck" ./... || fail "govulncheck 发现被调用的已知漏洞"
}

case "$stage" in
	fast) run_fast ;;
	task) run_task ;;
	full) run_full ;;
	*) echo "用法: $0 fast|task|full" >&2; exit 2 ;;
esac
echo "check[$stage] 通过"
