-- Aiporto 套餐「降级 + 单 Key」：订阅支持预约「下个计费周期生效」的低档套餐。
--
-- 设计红线：
--   1. 只做幂等 DDL，绝不写业务数据；存量多 Key 归并由 scripts/fix-upgrade-merge.sh 显式执行。
--   2. 降级不收钱、不退款、不重开计费周期、不清零用量、沿用原 API Key。
--   3. pending_effective_at 由后端按 quota.CreditPeriod 算出「当前周期结束时刻」写入；
--      billing.EffectivePlanIDExpr 在到期后自动切到低档，不需要定时任务。
--   4. 与 008 一样，绝不回填存量 period_start（会把存量用户当月已用点数清零）。

ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS pending_plan_id TEXT REFERENCES plans(id);
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS pending_effective_at TIMESTAMPTZ;

COMMENT ON COLUMN subscriptions.pending_plan_id IS
  '预约降级的低档套餐；到期前仍按 plan_id 计费，到期后由 billing.EffectivePlanIDExpr 自动切换。升级 / 新购会清空此列。';
COMMENT ON COLUMN subscriptions.pending_effective_at IS
  '降级生效时刻 = 当前计费周期结束时刻（按 period_start 锚点推进、月末 clamp）。NULL 表示无预约降级。';

-- 007 的列级 CHECK 只放行 purchase / upgrade，补上 downgrade。
-- 不假设 007 自动生成的约束名（同名冲突时 PG 会加数字后缀）：从系统目录找出
-- 所有引用 order_kind 的 CHECK 约束统一重建，保证 update.sh 每次重跑都幂等。
DO $order_kind_check$
DECLARE
    c RECORD;
BEGIN
    FOR c IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'orders'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%order_kind%'
    LOOP
        EXECUTE format('ALTER TABLE orders DROP CONSTRAINT %I', c.conname);
    END LOOP;
END
$order_kind_check$;

ALTER TABLE orders ADD CONSTRAINT orders_order_kind_check
    CHECK (order_kind IN ('purchase', 'upgrade', 'downgrade'));

COMMENT ON COLUMN orders.order_kind IS
  'purchase=首次购买（发新 Key、全额月费）/ upgrade=升级合并（补差价、沿用原 Key、支付起算新周期）/ downgrade=降级（不收钱、沿用原 Key、当前周期结束自动生效）';
