#!/usr/bin/env bash
# Aiporto 智港｜存量「重复购买 / 多把 Key」幂等修复（升级合并上线后一次性执行）
#
# 背景：升级合并上线前，用户再次购买套餐会全额收款并新发一把 API Key + 控制台令牌，
#   结果同一个租户手里有多把 Key、订阅仍指向旧档，看起来像「又开了一份」而不是升级。
#   新逻辑（migrations/007_upgrade_merge.sql 起）已改成：沿用原 Key、按剩余点数补差价、
#   只抬高上限。本脚本负责把「历史存量」对齐到同一口径。
#
# 做什么（全部幂等，可重复执行）：
#   1. 以「该租户所有 status=paid 订单里月费最高、其次月点数最高的套餐」作为目标档；
#      只升不降地把 active 订阅对齐过去（运营有意降级过的用户请人工排除后再跑）。
#   2. 默认把该租户所有 active Key 的 rpm_limit / concurrency_limit / daily_token_limit
#      同步成目标档的值 —— 硬闸读的是 api_keys 快照，改 plans 不会自动回写存量 Key。
#      这会覆盖后台「设置额度」里对单把 Key 的手工调额；加 --keep-key-limits 可跳过。
#   3. --revoke-extra-keys 时，额外把「非最早的 active Key」置为 revoked（真正合并到
#      最早那把原 Key）；默认不停用任何 Key，避免打断正在使用第二把 Key 的应用。
#
# 明确不做（红线）：
#   * 不改 orders：不退款、不补收款、不把历史全额订单伪装成 upgrade 补差价单；
#     migrations/007 给存量订单的默认 order_kind='purchase' 保持原样，订单详情页如实显示。
#   * 不轮换 / 不重发 API Key 明文，不动 pending_credentials、console_tokens。
#   * 不动 Redis 计数器（gw:cr:* / gw:rpm:* / gw:conc:*）与鉴权缓存，不改已用量。
#   * 不回填 subscriptions.period_start：存量订阅保持 NULL，继续按自然月计费
#     （见 migrations/008_billing_period.sql；回填会把当月已用点数清零）。
#   * 不写 migrations/：update.sh 每次重跑迁移，业务数据修复只能显式执行。
#
# 用法（在服务器项目根目录执行）：
#   bash scripts/fix-upgrade-merge.sh                       # 默认 dry-run：只读预演 + 打印将执行的 SQL
#   bash scripts/fix-upgrade-merge.sh --verify              # 只读验收自检（修复后应为空）
#   bash scripts/fix-upgrade-merge.sh --apply               # 单事务写入 + 验收（默认不停用 Key）
#   bash scripts/fix-upgrade-merge.sh --apply --revoke-extra-keys
#   bash scripts/fix-upgrade-merge.sh --apply --keep-key-limits
#
# 建议顺序：先 dry-run 看清单 → --apply → --verify；确需合并成一把 Key 再加 --revoke-extra-keys。
# 注意：--revoke-extra-keys 会让被停用的 Key 立刻 401，请先确认用户没有在用这些 Key。
#
# 前提：已运行 bash scripts/update.sh（含 007_upgrade_merge.sql），且 postgres 容器已启动。
# 可选环境变量：COMPOSE_FILE / ENV_FILE 覆盖 compose 与 .env 路径。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE_FILE="${COMPOSE_FILE:-${ROOT}/docker-compose.prod.yaml}"
ENV_FILE="${ENV_FILE:-${ROOT}/.env}"

MODE="dry-run"
REVOKE_EXTRA="0"
KEEP_KEY_LIMITS="0"

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --apply)              MODE="apply" ;;
    --dry-run)            MODE="dry-run" ;;
    --verify)             MODE="verify" ;;
    --revoke-extra-keys)  REVOKE_EXTRA="1" ;;
    --keep-key-limits)    KEEP_KEY_LIMITS="1" ;;
    -h|--help)            usage; exit 0 ;;
    *) echo "未知参数：$1（用 --help 查看用法）" >&2; exit 2 ;;
  esac
  shift
done

# 不 source .env：SMTP_FROM 等值含 < > 空格时会触发 shell 语法错误。
env_get() {
  local key="$1" default="$2" val
  val="$(grep -m1 "^${key}=" "$ENV_FILE" 2>/dev/null || true)"
  val="${val#*=}"; val="${val#\"}"; val="${val%\"}"
  val="${val#\'}"; val="${val%\'}"
  val="$(printf '%s' "$val" | tr -d '\r')"
  printf '%s' "${val:-$default}"
}

# ---- 只读预演报告：让运维先看清「会动哪些租户」再决定 --apply ----
emit_report_sql() {
  cat <<'SQL'
\echo '===== 存量升级合并 · 预演报告（只读，不做任何修改）====='
\echo '--- ① 订阅档位低于「已付最高档」的租户（--apply 会对齐）---'
WITH target AS (
    SELECT DISTINCT ON (o.tenant_id)
           o.tenant_id, p.id AS plan_id, p.code, p.name, p.price_per_month,
           p.monthly_token_limit, p.daily_token_limit, p.rpm_limit, p.concurrency_limit
    FROM orders o
    JOIN plans p ON p.id = o.plan_id
    WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
    ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC
)
SELECT t.tenant_id,
       COALESCE(u.email, '-') AS email,
       COALESCE(cur.code, '-') AS current_plan,
       COALESCE(cur.price_per_month, 0) AS current_price,
       t.code AS target_plan, t.price_per_month AS target_price,
       (SELECT count(*) FROM orders o2 WHERE o2.tenant_id = t.tenant_id AND o2.status = 'paid') AS paid_orders,
       (SELECT count(*) FROM api_keys k WHERE k.tenant_id = t.tenant_id AND k.status = 'active') AS active_keys
FROM target t
JOIN tenants tn ON tn.id = t.tenant_id
LEFT JOIN users u ON u.id = tn.owner_user_id
LEFT JOIN subscriptions s ON s.tenant_id = t.tenant_id AND s.status = 'active'
LEFT JOIN plans cur ON cur.id = s.plan_id
WHERE cur.price_per_month IS NULL
   OR t.price_per_month > cur.price_per_month
   OR (t.price_per_month = cur.price_per_month AND t.monthly_token_limit > cur.monthly_token_limit)
ORDER BY t.tenant_id;

\echo '--- ② 同租户多把 active Key（默认只同步三列；--revoke-extra-keys 才会停用多余 Key）---'
SELECT k.tenant_id, count(*) AS active_keys, min(k.created_at) AS oldest_key_at,
       string_agg(k.key_prefix, ', ' ORDER BY k.created_at) AS key_prefixes
FROM api_keys k
WHERE k.status = 'active'
GROUP BY k.tenant_id
HAVING count(*) > 1
ORDER BY active_keys DESC, k.tenant_id;

\echo '--- ③ active Key 三列与目标档不一致（默认会同步；--keep-key-limits 跳过）---'
WITH target AS (
    SELECT DISTINCT ON (o.tenant_id)
           o.tenant_id, p.rpm_limit, p.concurrency_limit, p.daily_token_limit
    FROM orders o
    JOIN plans p ON p.id = o.plan_id
    WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
    ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC
)
SELECT k.tenant_id, k.id AS key_id, k.key_prefix,
       k.rpm_limit, k.concurrency_limit, k.daily_token_limit,
       t.rpm_limit AS target_rpm, t.concurrency_limit AS target_conc, t.daily_token_limit AS target_daily
FROM api_keys k
JOIN target t ON t.tenant_id = k.tenant_id
WHERE k.status = 'active'
  AND (k.rpm_limit IS DISTINCT FROM t.rpm_limit
       OR k.concurrency_limit IS DISTINCT FROM t.concurrency_limit
       OR k.daily_token_limit IS DISTINCT FROM t.daily_token_limit)
ORDER BY k.tenant_id, k.created_at;

\echo '--- ④ 历史订单类型分布（存量应保持 purchase；新升级单才会是 upgrade）---'
SELECT order_kind, count(*) AS orders FROM orders GROUP BY order_kind ORDER BY order_kind;
SQL
}

# ---- 写入事务：BEGIN → 前置断言 → 目标档 → 订阅对齐 → Key 三列 → 可选归并 → COMMIT ----
emit_write_sql() {
  cat <<'SQL'
-- 由 scripts/fix-upgrade-merge.sh 生成；单次事务，任一步失败整体回滚。
BEGIN;

-- 前置断言：007 迁移未跑时拒绝写入，避免半套数据。
DO $chk$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'orders' AND column_name = 'order_kind'
  ) THEN
    RAISE EXCEPTION 'orders.order_kind 不存在，请先运行 bash scripts/update.sh 执行 migrations/007_upgrade_merge.sql';
  END IF;
END $chk$;

-- 目标档：该租户所有 paid 订单里「月费最高、其次月点数最高」的套餐。
-- refunded / cancelled / pending 都不算已付，不参与抬档。
CREATE TEMP TABLE fix_upgrade_target ON COMMIT DROP AS
SELECT DISTINCT ON (o.tenant_id)
       o.tenant_id,
       p.id AS plan_id, p.code AS plan_code, p.name AS plan_name,
       p.price_per_month, p.monthly_token_limit,
       p.daily_token_limit, p.rpm_limit, p.concurrency_limit
FROM orders o
JOIN plans p ON p.id = o.plan_id
WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC;

-- ① 只升不降地对齐订阅。plan_id 为 NULL 或当前档更低时才动。
UPDATE subscriptions s
SET plan_id = t.plan_id, updated_at = now()
FROM fix_upgrade_target t
WHERE s.tenant_id = t.tenant_id
  AND s.status = 'active'
  AND s.plan_id IS DISTINCT FROM t.plan_id
  AND (
    t.price_per_month > COALESCE((SELECT price_per_month FROM plans WHERE id = s.plan_id), 0)
    OR (t.price_per_month = COALESCE((SELECT price_per_month FROM plans WHERE id = s.plan_id), 0)
        AND t.monthly_token_limit > COALESCE((SELECT monthly_token_limit FROM plans WHERE id = s.plan_id), 0))
  );
SQL

  if [ "$KEEP_KEY_LIMITS" != "1" ]; then
    cat <<'SQL'

-- ② 硬闸读的是 api_keys 快照，改 plans 不会自动回写存量 Key。
--    月点数是租户级、鉴权时实时 JOIN subscriptions → plans，不需要写进 api_keys。
--    注意：这一步会覆盖后台「设置额度」里对单把 Key 的手工调额。
UPDATE api_keys k
SET rpm_limit = t.rpm_limit,
    concurrency_limit = t.concurrency_limit,
    daily_token_limit = t.daily_token_limit
FROM fix_upgrade_target t
WHERE k.tenant_id = t.tenant_id
  AND k.status = 'active'
  AND (k.rpm_limit IS DISTINCT FROM t.rpm_limit
       OR k.concurrency_limit IS DISTINCT FROM t.concurrency_limit
       OR k.daily_token_limit IS DISTINCT FROM t.daily_token_limit);
SQL
  fi

  if [ "$REVOKE_EXTRA" = "1" ]; then
    cat <<'SQL'

-- ③ 只保留最早的一把 active Key，后续重复购买发出的 Key 置为 revoked。
--    幂等：已 revoked 的不再进入候选，重复执行不会二次变更。
--    被停用的 Key 会立刻 401，仅在显式 --revoke-extra-keys 时执行。
CREATE TEMP TABLE fix_upgrade_primary ON COMMIT DROP AS
SELECT DISTINCT ON (tenant_id) tenant_id, id AS key_id
FROM api_keys
WHERE status = 'active' AND tenant_id IN (SELECT tenant_id FROM fix_upgrade_target)
ORDER BY tenant_id, created_at ASC, id ASC;

UPDATE api_keys k
SET status = 'revoked', revoked_at = now()
FROM fix_upgrade_primary pk
WHERE k.tenant_id = pk.tenant_id
  AND k.status = 'active'
  AND k.id <> pk.key_id;
SQL
  fi

  printf '\nCOMMIT;\n'
}

# ---- 验收自检（只读）----
emit_verify_sql() {
  cat <<'SQL'
\echo '===== 升级合并 · 存量修复验收（只读）====='
\echo '--- ① 订阅仍低于「已付最高档」的租户（应为空）---'
WITH target AS (
    SELECT DISTINCT ON (o.tenant_id)
           o.tenant_id, p.id AS plan_id, p.price_per_month, p.monthly_token_limit
    FROM orders o
    JOIN plans p ON p.id = o.plan_id
    WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
    ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC
)
SELECT t.tenant_id, cur.code AS current_plan, cur.price_per_month AS current_price,
       tp.code AS target_plan, t.price_per_month AS target_price
FROM target t
JOIN plans tp ON tp.id = t.plan_id
LEFT JOIN subscriptions s ON s.tenant_id = t.tenant_id AND s.status = 'active'
LEFT JOIN plans cur ON cur.id = s.plan_id
WHERE cur.price_per_month IS NULL
   OR t.price_per_month > cur.price_per_month
   OR (t.price_per_month = cur.price_per_month AND t.monthly_token_limit > cur.monthly_token_limit)
ORDER BY t.tenant_id;

\echo '--- ② 同租户仍有多把 active Key（只有用了 --revoke-extra-keys 才应为空）---'
SELECT k.tenant_id, count(*) AS active_keys
FROM api_keys k
WHERE k.status = 'active'
GROUP BY k.tenant_id
HAVING count(*) > 1
ORDER BY active_keys DESC, k.tenant_id;

\echo '--- ③ active Key 三列仍与目标档不一致（应为空；--keep-key-limits 模式下允许）---'
WITH target AS (
    SELECT DISTINCT ON (o.tenant_id)
           o.tenant_id, p.rpm_limit, p.concurrency_limit, p.daily_token_limit
    FROM orders o
    JOIN plans p ON p.id = o.plan_id
    WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
    ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC
)
SELECT k.tenant_id, k.id AS key_id, k.rpm_limit, k.concurrency_limit, k.daily_token_limit,
       t.rpm_limit AS target_rpm, t.concurrency_limit AS target_conc, t.daily_token_limit AS target_daily
FROM api_keys k
JOIN target t ON t.tenant_id = k.tenant_id
WHERE k.status = 'active'
  AND (k.rpm_limit IS DISTINCT FROM t.rpm_limit
       OR k.concurrency_limit IS DISTINCT FROM t.concurrency_limit
       OR k.daily_token_limit IS DISTINCT FROM t.daily_token_limit)
ORDER BY k.tenant_id, k.created_at;

\echo '--- ④ 历史订单类型分布（存量保持 purchase，新升级单为 upgrade）---'
SELECT order_kind, count(*) AS orders FROM orders GROUP BY order_kind ORDER BY order_kind;
SQL
}

TMP_SQL="$(mktemp "${TMPDIR:-/tmp}/aiporto-fix-upgrade.XXXXXX.sql")"
TMP_REPORT="$(mktemp "${TMPDIR:-/tmp}/aiporto-fix-upgrade-report.XXXXXX.sql")"
TMP_VERIFY="$(mktemp "${TMPDIR:-/tmp}/aiporto-fix-upgrade-verify.XXXXXX.sql")"
trap 'rm -f "$TMP_SQL" "$TMP_REPORT" "$TMP_VERIFY"' EXIT

emit_write_sql > "$TMP_SQL"
emit_report_sql > "$TMP_REPORT"
emit_verify_sql > "$TMP_VERIFY"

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

echo "==================== 存量升级合并修复 ===================="
echo "模式: $MODE"
echo "归并多余 Key: $([ "$REVOKE_EXTRA" = "1" ] && echo '是（--revoke-extra-keys，多余 Key 会立刻 401）' || echo '否，保留全部 active Key')"
echo "同步 Key 三列: $([ "$KEEP_KEY_LIMITS" = "1" ] && echo '跳过（--keep-key-limits）' || echo '是')"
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
  echo "确认清单无误后执行：bash scripts/fix-upgrade-merge.sh --apply"
  echo "只想看现状：        bash scripts/fix-upgrade-merge.sh --verify"
  echo "确需合并成一把 Key：bash scripts/fix-upgrade-merge.sh --apply --revoke-extra-keys"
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
echo "[fix] 完成。订阅档位约 60 秒后（AUTH_CACHE_TTL）生效；Key 三列变化即时生效。"
echo "[fix] 提醒：本脚本不改 orders / 不退款 / 不动 Redis 用量计数器；历史订单仍显示为首次购买。"
echo "[fix] 若曾手工调过单把 Key 的额度，请用 --keep-key-limits 重跑前先核对③。"
