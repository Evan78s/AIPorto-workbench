-- Aiporto 智港：把「能力端点」从对话端点里独立出来，支持生图 / 生视频。
--
-- 背景：火山方舟 Agent Plan 的图片生成、视频生成不是 /chat/completions，
-- 而是版本化 Base URL 之后的独立路径：
--   SDK 专属 Base URL   https://ark.cn-beijing.volces.com/api/plan/v3
--   图片生成             POST /images/generations
--   创建视频生成任务     POST /contents/generations/tasks
--   查询 / 取消任务      GET|DELETE /contents/generations/tasks/{id}
-- 按量端点 https://ark.cn-beijing.volces.com/api/v3 的后半段路径完全相同，
-- 因此「版本根」放 upstream_providers.base_url，「能力路径模板」放本迁移加的列，
-- 两层正交：切套餐 / 按量只改 base_url 与 Key，路径模板一行都不用动。
--
-- 幂等与灰度纪律（沿用 011 / 012 / 013）：
--   * ADD COLUMN IF NOT EXISTS，update.sh 每次重跑迁移都安全。
--   * 不做任何 UPDATE 回填：存量行默认 capability='chat'，行为完全不变。
--   * 不改 routesSQL 的 SELECT 列数与 Scan 顺序；能力端点由独立轻量 SQL 解析，
--     计费与鉴权链路按 capability 分流，绝不复用 chat 的 token 预扣 / 结算。
--   * 上线顺序：① 本迁移（只加列，网关行为不变）→ ② 部署新版网关与两个前端。
--     顺序反了会让能力端点查询因列不存在报错，必须迁移先行。
BEGIN;

ALTER TABLE routing_rules
    ADD COLUMN IF NOT EXISTS capability       TEXT   NOT NULL DEFAULT 'chat',
    ADD COLUMN IF NOT EXISTS endpoint_path    TEXT,
    ADD COLUMN IF NOT EXISTS credits_per_call BIGINT NOT NULL DEFAULT 0;

COMMENT ON COLUMN routing_rules.capability IS
    '能力类型（internal/capability）：chat 对话、image_generation 图片生成、video_generation 视频生成。决定走哪个网关端点、哪套计费与是否参与 auto / 拨测；默认 chat 让存量路由行为不变。';
COMMENT ON COLUMN routing_rules.endpoint_path IS
    '上游能力端点路径模板，相对 upstream_providers.base_url，以 / 开头（如 /images/generations、/contents/generations/tasks、/contents/generations/tasks/{id}）。NULL / 空表示用 internal/capability 内置模板；严禁填完整 URL 或把完整端点塞进 base_url。';
COMMENT ON COLUMN routing_rules.credits_per_call IS
    '按次扣点数，仅非 chat 能力使用（生图 / 创建视频任务时扣，查询与取消不扣）。0 表示运营尚未配置，网关拒绝调用而不是兜底白送；与 model_pricing 的 token 倍率完全无关。';

COMMIT;
