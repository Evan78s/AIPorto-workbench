#!/usr/bin/env bash
# Aiporto 智港｜一键配置模型价格倍率与三档套餐（幂等，可重复执行）
#
# 数据源：PRICING-CONFIG.csv（80 行，默认导入 78 行生产价格）
# 套餐：  PRICING-SETUP.md §0（starter / standard / pro，月费 ¥50 / ¥300 / ¥1,000）
# 依据：  PRICING-STRATEGY.md §7、§8
#
# 为什么是独立脚本而不是 migrations/*.sql：
#   migrate-all.sh 每次升级都会重跑全部迁移，而价格与月费是运营可调整的业务数据。
#   放进迁移会在每次 update.sh 时把运营在后台的手工调价覆盖回去。
#   本脚本只在显式调用时执行，且用 ON CONFLICT 幂等 upsert，重复执行结果一致。
#
# 用法（在服务器项目根目录执行，默认只读预演）：
#   bash scripts/apply-pricing.sh                 # dry-run：打印将执行的 SQL 与统计，不连库
#   bash scripts/apply-pricing.sh --verify       # 只跑验收自检 SQL（只读，不改数据）
#   bash scripts/apply-pricing.sh --apply        # 真正写入（单事务，失败整体回滚）+ 验收
#   bash scripts/apply-pricing.sh --apply --pricing-only   # 只导入价格，不动套餐
#   bash scripts/apply-pricing.sh --apply --plans-only     # 只调整三档套餐
#   bash scripts/apply-pricing.sh --apply --force          # 已有存量订阅仍强制改月费
#
# 安全护栏：ON CONFLICT 会覆盖同名价格行 / 三档套餐当前值（这是「按 CSV 配置」的预期行为）。
#   若三档套餐已有 active 订阅，默认拒绝改月费（避免静默涨价），需显式 --force；
#   或按 PRICING-SETUP.md §2.4 另建套餐 code，老用户到期后再迁。
#
# 可选环境变量：
#   INCLUDE_ARK_MEDIUM=1   连最后 1 行方舟 AFP「仅测算」价格也导入（官方按量页无报价，生产不建议）
#   SKIP_MODELS=模型A,模型B 额外跳过（默认已跳过 qwen-deep-research）
#   PRICING_CUSTOMER_COEFFICIENT  对外定价系数 k，默认 0.9（与网关 .env 同名变量一致）
#   COMPOSE_FILE / ENV_FILE 覆盖 compose 与 .env 路径
#
# v7 分开计费：导入时同时写 credit_multiplier（旧单倍率，兜底 / 回滚开关）与
#   input_multiplier / output_multiplier（客户价 = 官方按量原价 × k）。
#   两列任一为 NULL 时网关回退旧口径，所以必须先跑迁移再回填，可随时置 NULL 回滚。
#   走订阅套餐通道时 AFP 折算成本约为按量价的 3%–8%，k=0.9 仍有约 93% 毛利；
#   走按量端点时 k=0.9 会亏约 11%，--verify 会列出这些模型提醒手工调倍率。
#
# 前提：已执行 migrations/006_credits.sql 与 migrations/010_split_multiplier.sql
#       （脚本会检查三列存在，缺失立即报错回滚）。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CSV="${ROOT}/PRICING-CONFIG.csv"
COMPOSE_FILE="${COMPOSE_FILE:-${ROOT}/docker-compose.prod.yaml}"
ENV_FILE="${ENV_FILE:-${ROOT}/.env}"

MODE="dry-run"
ONLY=""
FORCE="0"
INCLUDE_ARK="${INCLUDE_ARK_MEDIUM:-0}"
# 默认排除超高价模型，SKIP_MODELS 是「额外」跳过（追加而非覆盖默认列表）。
SKIP_LIST="qwen-deep-research${SKIP_MODELS:+,${SKIP_MODELS}}"

usage() {
  # 打印文件头部连续的注释块，不写死行号，注释增删后也不会截断。
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --apply)        MODE="apply" ;;
    --dry-run)      MODE="dry-run" ;;
    --verify)       MODE="verify" ;;
    --pricing-only) ONLY="pricing" ;;
    --plans-only)   ONLY="plans" ;;
    --force)        FORCE="1" ;;
    -h|--help)      usage; exit 0 ;;
    *) echo "未知参数：$1（用 --help 查看用法）" >&2; exit 2 ;;
  esac
  shift
done

if [ ! -f "$CSV" ]; then
  echo "找不到 $CSV" >&2; exit 1
fi

# 不 source .env：SMTP_FROM 等值含 < > 空格时会触发 shell 语法错误。
# 只用 grep 精确读取 psql 需要的两个变量。
env_get() {
  local key="$1" default="$2" val
  val="$(grep -m1 "^${key}=" "$ENV_FILE" 2>/dev/null || true)"
  val="${val#*=}"; val="${val#\"}"; val="${val%\"}"
  val="${val#\'}"; val="${val%\'}"
  val="$(printf '%s' "$val" | tr -d '\r')"
  printf '%s' "${val:-$default}"
}

# 对外定价系数 k：客户价 = 官方按量原价 × k。必须与网关 .env 的
# PRICING_CUSTOMER_COEFFICIENT 一致，否则后台「建议倍率」与本脚本回填值会漂移。
CUSTOMER_K="${PRICING_CUSTOMER_COEFFICIENT:-$(env_get PRICING_CUSTOMER_COEFFICIENT 0.9)}"
if ! printf '%s' "$CUSTOMER_K" | grep -Eq '^[0-9]+([.][0-9]+)?$' ||
   ! awk -v k="$CUSTOMER_K" 'BEGIN { exit !(k > 0 && k <= 10) }'; then
  echo "PRICING_CUSTOMER_COEFFICIENT 必须是 (0, 10] 的数字，当前为：$CUSTOMER_K" >&2
  exit 2
fi

# ---- 三档套餐常量：必须与 PRICING-SETUP.md §0 完全一致 ----
# code|name|monthly_token_limit|daily_token_limit|rpm_limit|concurrency_limit|price_per_month
# 第 4 列 daily 由第 3 列 monthly / 20 派生（与 migrations/015 和后台同源），不要手填别的值。
PLANS=(
  "starter|入门版|50000000|2500000|30|2|50"
  "standard|标准版|300000000|15000000|60|4|300"
  "pro|专业版|1000000000|50000000|120|8|1000"
)

# 生成写入事务：BEGIN → 前置断言 → 价格 upsert → 套餐 upsert → COMMIT。
emit_write_sql() {
  cat <<'SQL'
-- 由 scripts/apply-pricing.sh 生成；单次事务，任一步失败整体回滚。
BEGIN;

-- 前置断言：点数制 / 分开计费迁移未跑时拒绝写入，避免把倍率写进不存在的列后留下半套数据。
DO $chk$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'model_pricing' AND column_name = 'credit_multiplier'
  ) THEN
    RAISE EXCEPTION 'model_pricing.credit_multiplier 不存在，请先执行 migrations/006_credits.sql 或运行 bash scripts/update.sh';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'model_pricing' AND column_name = 'input_multiplier'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'model_pricing' AND column_name = 'output_multiplier'
  ) THEN
    RAISE EXCEPTION '分开计费两列不存在，请先执行 migrations/010_split_multiplier.sql（只加列、不改行为），再回来回填';
  END IF;
END $chk$;
SQL

  if [ "$ONLY" != "plans" ]; then
    # CSV 每行 8 列、字段内无半角逗号；跳过表头、仅测算行与 SKIP_MODELS。
    # m_in / m_out 由官方按量原价 × k 现算（sprintf %.6f 与 NUMERIC(12,6) 对齐），
    # 不往 CSV 加列，避免破坏 gen-pricing-catalog.py 与一致性测试的表头契约。
    # 用 q=sprintf("%c",39) 表示单引号，避免 awk 程序里出现裸单引号与 shell 引号冲突。
    awk -F',' -v include_ark="$INCLUDE_ARK" -v skip="$SKIP_LIST" -v k="$CUSTOMER_K" '
      function lit(s) { gsub(q, q q, s); return q s q }
      BEGIN {
        q = sprintf("%c", 39)
        n = split(skip, arr, ",")
        for (i = 1; i <= n; i++) { gsub(/^[ \t]+|[ \t]+$/, "", arr[i]); if (arr[i] != "") skipmap[arr[i]] = 1 }
      }
      NR == 1 { next }
      {
        model = $1; inp = $2; out = $3; mult = $4; grp = $7
        if (model in skipmap) next
        if (!include_ark && index(grp, "仅测算") > 0) next
        if (inp == "" || out == "" || mult == "" || inp + 0 <= 0 || out + 0 <= 0) next
        min = sprintf("%.6f", inp * k)
        mout = sprintf("%.6f", out * k)
        printf "INSERT INTO model_pricing(id, model, input_price_per_1m, output_price_per_1m, credit_multiplier, input_multiplier, output_multiplier, currency) VALUES (md5(%s), %s, %s, %s, %s, %s, %s, %s) ON CONFLICT (model) DO UPDATE SET input_price_per_1m = EXCLUDED.input_price_per_1m, output_price_per_1m = EXCLUDED.output_price_per_1m, credit_multiplier = EXCLUDED.credit_multiplier, input_multiplier = EXCLUDED.input_multiplier, output_multiplier = EXCLUDED.output_multiplier, currency = EXCLUDED.currency, updated_at = now();\n",
          lit("pricing:" model), lit(model), inp, out, mult, min, mout, lit("CNY")
      }
    ' "$CSV"
  fi

  if [ "$ONLY" != "pricing" ]; then
    for row in "${PLANS[@]}"; do
      IFS='|' read -r code name monthly daily rpm conc price <<< "$row"
      # 名称已确认不含单引号；额度与月费为纯数字。
      printf "INSERT INTO plans(id, code, name, monthly_token_limit, daily_token_limit, rpm_limit, concurrency_limit, price_per_month, currency) VALUES (md5(%s), '%s', '%s', %s, %s, %s, %s, %s, 'CNY') ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name, monthly_token_limit = EXCLUDED.monthly_token_limit, daily_token_limit = EXCLUDED.daily_token_limit, rpm_limit = EXCLUDED.rpm_limit, concurrency_limit = EXCLUDED.concurrency_limit, price_per_month = EXCLUDED.price_per_month, currency = EXCLUDED.currency;\n" \
        "'plan:${code}'" "$code" "$name" "$monthly" "$daily" "$rpm" "$conc" "$price"
    done
  fi

  printf 'COMMIT;\n'
}

# 验收自检（PRICING-SETUP.md §5.2），只读。
# __CUSTOMER_K__ 占位符由 sed 替换，避免 unquoted heredoc 把 SQL 里的 $chk$ 等展开。
emit_verify_sql() {
  cat <<'SQL' | sed "s/__CUSTOMER_K__/${CUSTOMER_K}/g"

\echo '===== 验收自检（只读）====='
\echo '--- 价格行数 / 三类倍率最大值 / 生效兜底倍率（下限按默认 80，若 .env 改了以后台显示为准）---'
SELECT count(*) AS pricing_rows,
       COALESCE(GREATEST(MAX(credit_multiplier), MAX(input_multiplier), MAX(output_multiplier)), 0) AS max_multiplier,
       GREATEST(80, COALESCE(GREATEST(MAX(credit_multiplier), MAX(input_multiplier), MAX(output_multiplier)), 0)) AS effective_fallback_multiplier,
       GREATEST(80, COALESCE(GREATEST(MAX(credit_multiplier), MAX(input_multiplier), MAX(output_multiplier)), 0)) * 0.8 AS fallback_price_per_1m
FROM model_pricing;

\echo '--- ① 未配价格的启用路由（应尽量为空；非空则走兜底倍率，扣点很贵）---'
SELECT r.model_alias, r.model AS real_model, p.code AS provider
FROM routing_rules r
JOIN upstream_providers p ON p.id = r.provider_id
LEFT JOIN model_pricing mp ON mp.model = r.model
WHERE r.enabled = true AND mp.model IS NULL
ORDER BY r.model_alias;

\echo '--- ② 非法价格 / 倍率（应为空）---'
SELECT model, input_price_per_1m, output_price_per_1m, credit_multiplier
FROM model_pricing
WHERE credit_multiplier <= 0 OR input_price_per_1m < 0 OR output_price_per_1m < 0
ORDER BY model;

\echo '--- ③ 套餐额度 <= 0（应为空；为 0 等于不限制）---'
SELECT code, name, monthly_token_limit, daily_token_limit, price_per_month
FROM plans
WHERE monthly_token_limit <= 0 OR daily_token_limit <= 0
ORDER BY code;

\echo '--- ④ api_keys 日点数快照（仅提示：新口径下三列不参与鉴权，无需修复）---'
\echo '    api_keys.daily_token_limit 是开通时拷贝的快照；四个维度额度由 auth.go 实时 JOIN plans 读取，'
\echo '    计数器按 tenantID 分区，改套餐即生效。下面有差异也不影响硬闸，不要手工 UPDATE 这三列。'
SELECT k.id, k.name, k.daily_token_limit AS key_daily, p.daily_token_limit AS plan_daily
FROM api_keys k
JOIN subscriptions s ON s.tenant_id = k.tenant_id
JOIN plans p ON p.id = s.plan_id
WHERE k.status = 'active' AND p.code IN ('starter', 'standard', 'pro')
  AND k.daily_token_limit < p.daily_token_limit
ORDER BY k.tenant_id;

\echo '--- ⑤ 存量套餐 / 多 Key 待合并（应为空；非空请跑 bash scripts/fix-upgrade-merge.sh）---'
\echo '    订阅档位低于「已付最高档」= 重复购买后没合并；多把 active Key = 旧逻辑重复发 Key。'
\echo '    新口径是一个账户一个套餐 + 一把 Key，合并脚本默认只保留最早一把 active Key、停用其余。'
WITH target AS (
    SELECT DISTINCT ON (o.tenant_id)
           o.tenant_id, p.id AS plan_id, p.price_per_month, p.monthly_token_limit
    FROM orders o
    JOIN plans p ON p.id = o.plan_id
    WHERE o.status = 'paid' AND o.tenant_id IS NOT NULL
    ORDER BY o.tenant_id, p.price_per_month DESC, p.monthly_token_limit DESC, o.created_at DESC
)
SELECT t.tenant_id, COALESCE(cur.code, '-') AS current_plan, tp.code AS target_plan,
       (SELECT count(*) FROM api_keys k WHERE k.tenant_id = t.tenant_id AND k.status = 'active') AS active_keys
FROM target t
JOIN plans tp ON tp.id = t.plan_id
LEFT JOIN subscriptions s ON s.tenant_id = t.tenant_id AND s.status = 'active'
LEFT JOIN plans cur ON cur.id = s.plan_id
WHERE cur.price_per_month IS NULL
   OR t.price_per_month > cur.price_per_month
   OR (t.price_per_month = cur.price_per_month AND t.monthly_token_limit > cur.monthly_token_limit)
ORDER BY t.tenant_id;

\echo '--- ⑥ 分开计费倍率下限（应为空：低于 官方原价 × k 会亏本）---'
\echo '    两列必须成对、为正，且不得低于 官方按量原价 × __CUSTOMER_K__（6 位小数）。'
\echo '    按量通道按 ⑦ 手工调高的倍率是合法手工价，不在这里报；只有调低（会亏本）才拦。'
SELECT model, input_price_per_1m, output_price_per_1m,
       input_multiplier, output_multiplier,
       round(input_price_per_1m * __CUSTOMER_K__, 6) AS min_in,
       round(output_price_per_1m * __CUSTOMER_K__, 6) AS min_out
FROM model_pricing
WHERE (input_multiplier IS NULL) <> (output_multiplier IS NULL)
   OR (input_multiplier IS NOT NULL AND (
        input_multiplier <= 0 OR output_multiplier <= 0
        OR input_multiplier < round(input_price_per_1m * __CUSTOMER_K__, 6) - 0.000001
        OR output_multiplier < round(output_price_per_1m * __CUSTOMER_K__, 6) - 0.000001))
ORDER BY model;

\echo '--- ⑦ 按量计费通道中仍会亏本的模型（应为空；只提示，不自动改价）---'
\echo '    客户价 = 官方原价 × k；落到按量端点时成本就是官方原价，毛利约 (k-1)，缓存创建计费时更差。'
\echo '    请到后台「套餐与价格」把该模型的输入 / 输出倍率手工调到 >= 不亏下限（输入 ×1.25、输出 ×1），或改走订阅套餐通道。'
\echo '    倍率已调到下限以上的模型不再列出（通道仍是按量，但已不亏）；NULL 旧口径行本就不亏，也不列出。'
SELECT DISTINCT r.model AS real_model, r.model_alias, p.code AS provider, p.base_url,
       mp.input_multiplier, mp.output_multiplier,
       round(mp.input_price_per_1m * 1.25, 6) AS min_in_no_loss,
       round(mp.output_price_per_1m, 6) AS min_out_no_loss,
       '按量通道，k=__CUSTOMER_K__ 时亏约 ' || round((1 - __CUSTOMER_K__) * 100, 0)::text || '%' AS warning
FROM routing_rules r
JOIN upstream_providers p ON p.id = r.provider_id AND p.status = 'active'
LEFT JOIN model_pricing mp ON mp.model = r.model
WHERE r.enabled = true
  AND p.base_url NOT LIKE '%/api/plan%'
  AND p.base_url NOT LIKE '%/api/coding%'
  AND mp.input_multiplier IS NOT NULL
  AND (mp.input_multiplier < mp.input_price_per_1m * 1.25 - 0.000001
       OR mp.output_multiplier < mp.output_price_per_1m - 0.000001)
ORDER BY r.model, p.code;

\echo '--- ⑧ 尚未回填分开计费倍率（NULL = 仍走旧单倍率，属灰度中间态）---'
\echo '    回滚命令：UPDATE model_pricing SET input_multiplier = NULL, output_multiplier = NULL;'
SELECT count(*) AS legacy_only_rows
FROM model_pricing
WHERE input_multiplier IS NULL OR output_multiplier IS NULL;

\echo '--- 三档套餐当前值 ---'
SELECT code, name, monthly_token_limit, daily_token_limit, rpm_limit, concurrency_limit, price_per_month, currency
FROM plans WHERE code IN ('starter', 'standard', 'pro') ORDER BY code;
SQL
}

SQL_FILE="$(mktemp "${TMPDIR:-/tmp}/aiporto-pricing.XXXXXX.sql")"
trap 'rm -f "$SQL_FILE"' EXIT

if [ "$MODE" = "verify" ]; then
  emit_verify_sql > "$SQL_FILE"
else
  emit_write_sql > "$SQL_FILE"
fi

PRICE_ROWS="$(grep -c '^INSERT INTO model_pricing' "$SQL_FILE" || true)"
PLAN_ROWS="$(grep -c '^INSERT INTO plans' "$SQL_FILE" || true)"

echo "==================== 配置预演 ===================="
echo "模式: $MODE${ONLY:+ (仅 $ONLY)}"
echo "对外系数 k: $CUSTOMER_K   （客户价 = 官方按量原价 × k；m_in/m_out 分别按输入 / 输出单价生成）"
echo "数据源: $CSV"
if [ "$MODE" = "verify" ]; then
  echo "本模式只执行验收自检 SQL（只读），不会写入任何数据。"
else
  if [ "$INCLUDE_ARK" = "1" ]; then
    echo "将写入价格行: $PRICE_ROWS   （CSV 共 80 行；INCLUDE_ARK_MEDIUM=1 含 1 行方舟 AFP 测算，仅跳过 qwen-deep-research）"
  else
    echo "将写入价格行: $PRICE_ROWS   （CSV 共 80 行；默认跳过 1 行方舟仅测算 + qwen-deep-research = 78 行）"
  fi
  echo "将写入套餐:   $PLAN_ROWS   （starter / standard / pro）"
  echo "注意：ON CONFLICT 会用 CSV / 手册的值覆盖同名价格行与三档套餐的当前值。"
fi
echo "SQL 用 BEGIN/COMMIT 单事务包裹，ON CONFLICT 幂等 upsert，重复执行结果一致。"
echo

if [ "$MODE" = "dry-run" ]; then
  echo "---- 将执行的 SQL（未连接数据库，未做任何修改）----"
  cat "$SQL_FILE"
  echo "---- SQL 结束 ----"
  echo
  echo "确认无误后执行：bash scripts/apply-pricing.sh --apply"
  echo "只想看现状：    bash scripts/apply-pricing.sh --verify"
  exit 0
fi

if [ ! -f "$ENV_FILE" ]; then
  echo "找不到 $ENV_FILE，请在服务器项目根目录执行" >&2; exit 1
fi
PG_USER="$(env_get POSTGRES_USER aiporto)"
PG_DB="$(env_get POSTGRES_DB aiporto)"

echo "[pricing] 等待 postgres 就绪..."
for i in $(seq 1 30); do
  if docker compose -f "$COMPOSE_FILE" exec -T postgres pg_isready -U "$PG_USER" -d "$PG_DB" >/dev/null 2>&1; then
    break
  fi
  if [ "$i" -eq 30 ]; then
    echo "[pricing] postgres 30 秒内未就绪，终止（未做任何修改）" >&2; exit 1
  fi
  sleep 1
done

if [ "$MODE" = "verify" ]; then
  docker compose -f "$COMPOSE_FILE" exec -T postgres \
    psql -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DB" -f - < "$SQL_FILE"
  exit 0
fi

# 安全护栏：三档套餐已有 active 订阅时，原地改月费等于给存量用户静默涨价。
# 按 PRICING-SETUP.md §2.4 应另建套餐 code，老用户到期后再迁；确需原地改则显式 --force。
if [ "$PLAN_ROWS" -gt 0 ] && [ "$FORCE" != "1" ]; then
  ACTIVE_SUBS="$(docker compose -f "$COMPOSE_FILE" exec -T postgres \
    psql -t -A -U "$PG_USER" -d "$PG_DB" -c \
    "SELECT count(*) FROM subscriptions s JOIN plans p ON p.id = s.plan_id WHERE p.code IN ('starter','standard','pro') AND s.status = 'active';" \
    2>/dev/null | tr -d '[:space:]')"
  if [ -n "$ACTIVE_SUBS" ] && [ "$ACTIVE_SUBS" != "0" ]; then
    echo "[pricing] 检测到 $ACTIVE_SUBS 个 active 订阅正使用 starter/standard/pro，已拒绝原地改月费。" >&2
    echo "[pricing] 按 PRICING-SETUP.md §2.4：另建套餐 code、老用户到期后再迁；" >&2
    echo "[pricing] 或确认无影响后显式执行：bash scripts/apply-pricing.sh --apply --force" >&2
    echo "[pricing] 只导入价格、完全不动套餐：bash scripts/apply-pricing.sh --apply --pricing-only" >&2
    exit 1
  fi
fi

echo "[pricing] 写入 $PRICE_ROWS 行价格 + $PLAN_ROWS 档套餐（单事务）..."
if ! docker compose -f "$COMPOSE_FILE" exec -T postgres \
    psql -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DB" -f - < "$SQL_FILE"; then
  echo "[pricing] 写入失败，事务已整体回滚，数据库未变更" >&2
  exit 1
fi

echo "[pricing] 写入完成，开始验收自检..."
VERIFY_FILE="$(mktemp "${TMPDIR:-/tmp}/aiporto-pricing-verify.XXXXXX.sql")"
trap 'rm -f "$SQL_FILE" "$VERIFY_FILE"' EXIT
emit_verify_sql > "$VERIFY_FILE"
docker compose -f "$COMPOSE_FILE" exec -T postgres \
  psql -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DB" -f - < "$VERIFY_FILE"

echo
echo "[pricing] 完成。改倍率会立刻改变新请求的扣点速度；价格与倍率约 5 秒后（ROUTE_CACHE_TTL）生效，套餐额度约 60 秒后（AUTH_CACHE_TTL）生效。"
echo "[pricing] 若要重新核对：bash scripts/apply-pricing.sh --verify"
