-- Aiporto 套餐「升级合并」：订单区分首次购买 / 升级，并持久化补差价与护栏快照。
--
-- 设计红线：
--   1. update.sh 每次都会重跑全部迁移，本文件只能做幂等 DDL（ADD COLUMN IF NOT EXISTS），
--      绝不写业务数据；存量多 Key 归并由 scripts/fix-upgrade-merge.sh 显式执行。
--   2. 升级单沿用原 API Key，不再发新 Key / 新控制台令牌 / pending_credentials。
--   3. 补差价与护栏快照在下单时固化到 upgrade_meta，支付回调按这份快照执行，
--      避免「下单 → 支付」之间用户继续消耗点数导致金额与额度口径漂移。

ALTER TABLE orders ADD COLUMN IF NOT EXISTS order_kind TEXT NOT NULL DEFAULT 'purchase'
    CHECK (order_kind IN ('purchase', 'upgrade'));
ALTER TABLE orders ADD COLUMN IF NOT EXISTS upgrade_meta JSONB;

COMMENT ON COLUMN orders.order_kind IS
    'purchase=首次购买（发新 Key、全额月费）/ upgrade=升级合并（沿用原 Key、按剩余点数补差价）';
COMMENT ON COLUMN orders.upgrade_meta IS
    '升级单快照：旧/新套餐、本月已用点数及来源、剩余比例、档差、应收补差价、护栏 offset、生效月份 YYYYMM。支付回调据此执行。';

-- 加速「已有待支付 / 本月已支付升级单」检查，以及运营后台按类型筛选。
CREATE INDEX IF NOT EXISTS idx_orders_user_kind_status
    ON orders (user_id, order_kind, status, created_at DESC);
