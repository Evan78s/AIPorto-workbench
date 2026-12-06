// Package billing 提供订阅「当前生效套餐」的统一 SQL 表达式。
// 网关鉴权（internal/auth）与用户端展示（internal/userapi）必须读同一个
// plan_id，否则降级到下个周期生效之后，硬闸已按低档额度拦截，页面却还
// 显示高档套餐与高档额度。
package billing

// EffectivePlanIDExpr 返回当前时刻真正生效的 plan_id。
//
// 降级：写 subscriptions.pending_plan_id + pending_effective_at，到期前仍
// 用 s.plan_id，到期后自动切到低档；升级 / 新购会清空 pending 字段并直接
// 改 s.plan_id，所以 CASE 自然落回 s.plan_id。
//
// 用法：JOIN plans p ON p.id = <表达式>，表达式里引用订阅表别名 s。
// 该表达式只依赖 subscriptions 的列，不引入额外表，auth 与 userapi 都能用。
const EffectivePlanIDExpr = `COALESCE(
    CASE WHEN s.pending_plan_id IS NOT NULL
          AND s.pending_effective_at IS NOT NULL
          AND now() >= s.pending_effective_at
         THEN s.pending_plan_id END,
    s.plan_id)`
