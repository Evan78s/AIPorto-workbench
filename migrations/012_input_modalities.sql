-- Aiporto 智港：模型支持的输入模态（多值能力集合）。
--
-- 需求：运营会上架能力分档的多模态模型，有的支持 视频/图片/音频/文本，
-- 有的只支持 文本/图片。单一 model_kind（主用途 / 场景）表达不了组合，
-- 因此加一个多值列，由运营在「模型路由」配置，网关 auto 用它做
-- 「请求所需模态 ⊆ 模型能力」的覆盖匹配，在满足者里挑最便宜的别名。
--
-- 幂等与灰度（沿用 011 的纪律）：
--   * ADD COLUMN IF NOT EXISTS + DEFAULT '{text}'：migrate-all.sh / update.sh
--     每次升级重跑全部迁移都安全；存量路由自动按「仅支持文本」处理，
--     与当前全文本模型清单一致，不改变现有 auto 行为。
--   * 不做任何 UPDATE 回填：不碰额度、订单、用量、计费周期，也不改 Redis 计数器。
--   * 不设 CHECK 约束：合法性由 internal/modality.NormalizeSet 在写入时校验，
--     展示侧与读取侧同样兜底为 {text}。
--   * 上线顺序：① 跑本迁移（只加列，网关行为不变）→ ② 部署新版网关与两个前端。
--     顺序反了会让 auto 的模态查询因列不存在报错，必须迁移先行。
--   * 不改 routesSQL 计费热路径：模态由 internal/routing.ModelModalities
--     独立轻量查询，随路由缓存同 TTL 刷新，不给每次请求加数据库查询。
BEGIN;

ALTER TABLE routing_rules
    ADD COLUMN IF NOT EXISTS input_modalities TEXT[] NOT NULL DEFAULT '{text}';

COMMENT ON COLUMN routing_rules.input_modalities IS
    '模型支持的输入模态集合（internal/modality）：text 文本 / image 图片 / audio 音频 / video 视频。默认 {text}。由运营在模型路由页配置，网关 auto 按「请求所需模态 ⊆ 本集合」做覆盖匹配；与 model_kind（主用途）正交，不参与鉴权与点数计费。';

COMMIT;
