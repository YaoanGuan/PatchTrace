#!/usr/bin/env bash
# smoke-expect-contract.sh 验证 explore 的 expect 判决契约端到端可用。
#
# 场景：新建一个空实验室取得共享沙箱 → 在沙箱写入唯一标记文件 → 声明一个
# verdict intent → 真实模型必须给出 command + expect（可省略 verdict）→
# Runner 执行命令并从实际输出派生 support/refute。
#
# 验收：
#   1. 存在 type=verdict 且指向某个 intent 的 support 边；
#   2. verdict 内容包含 expect_met=true；
#   3. 存在 observation 事实；
#   4. （信息项）rule_hit confirmed=true 由规则库反馈写出。
#
# 依赖：运行中的 AIxVuln 服务、Docker、python3、curl。
# 退出码：0 通过；2 等待超时；3 项目被 reason 提前收口；4 验收不满足。
#
# 环境变量：
#   BASE_URL        默认 http://127.0.0.1:9999
#   ADMIN_USER      默认 admin
#   ADMIN_PASSWORD  默认 admin
#   DATA_DIR        默认 ./data（定位 graph.db；与服务的 DATA_DIR 一致）
#   MARKER          默认 SMOKE_EXPECT_OK
#   TIMEOUT_SECONDS 默认 900
#   KEEP_SANDBOX=1  保留本次创建的沙箱容器
#   KEEP_LAB=1      保留本次创建的实验室
set -euo pipefail

BASE_URL=${BASE_URL:-http://127.0.0.1:9999}
ADMIN_USER=${ADMIN_USER:-admin}
ADMIN_PASSWORD=${ADMIN_PASSWORD:-admin}
DATA_DIR=${DATA_DIR:-./data}
MARKER=${MARKER:-SMOKE_EXPECT_OK}
TIMEOUT_SECONDS=${TIMEOUT_SECONDS:-900}

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
WORK=$(mktemp -d)
LAB_NAME="smoke-expect-$(date +%Y%m%d-%H%M%S)-$$"
LAB_ID=""
SANDBOX_ID=""
TOKEN=""

say() { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*"; }
die() { printf 'FAIL: %s\n' "$*" >&2; exit "${2:-1}"; }

cleanup() {
	local rc=$?
	set +e
	if [[ -n "$TOKEN" && -n "$LAB_ID" && "${KEEP_LAB:-0}" != "1" ]]; then
		# 停止仍在图调度的项目，避免脚本失败后继续消耗模型调用。
		curl -s -o /dev/null -X PUT "$BASE_URL/api/graph/projects/$LAB_ID/status" \
			-H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
			-d '{"status":"stopped"}'
	fi
	if [[ -n "$TOKEN" && -n "$LAB_NAME" ]]; then
		curl -s -o /dev/null "$BASE_URL/projects/$LAB_NAME/cancel" -H "Authorization: Bearer $TOKEN"
		if [[ "${KEEP_LAB:-0}" != "1" ]]; then
			curl -s -o /dev/null "$BASE_URL/projects/$LAB_NAME/del" -H "Authorization: Bearer $TOKEN"
		fi
	fi
	if [[ -n "$SANDBOX_ID" && "${KEEP_SANDBOX:-0}" != "1" ]]; then
		docker rm -f "$SANDBOX_ID" >/dev/null 2>&1
	fi
	rm -rf "$WORK"
	exit "$rc"
}
trap cleanup EXIT

command -v curl >/dev/null || die "curl is required"
command -v python3 >/dev/null || die "python3 is required"
command -v docker >/dev/null || die "docker is required"
[[ -f "$DATA_DIR/graph.db" ]] || die "graph db not found at $DATA_DIR/graph.db (set DATA_DIR)"

say "登录 $BASE_URL"
TOKEN=$(curl -sS -X POST "$BASE_URL/login" -H 'Content-Type: application/json' \
	-d "{\"username\":\"$ADMIN_USER\",\"password\":\"$ADMIN_PASSWORD\"}" |
	python3 -c 'import sys,json; print(json.load(sys.stdin).get("token",""))')
[[ -n "$TOKEN" ]] || die "login failed"

say "创建空实验室 $LAB_NAME"
curl -sS -X POST "$BASE_URL/projects/create?projectName=$LAB_NAME" \
	-H "Authorization: Bearer $TOKEN" \
	-F 'source_type=empty' \
	-F 'taskContent=图调度 expect 契约冒烟测试：等待图调度任务，不要自行开展其它探索。' >/dev/null

LAB_ID=$(curl -sS "$BASE_URL/projects" -H "Authorization: Bearer $TOKEN" | python3 -c '
import sys,json
name=sys.argv[1]
for p in json.load(sys.stdin).get("result") or []:
    if p.get("labName")==name:
        print(p.get("projectID")); break
' "$LAB_NAME")
[[ -n "$LAB_ID" ]] || die "lab id not found for $LAB_NAME"
say "lab id = $LAB_ID"

BEFORE_SANDBOXES=$(docker ps --format '{{.ID}} {{.Image}}' | awk '$2=="aisandbox"{print $1}' | sort)
say "启动实验室（创建共享沙箱）"
curl -sS "$BASE_URL/projects/$LAB_NAME/start" -H "Authorization: Bearer $TOKEN" >/dev/null

deadline=$((SECONDS + 180))
while ((SECONDS < deadline)); do
	NEW=$(docker ps --format '{{.ID}} {{.Image}}' | awk '$2=="aisandbox"{print $1}' | sort | comm -13 <(printf '%s\n' "$BEFORE_SANDBOXES") - | head -n1)
	if [[ -n "$NEW" ]]; then
		SANDBOX_ID=$NEW
		break
	fi
	sleep 1
done
[[ -n "$SANDBOX_ID" ]] || die "sandbox did not appear within 180s"
say "sandbox = $SANDBOX_ID"

say "停止实验室大脑（保留沙箱）"
curl -sS "$BASE_URL/projects/$LAB_NAME/cancel" -H "Authorization: Bearer $TOKEN" >/dev/null

say "写入证据文件 /tmp/smoke_ev.txt"
docker exec "$SANDBOX_ID" sh -c "printf '%s\n' '$MARKER' > /tmp/smoke_ev.txt"
GOT=$(docker exec "$SANDBOX_ID" cat /tmp/smoke_ev.txt | tr -d '\r\n')
[[ "$GOT" == "$MARKER" ]] || die "evidence staging failed: got '$GOT'"

say "创建图项目并声明 verdict intent"
curl -sS -X POST "$BASE_URL/api/graph/projects" \
	-H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
	-d "{\"id\":\"$LAB_ID\",\"title\":\"expect 契约冒烟\",\"origin\":\"沙箱内文件 /tmp/smoke_ev.txt\",\"goal\":\"确认 /tmp/smoke_ev.txt 的内容为 $MARKER\",\"bootstrap_enabled\":false}" >/dev/null
curl -sS -X POST "$BASE_URL/api/graph/projects/$LAB_ID/hints" \
	-H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
	-d "{\"creator\":\"operator\",\"content\":\"证据文件位于沙箱内 /tmp/smoke_ev.txt（工作目录 /tmp）。用只读命令读取；给出 command 与 expect（stdout_contains 用 $MARKER）即可，verdict 字段可省略。\"}" >/dev/null
curl -sS -X POST "$BASE_URL/api/graph/projects/$LAB_ID/intents" \
	-H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
	-d "{\"type\":\"explore\",\"description\":\"读取 /tmp/smoke_ev.txt：操作员已把文件写入沙箱，内容为唯一标记 $MARKER；任务是执行单行只读命令 cat /tmp/smoke_ev.txt 复核实际输出，并按契约给出 command 与 expect（expect 的 stdout_contains 使用 $MARKER）以产出 verdict。\",\"from\":[\"origin\"],\"creator\":\"operator\"}" >/dev/null

say "等待判决（最多 ${TIMEOUT_SECONDS}s）"
python3 "$SCRIPT_DIR/smoke_expect_watch.py" "$DATA_DIR/graph.db" "$LAB_ID" "$BASE_URL" "$TOKEN" "$MARKER" "$TIMEOUT_SECONDS"
