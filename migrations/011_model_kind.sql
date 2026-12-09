-- Aiporto 智港：模型功能性质（文本 / 图片 / 视频 …）。
--
-- 需求：用户端「可用模型」要说明每个模型是文本、图片、视频还是其他能力。
-- 这类信息在价格表、上游通道里都不存在，只能由运营在「模型路由」配置时指定，
-- 因此给 routing_rules 加一列，由后台 /api/admin/routes 读写，
-- /api/user/models 与 GET /v1/models 同源下发（标签文案见 internal/modelkind）。
--
-- 幂等与灰度（关键）：
--   * ADD COLUMN IF NOT EXISTS + DEFAULT 'text'：migrate-all.sh / update.sh 每次升级
--     重跑全部迁移都安全；存量路由自动按「文本对话」展示，与当前全文本模型清单一致。
--   * 不做任何 UPDATE 回填：不碰额度、订单、用量、计费周期，也不改 Redis 计数器。
--   * 上线顺序：① 跑本迁移（只加列，网关行为不变）→ ② 部署新版网关与两个前端。
--     顺序反了会让 /api/user/models 因列不存在报 500，必须迁移先行。
--   * 不设 CHECK 约束：避免存量脏数据在重跑迁移时整体失败，合法性由
--     internal/modelkind.IsValid 在写入时校验，展示侧 Normalize 兜底为 text。
BEGIN;

ALTER TABLE routing_rules
    ADD COLUMN IF NOT EXISTS model_kind TEXT NOT NULL DEFAULT 'text';

COMMENT ON COLUMN routing_rules.model_kind IS
    '模型功能性质代码（internal/modelkind）：text 文本对话 / vision 图片理解 / image 图片生成 / video 视频生成 / audio 语音 / embedding 向量嵌入 / other 其他。由运营在模型路由页配置，用户端仅展示标签与说明，不暴露厂商信息。';

COMMIT;
