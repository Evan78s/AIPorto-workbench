-- 日闸额度改为「套餐月点数额度 ÷ 20」自动派生（与 internal/consoleapi/daily_limit.go 同源）。
-- 运营不再手填 daily_token_limit：后台创建 / 编辑套餐、租户额度覆写、首次购买都按
-- DailyCreditLimit(monthly) 写入，本迁移负责把存量数据一次性对齐。
-- 幂等：重复执行结果一致；空库首次初始化时 UPDATE 无匹配行，安全。
BEGIN;

-- 1) 真正生效的硬闸真源：plans.daily_token_limit（auth.go 实时 JOIN 读取）。
UPDATE plans
SET daily_token_limit = GREATEST(1, monthly_token_limit / 20)
WHERE monthly_token_limit > 0
  AND daily_token_limit IS DISTINCT FROM GREATEST(1, monthly_token_limit / 20);

-- 2) api_keys 只是开通快照，不参与鉴权；同步派生值，避免后台 Key 列表显示旧数字。
UPDATE api_keys k
SET daily_token_limit = GREATEST(1, p.monthly_token_limit / 20)
FROM subscriptions s
JOIN plans p ON p.id = s.plan_id
WHERE s.tenant_id = k.tenant_id
  AND s.status = 'active'
  AND p.monthly_token_limit > 0
  AND k.daily_token_limit IS DISTINCT FROM GREATEST(1, p.monthly_token_limit / 20);

-- 3) subscriptions.quota_override 是历史覆写快照（当前鉴权不读它），同样对齐，
--    只对含合法 monthly_token_limit 的记录动手，避免污染 '{}' 等空覆写。
UPDATE subscriptions
SET quota_override = jsonb_set(
        quota_override,
        '{daily_token_limit}',
        to_jsonb(GREATEST(1, (quota_override->>'monthly_token_limit')::bigint / 20)))
WHERE quota_override ? 'monthly_token_limit'
  AND (quota_override->>'monthly_token_limit') ~ '^[0-9]+$'
  AND (quota_override->>'monthly_token_limit')::bigint > 0;

COMMENT ON COLUMN plans.daily_token_limit IS
    '每日点数额度（语义为点数）；由 monthly_token_limit / 20 自动派生，见 migrations/015_daily_limit_derived.sql';

COMMIT;
