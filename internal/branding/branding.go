// Package branding 集中管理对外展示的品牌标识。
//
// 用户端看到的模型名与厂商名都是白标别名：模型名做了 alias → 真实模型映射，
// 厂商编号同样映射成统一的品牌别名，不向客户暴露 deepseek / ark / zhipu 等
// 上游通道信息。运营后台仍返回 upstream_providers.code 供排障，不受本包影响。
package branding

// ProviderName 是用户端「厂商」字段统一显示的名称。
// 用户端接口 /api/user/models 的 provider 与网关 GET /v1/models 的 owned_by
// 都取此常量，保证页面与 OpenAI 兼容客户端看到的品牌一致。
const ProviderName = "Aiporto 智港"
