-- Aiporto 智港：点数制计费（v6）。
-- 目标：套餐卖「点数额度」，不同厂商/模型按倍率扣点，固定额度才真正与成本挂钩。
-- 关键兼容策略：沿用 plans.monthly_token_limit / api_keys.daily_token_limit 等既有列名，
-- 只把语义改为「点数」（1 点 = 基准模型 1 个 token），不新增列、不改支付回调与租户创建流程，
-- 因此已售套餐、已有订阅、已有 key 全部平滑过渡，升级后无需手工迁移数据。
-- 幂等：已有库、新库重复执行均安全。
-- 单文件事务：任一步失败都回滚，避免 update.sh 回滚代码后留下半套视图/字段。
BEGIN;

-- ---------- 1. 模型点数倍率 ----------
-- 倍率 = 该模型每 1 个 token 折算多少点，公式 m = max(1.25 × 输入单价, 输出单价) ÷ 0.8
-- （0.8 = 每点成本上界，见 PRICING-STRATEGY.md）；基准模型 deepseek-flash = 10。
-- 未在本表配价格的模型由网关按兜底倍率计费（默认 80 起，见 .env 的
-- PRICING_FALLBACK_MULTIPLIER），不再按 1 倍 / 成本 0 处理。
ALTER TABLE model_pricing
    ADD COLUMN IF NOT EXISTS credit_multiplier NUMERIC(12,6) NOT NULL DEFAULT 1;
COMMENT ON COLUMN model_pricing.credit_multiplier IS
    '点数倍率：该模型每 1 token 消耗的点数；未配置价格的模型由网关按 PRICING_FALLBACK_MULTIPLIER 兜底，不再按 1 计。';

-- ---------- 2. 用量记录：点数 + 价格快照 ----------
-- credits 在写库时由网关按「实际 token × 当时倍率」固化，不再随倍率调整而重算。
-- 价格快照同理：改价不会篡改历史账单（此前 v_usage_cost 是实时 JOIN，改价会重算全部历史）。
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS credits NUMERIC(20,4) NOT NULL DEFAULT 0;
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS credit_multiplier_snapshot NUMERIC(12,6);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS input_price_snapshot NUMERIC(20,8);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS output_price_snapshot NUMERIC(20,8);
COMMENT ON COLUMN usage_logs.credits IS '本次调用消耗的点数 = (输入+输出 token) × 当时模型倍率';

-- 历史数据回填：升级前的调用统一按 1 倍计入点数，并按升级时的价格表固化快照，
-- 避免升级后改价导致历史账单被重算，也避免历史点数突然膨胀。
UPDATE usage_logs SET credits = (prompt_tokens + completion_tokens)::numeric
WHERE credits = 0 AND (prompt_tokens + completion_tokens) > 0;
UPDATE usage_logs u SET
    credit_multiplier_snapshot = COALESCE(mp.credit_multiplier, 1),
    input_price_snapshot  = COALESCE(mp.input_price_per_1m, 0),
    output_price_snapshot = COALESCE(mp.output_price_per_1m, 0)
FROM model_pricing mp
WHERE mp.model = u.model_resolved AND u.input_price_snapshot IS NULL;

-- ---------- 3. 语义注释（列名保持兼容，仅注释与界面口径改为点数） ----------
COMMENT ON COLUMN plans.monthly_token_limit IS '月度点数额度（语义为点数，基准模型 1 token = 10 点）';
COMMENT ON COLUMN plans.daily_token_limit   IS '每日点数额度（语义为点数）';
COMMENT ON COLUMN api_keys.daily_token_limit IS '每日点数额度（语义为点数）';

-- ---------- 4. 重建费用视图 ----------
-- 先删依赖者再删被依赖者；不能用 CREATE OR REPLACE，因为 usage_logs 新增列会让
-- SELECT u.* 展开的列数变化，PostgreSQL 会拒绝替换（cannot change name of view column）。
DROP VIEW IF EXISTS v_tenant_balance;
DROP VIEW IF EXISTS v_usage_cost;

CREATE VIEW v_usage_cost AS
SELECT u.*,
       (u.prompt_tokens::numeric / 1000000.0 * COALESCE(u.input_price_snapshot, mp.input_price_per_1m, 0)
        + u.completion_tokens::numeric / 1000000.0 * COALESCE(u.output_price_snapshot, mp.output_price_per_1m, 0)) AS cost
FROM usage_logs u
LEFT JOIN model_pricing mp ON mp.model = u.model_resolved;

-- 余额 = 充值/退款/调整 - 已计量费用。
-- 注意：列数/列名/顺序必须与 002_console.sql 里的定义完全一致（4 列）。
-- migrate-all.sh 每次升级都会重跑全部迁移，002 的 CREATE OR REPLACE VIEW 不允许删列，
-- 若这里多出一列，第二次执行 002 就会报 "cannot drop columns from view" 并让 update.sh 回滚代码。
-- 月度点数改由应用侧直接查 v_usage_cost 的 SUM(credits)，不需要在视图里加列。
CREATE VIEW v_tenant_balance AS
SELECT t.id AS tenant_id,
       COALESCE((SELECT SUM(l.amount) FROM billing_ledger l
                 WHERE l.tenant_id = t.id AND l.entry_type IN ('recharge','refund','adjustment')), 0)
       - COALESCE((SELECT SUM(c.cost) FROM v_usage_cost c WHERE c.tenant_id = t.id), 0) AS balance,
       COALESCE((SELECT SUM(c.cost) FROM v_usage_cost c
                 WHERE c.tenant_id = t.id AND c.created_at >= date_trunc('month', now())), 0) AS month_cost,
       COALESCE((SELECT SUM(c.prompt_tokens + c.completion_tokens) FROM v_usage_cost c
                 WHERE c.tenant_id = t.id AND c.created_at >= date_trunc('month', now())), 0) AS month_tokens
FROM tenants t;

COMMIT;
