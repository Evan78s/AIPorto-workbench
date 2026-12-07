#!/usr/bin/env bash
# Aiporto 智港｜存量「多套餐 / 多把 Key」幂等合并为「唯一套餐 + 单把 Key」
#
# 背景（2026-12-06 新口径，覆盖此前所有旧口径）：
#   升级合并上线前，用户再次购买会全额收款并新发一把 API Key，导致同一租户
#   手里有多把 Key、额度按 Key 各自计数且数值可能不同（「多个 key 不同的额度」）。
#   现在：一个租户只有一条 active 订阅、一把 active Key；四个维度额度全部
#   由 auth.go 实时 JOIN subscriptions → plans 读取，计数器按 tenantID 分区，
#   api_keys 上的 rpm/concurrency/daily 三列只是开通快照、不再参与鉴权。
#   订单只是购买记录，Key 统一在用户端「API Key」页领取 / 轮换。
#   本脚本把历史存量对齐到这套口径。
#
# 做什么（全部幂等，可重复执行；单事务，任一步失败整体回滚）：
#   1. 以「该租户所有 status=paid 订单里月费最高、其次月点数最高的套餐」为目标档，
#      只升不降地把 active 订阅对齐过去。**跳过已有降级预约的租户**
#      （subscriptions.pending_plan_id 非空），不覆盖用户主动选择的降级。
#   2. 默认把「非最早的 active Key」置为 revoked，只保留最早那把原 Key —— 这
#      就是用户要求的「沿用之前设置好的 key」。被停用的 Key 会立刻 401。
#   3. 对「合并前有多把 active Key」的租户，清空其未领取的 pending_credentials：
#      多份一次性明文里必然混着已停用 Key 的明文，留在库里会让用户在
#      「API Key」页领到一把废 Key。清空后用户在该页验证密码轮换即可拿到
#      一把全新有效的 Key。只有一把 Key 的租户不动，仍可正常领取。
#   4. 不再同步 api_keys 的三列快照 —— 新口径下它们不参与硬闸，改 plans 即生效。
#
# 明确不做（红线）：
#   * 不改 orders 金额与状态：不退款、不补收款、不把历史全额订单伪装成 upgrade；
#     migrations/007 给存量订单的默认 order_kind='purchase' 保持原样，详情页如实显示。
#   * 不轮换 / 不重发 API Key 明文，不动遗留 console_tokens 表。
#   * 不动 Redis 计数器（gw:cr:* / gw:rpm2:* / gw:conc2:*）与鉴权缓存，不改已用量。
#     鉴权缓存前缀已升到 gw:auth:v4:，旧 v3 缓存不会命中，无需手工清理。
#   * 不回填 subscriptions.period_start：存量订阅保持 NULL，继续按自然月计费
#     （见 migrations/008_billing_period.sql；回填会把当月已用点数清零）。
#   * 不写 migrations/：update.sh 每次重跑迁移，业务数据修复只能显式执行。
#
# 用法（在服务器项目根目录执行）：
#   bash scripts/fix-upgrade-merge.sh                    # 默认 dry-run：只读预演 + 打印将执行的 SQL
#   bash scripts/fix-upgrade-merge.sh --verify           # 只读验收自检（修复后 ②③ 应为空）
#   bash scripts/fix-upgrade-merge.sh --apply            # 单事务写入 + 验收（默认合并成一把 Key）
#   bash scripts/fix-upgrade-merge.sh --apply --keep-extra-keys   # 仅对齐订阅，不停用多余 Key（过渡用）
#
# 建议顺序：先 dry-run 看「将被停用的 Key」清单 → --apply → --verify。
# 前提：已运行 bash scripts/update.sh（含 007 / 008 / 009 迁移），且 postgres 容器已启动。
# 可选环境变量：COMPOSE_FILE / ENV_FILE 覆盖 compose 与 .env 路径。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE_FILE="${COMPOSE_FILE:-${ROOT}/docker-compose.prod.yaml}"
ENV_FILE="${ENV_FILE:-${ROOT}/.env}"

MODE="dry-run"
REVOKE_EXTRA="1"   # 新口径默认合并成一把 Key

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --apply)              MODE="apply" ;;
    --dry-run)            MODE="dry-run" ;;
    --verify)             MODE="verify" ;;
    --keep-extra-keys)    REVOKE_EXTRA="0" ;;
    --revoke-extra-keys)  REVOKE_EXTRA="1" ;;  # 兼容旧命令：现在默认已启用
    --keep-key-limits)    echo "[fix] 提示：--keep-key-limits 已废弃（新口径不再写 api_keys 三列），忽略。" >&2 ;;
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

# ---- 只读预演报告：让运维先看清「会动哪些租户、会停用哪些 Key」----
emit_report_sql() {
  cat <<'SQL'
\echo '===== 唯一套餐 + 单把 Key · 存量合并预演（只读，不做任何修改）====='
\echo '--- ① 订阅档位低于「已付最高档」的租户（--apply 会只升不降对齐；已有降级预约的跳过）---'
WITH target AS (
    SELECT DISTINCT ON (o.tenant_id)
           o.tenant_id, p.id AS plan_id, p.code, p.name, p.price_per_month, p.monthly_token_limit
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
       s.pending_plan_id AS pending_downgrade,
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

\echo '--- ② 同租户多把 active Key：默认保留最早一把，其余会被停用（立刻 401）---'
SELECT k.tenant_id, count(*) AS active_keys,
       (array_agg(k.key_prefix ORDER BY k.created_at ASC, k.id ASC))[1] AS keep_prefix,
       min(k.created_at) AS oldest_key_at,
       string_agg(k.key_prefix, ', ' ORDER BY k.created_at) AS all_prefixes
FROM api_keys k
WHERE k.status = 'active'
GROUP BY k.tenant_id
HAVING count(*) > 1
ORDER BY active_keys DESC, k.tenant_id;

\echo '--- ③ 多 Key 租户里未领取的一次性明文（--apply 会清空，避免领到废 Key）---'
WITH multi AS (
    SELECT tenant_id FROM api_keys WHERE status = 'active'
    GROUP BY tenant_id HAVING count(*) > 1
)
SELECT o.tenant_id, count(*) AS pending_blobs,
       string_agg(o.order_no, ', ' ORDER BY o.created_at) AS order_nos
FROM orders o JOIN multi m ON m.tenant_id = o.tenant_id
WHERE o.status = 'paid' AND o.pending_credentials IS NOT NULL AND length(o.pending_credentials) > 0
GROUP BY o.tenant_id ORDER BY o.tenant_id;

\echo '--- ④ api_keys 三列与 plans 不一致（仅提示：新口径下三列不参与鉴权，不再回写）---'
SELECT k.tenant_id, k.key_prefix, k.rpm_limit, k.concurrency_limit, k.daily_token_limit,
       p.rpm_limit AS plan_rpm, p.concurrency_limit AS plan_conc, p.daily_token_limit AS plan_daily
FROM api_keys k
JOIN subscriptions s ON s.tenant_id = k.tenant_id AND s.status = 'active'
JOIN plans p ON p.id = COALESCE(
    CASE WHEN s.pending_plan_id IS NOT NULL AND s.pending_effective_at IS NOT NULL
          AND now() >= s.pending_effective_at THEN s.pending_plan_id END, s.plan_id)
WHERE k.status = 'active'
  AND (k.rpm_limit IS DISTINCT FROM p.rpm_limit
       OR k.concurrency_limit IS DISTINCT FROM p.concurrency_limit
       OR k.daily_token_limit IS DISTINCT FROM p.daily_token_limit)
ORDER BY k.tenant_id, k.created_at;

\echo '--- ⑤ 订单类型分布（存量 purchase；新升级 upgrade / 降级 downgrade）---'
SELECT order_kind, count(*) AS orders FROM orders GROUP BY order_kind ORDER BY order_kind;

\echo '--- ⑥ 已有降级预约的租户（本脚本不对齐这些订阅，请人工核对）---'
SELECT tenant_id, plan_id, pending_plan_id, pending_effective_at
FROM subscriptions WHERE pending_plan_id IS NOT NULL ORDER BY tenant_id;
SQL
}

# ---- 写入事务：BEGIN → 前置断言 → 目标档 → 订阅对齐 → 单 Key 合并 → 清废明文 → COMMIT ----
emit_write_sql() {
  cat <<'SQL'
-- 由 scripts/fix-upgrade-merge.sh 生成；单次事务，任一步失败整体回滚。
BEGIN;

-- 前置断言：007 / 009 迁移未跑时拒绝写入，避免半套数据。
DO $chk$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'orders' AND column_name = 'order_kind'
  ) THEN
    RAISE EXCEPTION 'orders.order_kind 不存在，请先运行 bash scripts/update.sh 执行 migrations/007_upgrade_merge.sql';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'subscriptions' AND column_name = 'pending_plan_id'
  ) THEN
    RAISE EXCEPTION 'subscriptions.pending_plan_id 不存在，请先运行 bash scripts/update.sh 执行 migrations/009_downgrade.sql';
  END IF;
END $chk$;

-- 目标档：该租户所有 paid 订单里「月费最高、其次月点数最高」的套餐。
-- refunded / cancelled / pending 都不算已付，不参与抬档。
CREATE TEMP TABLE fix_upgrade_target ON COMMIT DROP AS
SELECT DISTINCT ON (o.tenant_id)
       o.tenant_id,
       p.id AS plan_id, p.code AS plan_code, p.name AS plan_name,
       p.price_per_month, p.monthly_token_limit
FROM orders o
JOIN plans p ON p.id = o.plan_id
WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC;

-- 合并前有多把 active Key 的租户（用于限定清理范围，必须在 revoke 之前建立）。
CREATE TEMP TABLE fix_upgrade_multikey ON COMMIT DROP AS
SELECT tenant_id FROM api_keys
WHERE status = 'active' AND tenant_id IS NOT NULL
GROUP BY tenant_id HAVING count(*) > 1;

-- ① 只升不降地对齐订阅。plan_id 为 NULL 或当前档更低时才动；
--    已有降级预约（pending_plan_id 非空）的租户跳过，不覆盖用户主动降级。
UPDATE subscriptions s
SET plan_id = t.plan_id, updated_at = now()
FROM fix_upgrade_target t
WHERE s.tenant_id = t.tenant_id
  AND s.status = 'active'
  AND s.pending_plan_id IS NULL
  AND s.plan_id IS DISTINCT FROM t.plan_id
  AND (
    t.price_per_month > COALESCE((SELECT price_per_month FROM plans WHERE id = s.plan_id), 0)
    OR (t.price_per_month = COALESCE((SELECT price_per_month FROM plans WHERE id = s.plan_id), 0)
        AND t.monthly_token_limit > COALESCE((SELECT monthly_token_limit FROM plans WHERE id = s.plan_id), 0))
  );

-- 不写 api_keys 的 rpm_limit / concurrency_limit / daily_token_limit：
-- 新口径下 auth.go 实时 JOIN plans 取四个维度限额，三列只是开通快照。
SQL

  if [ "$REVOKE_EXTRA" = "1" ]; then
    cat <<'SQL'

-- ② 主 Key：每个租户最早的一把 active Key，即用户「之前设置好的 key」。
CREATE TEMP TABLE fix_upgrade_primary ON COMMIT DROP AS
SELECT DISTINCT ON (tenant_id) tenant_id, id AS key_id
FROM api_keys
WHERE status = 'active' AND tenant_id IS NOT NULL
ORDER BY tenant_id, created_at ASC, id ASC;

-- ③ 其余 active Key 置为 revoked（幂等：已 revoked 的不再进入候选）。
--    被停用的 Key 会立刻 401：请先确认 dry-run 报告 ② 里的前缀清单。
UPDATE api_keys k
SET status = 'revoked', revoked_at = now()
FROM fix_upgrade_primary pk
WHERE k.tenant_id = pk.tenant_id
  AND k.status = 'active'
  AND k.id <> pk.key_id;

-- ④ 清空「合并前多 Key」租户里未领取的一次性明文：多份 blob 里必然混着
--    已停用 Key 的明文，留在库里会让用户在「API Key」页领到废 Key。
--    只有一把 Key 的租户不在范围内，仍可正常领取自己的明文。
UPDATE orders o
SET pending_credentials = NULL, credentials_taken_at = now(), updated_at = now()
FROM fix_upgrade_multikey m
WHERE o.tenant_id = m.tenant_id
  AND o.status = 'paid'
  AND o.pending_credentials IS NOT NULL
  AND length(o.pending_credentials) > 0;
SQL
  fi

  printf '\nCOMMIT;\n'
}

# ---- 验收自检（只读）----
emit_verify_sql() {
  cat <<'SQL'
\echo '===== 唯一套餐 + 单把 Key · 存量合并验收（只读）====='
\echo '--- ① 订阅仍低于「已付最高档」且无降级预约的租户（应为空）---'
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
WHERE s.pending_plan_id IS NULL
  AND (cur.price_per_month IS NULL
       OR t.price_per_month > cur.price_per_month
       OR (t.price_per_month = cur.price_per_month AND t.monthly_token_limit > cur.monthly_token_limit))
ORDER BY t.tenant_id;

\echo '--- ② 同租户仍有多把 active Key（默认合并后应为空；--keep-extra-keys 模式下允许）---'
SELECT k.tenant_id, count(*) AS active_keys
FROM api_keys k
WHERE k.status = 'active'
GROUP BY k.tenant_id
HAVING count(*) > 1
ORDER BY active_keys DESC, k.tenant_id;

\echo '--- ③ 仍留有未领取一次性明文的订单（多 Key 租户应已清空；单 Key 租户可保留）---'
SELECT o.tenant_id, o.order_no, o.order_kind,
       (SELECT count(*) FROM api_keys k WHERE k.tenant_id = o.tenant_id AND k.status = 'active') AS active_keys
FROM orders o
WHERE o.status = 'paid' AND o.pending_credentials IS NOT NULL AND length(o.pending_credentials) > 0
ORDER BY o.tenant_id, o.created_at;

\echo '--- ④ 订单类型分布（存量 purchase，新升级 upgrade / 降级 downgrade）---'
SELECT order_kind, count(*) AS orders FROM orders GROUP BY order_kind ORDER BY order_kind;

\echo '--- ⑤ 降级预约（本脚本不改动，仅列出供人工核对）---'
SELECT tenant_id, plan_id, pending_plan_id, pending_effective_at
FROM subscriptions WHERE pending_plan_id IS NOT NULL ORDER BY tenant_id;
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

echo "==================== 唯一套餐 + 单把 Key · 存量合并 ===================="
echo "模式: $MODE"
echo "合并多余 Key: $([ "$REVOKE_EXTRA" = "1" ] && echo '是（默认，多余 Key 会立刻 401）' || echo '否（--keep-extra-keys，仅对齐订阅）')"
echo "写 api_keys 三列: 否（新口径下三列不参与鉴权，鉴权实时读 plans）"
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
  echo "确认报告 ② 里将被停用的 Key 无误后执行：bash scripts/fix-upgrade-merge.sh --apply"
  echo "只想看现状：                          bash scripts/fix-upgrade-merge.sh --verify"
  echo "过渡期先不停用多余 Key：              bash scripts/fix-upgrade-merge.sh --apply --keep-extra-keys"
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
echo "[fix] 完成。订阅档位约 60 秒后（AUTH_CACHE_TTL）生效；停用 Key 即时生效。"
echo "[fix] 鉴权缓存前缀已升到 gw:auth:v4:，旧 v3 缓存不会命中，无需手工清理。"
echo "[fix] 提醒：不改 orders 金额 / 状态、不退款、不动 Redis 用量计数器；历史订单仍显示为首次购买。"
echo "[fix] 被清掉明文的多 Key 用户请到用户端「API Key」页验证密码轮换，即可拿到一把有效的新 Key。"
