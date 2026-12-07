// 用户端白标：模型名已做别名映射，厂商名同样映射为统一品牌别名。
// 后端 /api/user/models 返回的 provider 已是该值；此处再做一层前端兜底，
// 保证即使后端仍是旧版本，用户端页面也不会暴露上游真实厂商编号。
export const DISPLAY_PROVIDER = 'Aiporto 智港'
