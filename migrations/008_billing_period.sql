-- 008：套餐计费周期锚点（幂等 DDL，不写任何业务数据）
-- 存量订阅 period_start 保持 NULL → quota.CreditPeriod 沿用自然月 YYYYMM
-- 计数器，行为零变化；新购 / 升级在支付开通时把它设为支付时刻，之后按
-- 日历月推进周期，月点数计数器换 key 使用量归零、给完整新套餐额度。
-- 只加列与注释，不回填存量数据；回填会把存量用户当月的已用点数清零。

ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS period_start TIMESTAMPTZ;

COMMENT ON COLUMN subscriptions.period_start IS
  '当前计费周期起点（支付时刻）；NULL 表示存量订阅沿用自然月，次月 1 号重置。升级支付后改为支付时刻，月点数计数器按周期起点换 key，用量归零并给完整新套餐额度。';
