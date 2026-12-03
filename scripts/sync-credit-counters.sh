#!/usr/bin/env bash
# 从已计量用量补齐当前日/月点数计数。用于首次升级到点数制，或 Redis 数据丢失后的恢复。
# 安全约束：只对不存在的键执行 SET ... NX，绝不覆盖网关正在使用的计数；可重复执行。
set -euo pipefail

DIR="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE_FILE="${DIR}/docker-compose.prod.yaml"
ENV_FILE="${DIR}/.env"

if [ ! -f "$ENV_FILE" ]; then
  echo "找不到 $ENV_FILE，请先配置 .env" >&2
  exit 1
fi

env_get() {
  local key="$1" default="$2" val
  val="$(grep -m1 "^${key}=" "$ENV_FILE" 2>/dev/null || true)"
  val="${val#*=}"
  val="${val#\"}"; val="${val%\"}"
  val="${val#\'}"; val="${val%\'}"
  val="$(printf '%s' "$val" | tr -d '\r')"
  printf '%s' "${val:-$default}"
}

PG_USER="$(env_get POSTGRES_USER aiporto)"
PG_DB="$(env_get POSTGRES_DB aiporto)"
NOW_EPOCH="$(date -u +%s)"
COUNT=0

for i in $(seq 1 30); do
  if docker compose -f "$COMPOSE_FILE" exec -T redis redis-cli ping >/dev/null 2>&1; then
    break
  fi
  if [ "$i" -eq 30 ]; then
    echo "Redis 30 秒内未就绪，终止点数计数补齐" >&2
    exit 1
  fi
  sleep 1
done

# 网关与 PostgreSQL 的生产容器均固定 UTC，键名日期与 Go time.Now() 保持一致。
ROWS="$(docker compose -f "$COMPOSE_FILE" exec -T postgres \
  psql -v ON_ERROR_STOP=1 -qAt -F $'\t' -U "$PG_USER" -d "$PG_DB" <<'SQL'
SET TIME ZONE 'UTC';
WITH monthly AS (
  SELECT tenant_id AS id, SUM(credits)::bigint AS credits,
         to_char(date_trunc('month', now()), 'YYYYMM') AS period,
         EXTRACT(EPOCH FROM date_trunc('month', now()) + INTERVAL '1 month')::bigint AS reset_at
  FROM usage_logs
  WHERE created_at >= date_trunc('month', now())
  GROUP BY tenant_id
), daily AS (
  SELECT api_key_id AS id, SUM(credits)::bigint AS credits,
         to_char(date_trunc('day', now()), 'YYYYMMDD') AS period,
         EXTRACT(EPOCH FROM date_trunc('day', now()) + INTERVAL '1 day')::bigint AS reset_at
  FROM usage_logs
  WHERE created_at >= date_trunc('day', now()) AND api_key_id IS NOT NULL
  GROUP BY api_key_id
)
SELECT 'month', id, credits, reset_at FROM monthly WHERE credits > 0
UNION ALL
SELECT 'day', id, credits, reset_at FROM daily WHERE credits > 0
ORDER BY 1, 2;
SQL
)"

while IFS=$'\t' read -r kind id credits period reset_at; do
  [ -n "${kind:-}" ] || continue
  case "$kind" in
    month) key="gw:cr:month:${id}:${period}" ;;
    day) key="gw:cr:day:${id}:${period}" ;;
    *) echo "忽略未知计数类型：$kind" >&2; continue ;;
  esac
  if [ "$reset_at" -le "$NOW_EPOCH" ]; then
    continue
  fi
  docker compose -f "$COMPOSE_FILE" exec -T redis \
    redis-cli SET "$key" "$credits" EXAT "$reset_at" NX >/dev/null
  COUNT=$((COUNT + 1))
done <<< "$ROWS"

echo "[credits] 已检查 ${COUNT} 个当前周期点数计数（仅初始化缺失键，未覆盖现有值）"
