-- Aiporto 智港：auto 智能路由的「策略选择」与「路由定时拨测」。
--
-- 需求：auto 由后台选择两种智能调度口径之一
--   A 效果 + 速度：基于「效果 + 速度」双维度智能匹配算力与模型组合
--   B 效果 + 费用：基于「效果 + 费用」双维度智能匹配算力与模型组合
-- 两维评分都不由运营手填、也不按模型名推断，而是由网关对每条启用路由做
-- 定时拨测（极小请求 + 可校验答案）实测：效果 = 近期成功率（可用性与指令遵循），
-- 速度 = 近期响应延迟；费用沿用现有 model_pricing 的点数倍率。
--
-- 幂等与灰度纪律（沿用 011 / 012）：
--   * 全部 CREATE TABLE IF NOT EXISTS，update.sh 每次重跑迁移都安全；
--     默认行用 ON CONFLICT DO NOTHING，绝不覆盖运营已保存的策略。
--   * 不做任何 UPDATE 回填：不碰额度、订单、用量、计费周期、Redis 计数器。
--   * 不改 routing_rules，也不改 routesSQL 计费热路径；拨测结果与策略各走
--     独立轻量查询，随路由缓存同 TTL 刷新。
--   * 上线顺序：① 本迁移（只加表，网关行为不变）→ ② 部署新版网关与两个前端。
--     顺序反了会让策略/拨测查询因表不存在报错，必须迁移先行。
--   * 拨测请求绝不写 usage_logs、不扣客户点数、不进账本；它只更新本表，
--     由 internal/routing/probe.go 显式构造请求，不经过 proxy 的计费链路。
BEGIN;

-- 单行配置表：后台「模型路由 / auto 智能路由」卡片可写，5s 内随路由缓存生效。
CREATE TABLE IF NOT EXISTS auto_route_config (
    id                     BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    strategy               TEXT        NOT NULL DEFAULT 'quality_cost',
    probe_enabled          BOOLEAN     NOT NULL DEFAULT true,
    probe_interval_seconds INT         NOT NULL DEFAULT 300,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO auto_route_config(id) VALUES (TRUE) ON CONFLICT (id) DO NOTHING;

COMMENT ON TABLE auto_route_config IS
    'auto 智能路由单行配置：strategy=quality_speed(效果+速度) / quality_cost(效果+费用)；probe_enabled 与 probe_interval_seconds 控制路由定时拨测。后台可配置，随网关路由缓存刷新生效，无需重启。';
COMMENT ON COLUMN auto_route_config.strategy IS
    '智能调度策略（internal/autostrategy）：quality_speed 效果+速度、quality_cost 效果+费用。默认 quality_cost，与旧版「最便宜优先」行为衔接。';

-- 每条路由一行拨测结果。quality_score 是近期成功率的平滑值（0–100），
-- avg_latency_ms 是近期延迟的平滑值；speed_score 不落库，它要在候选池内
-- 相对归一化后才有意义，由 internal/autostrategy 在读取侧计算。
CREATE TABLE IF NOT EXISTS route_probe_results (
    route_id       TEXT        PRIMARY KEY,
    model_alias    TEXT        NOT NULL,
    provider_id    TEXT        NOT NULL,
    model          TEXT        NOT NULL,
    quality_score  INT         NOT NULL DEFAULT 0,
    avg_latency_ms INT         NOT NULL DEFAULT 0,
    avg_ttft_ms    INT         NOT NULL DEFAULT 0,
    sample_count   INT         NOT NULL DEFAULT 0,
    last_ok        BOOLEAN     NOT NULL DEFAULT false,
    last_status    INT         NOT NULL DEFAULT 0,
    last_error     TEXT        NOT NULL DEFAULT '',
    checked_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_route_probe_alias ON route_probe_results(model_alias, checked_at DESC);

COMMENT ON TABLE route_probe_results IS
    '路由定时拨测结果（internal/routing/probe.go）。每行对应一条 routing_rules：效果分=近期拨测成功率平滑值、avg_latency_ms=近期延迟平滑值。只做能力评分，不写 usage_logs、不扣点、不进账本。';

COMMIT;
