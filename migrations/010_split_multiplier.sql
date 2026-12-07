-- Aiporto 智港：输入 / 输出分开计费（v7）。
--
-- 客户价口径：对外系数 k（默认 0.9，可在 .env 用 PRICING_CUSTOMER_COEFFICIENT 覆盖）
--   m_in  = k × 输入单价（元/百万 token）
--   m_out = k × 输出单价（元/百万 token）
--   credits = ceil(输入 token × m_in + 输出 token × m_out)
-- 也就是「按官方按量原价的 0.9 倍卖」。全量走 Agent/Coding Plan 订阅套餐时
-- 上游 AFP 折算成本约为按量原价的 3%–8%，因此仍有约 93% 毛利；
-- 若路由落到按量计费端点，0.9 倍会亏约 11%，必须由运营手工调高倍率（不自动改价）。
--
-- 灰度与回滚（关键）：两列默认 NULL、不设默认值、绝不回填存量行。
--   NULL 时网关回退旧口径 credit_multiplier × (输入 + 输出 token)，行为与 v6 完全一致。
--   上线顺序：① 跑本迁移（只加列，行为不变）→ ② 部署新版网关（仍不变）
--             ③ 跑 scripts/apply-pricing.sh --apply --pricing-only 回填两列（行为切换）
--   回滚：UPDATE model_pricing SET input_multiplier = NULL, output_multiplier = NULL;
--         等 ROUTE_CACHE_TTL（默认 5s）后自动恢复旧口径，无需回滚代码。
--
-- 幂等：migrate-all.sh 每次升级都会重跑全部迁移，ADD COLUMN IF NOT EXISTS 与
--       视图 DROP/CREATE 均可重复执行。单文件事务，任一步失败整体回滚。
BEGIN;

-- ---------- 1. 客户价：输入 / 输出双倍率 ----------
ALTER TABLE model_pricing
    ADD COLUMN IF NOT EXISTS input_multiplier NUMERIC(12,6);
ALTER TABLE model_pricing
    ADD COLUMN IF NOT EXISTS output_multiplier NUMERIC(12,6);
COMMENT ON COLUMN model_pricing.input_multiplier IS
    '客户价：每 1 个输入 token 扣的点数 = 对外系数 k × 输入单价；NULL 表示回退旧 credit_multiplier 单倍率口径。';
COMMENT ON COLUMN model_pricing.output_multiplier IS
    '客户价：每 1 个输出 token 扣的点数 = 对外系数 k × 输出单价；与 input_multiplier 必须成对配置。';
COMMENT ON COLUMN model_pricing.credit_multiplier IS
    '旧口径单倍率：每 1 token 扣的点数。新两列任一为 NULL 时作为兜底，也是回滚开关；不要在迁移里删除。';

-- ---------- 2. 用量日志：固化本次实际使用的两个倍率 ----------
ALTER TABLE usage_logs
    ADD COLUMN IF NOT EXISTS input_multiplier_snapshot NUMERIC(12,6);
ALTER TABLE usage_logs
    ADD COLUMN IF NOT EXISTS output_multiplier_snapshot NUMERIC(12,6);
COMMENT ON COLUMN usage_logs.input_multiplier_snapshot IS
    '写库时固化的输入倍率；旧口径请求为 NULL。之后改倍率不会重算历史账单。';
COMMENT ON COLUMN usage_logs.output_multiplier_snapshot IS
    '写库时固化的输出倍率；旧口径请求为 NULL。';

-- usage_logs 新增列后，v_usage_cost 的 SELECT u.* 展开列数会变化。
-- 必须按 006_credits.sql 的方式先删依赖者再重建，否则下一次 migrate-all.sh
-- 重跑 002_console.sql 的 CREATE OR REPLACE VIEW 会报 "cannot change name of view column"。
DROP VIEW IF EXISTS v_tenant_balance;
DROP VIEW IF EXISTS v_usage_cost;

CREATE VIEW v_usage_cost AS
SELECT u.*,
       (u.prompt_tokens::numeric / 1000000.0 * COALESCE(u.input_price_snapshot, mp.input_price_per_1m, 0)
        + u.completion_tokens::numeric / 1000000.0 * COALESCE(u.output_price_snapshot, mp.output_price_per_1m, 0)) AS cost
FROM usage_logs u
LEFT JOIN model_pricing mp ON mp.model = u.model_resolved;

-- 列数/列名/顺序必须与 002_console.sql 的定义完全一致（4 列）。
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
