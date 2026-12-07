#!/usr/bin/env bash
# Aiporto 智港｜存量「遗留套餐」对齐到现行套餐（幂等，显式执行）
#
# 背景（2026-12-06 工单 quetaiyi999@gmail.com）：
#   运营在后台重建了 plans 表并新增 plus 档（starter/plus/standard/pro，
#   月点数 5000万~10亿点、月费 ¥50/¥150/¥300/¥1000），但**存量订阅仍指向
#   旧套餐行**（例：pro-monthly，price_per_month=0、月点数 500000、日 20000）。
#   后果：
#     1) 升级补差价按「新套餐全价 − 旧套餐剩余价值」算时，旧价 0 → 抵扣恒为 0，
#        4 个套餐全部显示「补差价 = 全价」，用户看起来就是「没计算」；
#     2) 额度仍是旧口径 50 万点，配合未配价格模型的兜底倍率（约 170），
#        一次请求预扣就要 69 万点 → 日闸 2 万点下任何请求都发不出去；
#     3) 「专业版」新旧同名，用户分不清自己买的是哪一档。
#
# 本脚本把仍挂在遗留套餐上的 active 订阅，对齐到指定的现行套餐。
# 目标档位是业务决策（涉及用户权益），因此 --apply 必须显式给 --to <code>，
# 脚本不擅自替运营决定迁到哪一档；dry-run 报告会按「最近一笔实付订单金额」
# 给出建议档位（只升不降、就近映射）。
#
# 明确不做（红线）：
#   * 不回填 subscriptions.period_start：存量订阅保持 NULL 继续按自然月计费，
#     回填会把当月已用点数清零（见 migrations/008_billing_period.sql）。
#   * 不改 orders 的金额 / 状态 / plan_id：历史订单如实保留，不退款、不补收款。
#   * 不删除 / 不改旧 plans 行：orders.plan_id 有外键引用，删了会破坏历史订单。
#   * 不动 Redis 计数器（gw:cr:* / gw:rpm2:* / gw:conc2:*）与已用量。
#   * 不跳过已有降级预约的订阅（pending_plan_id 非空），避免覆盖用户主动选择。
#   * 不写 migrations/：update.sh 每次重跑迁移，业务数据修复只能显式执行。
#
# 用法（在服务器项目根目录执行）：
#   bash scripts/fix-legacy-plans.sh                         # 默认 dry-run：只读预演 + 打印将执行的 SQL
#   bash scripts/fix-legacy-plans.sh --verify                # 只读验收（对齐后 ① 应为空）
#   bash scripts/fix-legacy-plans.sh --to starter --apply     # 单事务把遗留订阅对齐到 starter
#   bash scripts/fix-legacy-plans.sh --to plus --apply        # 或对齐到 plus（按报告的建议档决定）
#
# 建议顺序：先 dry-run 看 ① 清单与「建议档」→ 选定 --to → --apply → --verify。
# 前提：已运行 bash scripts/update.sh（含 007/008/009 迁移），postgres 容器已启动。
# 生效：鉴权缓存前缀 gw:auth:v4:，约 AUTH_CACHE_TTL（默认 60 秒）后自动读到新额度；
#       需要立即生效可让运维清 gw:auth:v4:* 或让用户重新登录。
# 可选环境变量：COMPOSE_FILE / ENV_FILE 覆盖 compose 与 .env 路径。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE_FILE="${COMPOSE_FILE:-${ROOT}/docker-compose.prod.yaml}"
ENV_FILE="${ENV_FILE:-${ROOT}/.env}"

MODE="dry-run"
TARGET=""

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --apply)            MODE="apply" ;;
    --dry-run)          MODE="dry-run" ;;
    --verify)           MODE="verify" ;;
    --to)               shift; TARGET="${1:-}" ;;
    -h|--help)          usage; exit 0 ;;
    *) echo "未知参数：$1（用 --help 查看用法）" >&2; exit 2 ;;
  esac
  shift
done

if [ -n "$TARGET" ] && ! printf '%s' "$TARGET" | grep -qE '^[a-zA-Z0-9_-]+$'; then
  echo "--to 只能是套餐 code（字母/数字/下划线/连字符），收到：$TARGET" >&2
  exit 2
fi
if [ "$MODE" = "apply" ] && [ -z "$TARGET" ]; then
  echo "--apply 必须显式指定 --to <code>（starter / plus / standard / pro）。" >&2
  echo "先执行 bash scripts/fix-legacy-plans.sh 看报告里的「建议档」。" >&2
  exit 2
fi

# dry-run 也要打印一份可直接核对的合法 SQL；用 starter 作展示值，不写库。
SHOWN_TARGET="${TARGET:-starter}"

TMP_REPORT="$(mktemp)"
TMP_SQL="$(mktemp)"
TMP_VERIFY="$(mktemp)"
trap 'rm -f "$TMP_REPORT" "$TMP_SQL" "$TMP_VERIFY"' EXIT

emit_report_sql() {
  cat <<'SQL'
\echo '===== 存量遗留套餐对齐 · 只读预演 ====='
\echo '--- ① 遗留套餐行（price_per_month<=0 或月点数<100万；只报告，不删除）---'
SELECT id, code, name, price_per_month, monthly_token_limit, daily_token_limit
FROM plans
WHERE price_per_month <= 0 OR monthly_token_limit < 1000000
ORDER BY code;

\echo '--- ② 仍挂在遗留套餐上的 active 订阅（--apply 会对齐；有降级预约的跳过）---'
\echo '    suggested_code 按最近一笔已支付订单金额就近映射，供运营选择 --to 参考。'
WITH legacy AS (
    SELECT id FROM plans WHERE price_per_month <= 0 OR monthly_token_limit < 1000000
), last_paid AS (
    SELECT DISTINCT ON (o.tenant_id) o.tenant_id, o.amount::float8 AS amount
    FROM orders o
    WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
    ORDER BY o.tenant_id, COALESCE(o.paid_at, o.created_at) DESC, o.created_at DESC
)
SELECT s.tenant_id,
       COALESCE((SELECT u.email FROM users u JOIN tenants t ON t.owner_user_id = u.id
                 WHERE t.id = s.tenant_id LIMIT 1), '-') AS email,
       p.code AS legacy_code, p.name AS legacy_name,
       p.price_per_month AS legacy_price, p.monthly_token_limit AS legacy_monthly,
       lp.amount AS last_paid_amount,
       CASE WHEN lp.amount IS NULL THEN 'unknown'
            WHEN lp.amount <= 50  THEN 'starter'
            WHEN lp.amount <= 150 THEN 'plus'
            WHEN lp.amount <= 300 THEN 'standard'
            ELSE 'pro' END AS suggested_code,
       CASE WHEN s.pending_plan_id IS NULL THEN 'will_migrate' ELSE 'SKIP_downgrade_scheduled' END AS action
FROM subscriptions s
JOIN plans p ON p.id = s.plan_id
LEFT JOIN last_paid lp ON lp.tenant_id = s.tenant_id
WHERE s.status = 'active' AND p.id IN (SELECT id FROM legacy)
ORDER BY action, s.tenant_id;

\echo '--- ③ 现行套餐（--to 只能选这里列出的 code）---'
SELECT code, name, price_per_month, monthly_token_limit, daily_token_limit
FROM plans WHERE price_per_month > 0 AND monthly_token_limit >= 1000000
ORDER BY price_per_month;
SQL
}

emit_write_sql() {
  cat <<SQL
-- 单事务：把仍挂在遗留套餐上的 active 订阅对齐到 ${SHOWN_TARGET}。
-- 不碰 period_start / orders / Redis；已有降级预约的订阅不动。
BEGIN;
UPDATE subscriptions s
   SET plan_id = (SELECT id FROM plans WHERE code = '${SHOWN_TARGET}' AND price_per_month > 0 LIMIT 1),
       updated_at = now()
 WHERE s.status = 'active'
   AND s.pending_plan_id IS NULL
   AND s.plan_id IN (SELECT id FROM plans WHERE price_per_month <= 0 OR monthly_token_limit < 1000000)
   AND EXISTS (SELECT 1 FROM plans p WHERE p.code = '${SHOWN_TARGET}' AND p.price_per_month > 0)
   AND (SELECT COUNT(*) FROM plans p2 WHERE p2.code = '${SHOWN_TARGET}' AND p2.price_per_month > 0) = 1;
COMMIT;
SQL
}

emit_verify_sql() {
  cat <<'SQL'
\echo '===== 存量遗留套餐对齐 · 验收（① 应为空）====='
\echo '--- ① 仍挂在遗留套餐上的 active 订阅（应为空）---'
SELECT s.tenant_id, p.code, p.name, p.price_per_month, p.monthly_token_limit,
       s.pending_plan_id
FROM subscriptions s
JOIN plans p ON p.id = s.plan_id
WHERE s.status = 'active'
  AND (p.price_per_month <= 0 OR p.monthly_token_limit < 1000000)
ORDER BY s.tenant_id;

\echo '--- ② 对齐后各 active 订阅的现行档位分布（核对用）---'
SELECT p.code, p.name, p.price_per_month, p.monthly_token_limit, COUNT(*) AS subs
FROM subscriptions s JOIN plans p ON p.id = s.plan_id
WHERE s.status = 'active'
GROUP BY p.code, p.name, p.price_per_month, p.monthly_token_limit
ORDER BY p.price_per_month;
SQL
}

emit_report_sql > "$TMP_REPORT"
emit_write_sql > "$TMP_SQL"
emit_verify_sql > "$TMP_VERIFY"

# 不 source .env：SMTP_FROM 等值含 < > 空格时会触发 shell 语法错误。
env_get() {
  local key="$1" default="$2" val
  val="$(grep -m1 "^${key}=" "$ENV_FILE" 2>/dev/null || true)"
  val="${val#*=}"; val="${val#\"}"; val="${val%\"}"
  val="${val#\'}"; val="${val%\'}"
  val="$(printf '%s' "$val" | tr -d '\r')"
  printf '%s' "${val:-$default}"
}

wait_pg() {
  for i in $(seq 1 30); do
    if docker compose -f "$COMPOSE_FILE" exec -T postgres \
        pg_isready -U "$PG_USER" -d "$PG_DB" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

psql_run() {
  docker compose -f "$COMPOSE_FILE" exec -T postgres \
    psql -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DB" -f - < "$1"
}

echo "==================== 存量遗留套餐对齐 ===================="
echo "模式: $MODE"
echo "目标套餐: ${TARGET:-<未指定，dry-run 展示值 ${SHOWN_TARGET}>}"
echo

if [ "$MODE" = "dry-run" ]; then
  if [ -f "$ENV_FILE" ]; then
    PG_USER="$(env_get POSTGRES_USER aiporto)"
    PG_DB="$(env_get POSTGRES_DB aiporto)"
    if wait_pg; then
      echo "---- 只读预演报告 ----"
      psql_run "$TMP_REPORT"
    else
      echo "[fix] postgres 30 秒内不可达，跳过只读报告；仍打印将执行的 SQL 供人工核对。"
    fi
  else
    echo "[fix] 找不到 ${ENV_FILE}，跳过只读报告（本机预览）；仍打印将执行的 SQL。"
  fi
  echo "---- 将执行的写入 SQL（本次未执行，未做任何修改）----"
  cat "$TMP_SQL"
  echo "---- SQL 结束 ----"
  echo
  echo "确认报告 ② 的清单与建议档后执行：bash scripts/fix-legacy-plans.sh --to <code> --apply"
  echo "只想看现状：                    bash scripts/fix-legacy-plans.sh --verify"
  exit 0
fi

if [ ! -f "$ENV_FILE" ]; then
  echo "找不到 ${ENV_FILE}，请在服务器项目根目录执行" >&2; exit 1
fi
PG_USER="$(env_get POSTGRES_USER aiporto)"
PG_DB="$(env_get POSTGRES_DB aiporto)"

echo "[fix] 等待 postgres 就绪..."
if ! wait_pg; then
  echo "[fix] postgres 30 秒内未就绪，终止（未做任何修改）" >&2; exit 1
fi

if [ "$MODE" = "verify" ]; then
  psql_run "$TMP_VERIFY"
  exit 0
fi

echo "[fix] 写入（单事务）..."
if ! psql_run "$TMP_SQL"; then
  echo "[fix] 写入失败，事务已整体回滚，数据库未变更" >&2
  exit 1
fi

echo "[fix] 写入完成，开始验收自检..."
psql_run "$TMP_VERIFY"

echo
echo "[fix] 完成。新额度约 AUTH_CACHE_TTL（默认 60 秒）后生效；需立即生效请清 gw:auth:v4:*。"
echo "[fix] 提醒：不改 orders、不退款、不回填 period_start、不动 Redis 用量计数器。"
echo "[fix] 迁移后请到「套餐与价格」按真实模型名补齐倍率并跑 apply-pricing.sh --verify ①，"
echo "[fix] 否则未配价格的路由仍会走兜底倍率（约 170），额度再大也会立刻 429。"
