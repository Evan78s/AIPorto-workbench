import { Fragment, useState } from 'react'
import { adminAPI, formatNumber } from '../api'
import { useFetch } from '../components/useFetch'
import ArkPricingGuide from './ArkPricingGuide'

// 火山方舟「按量计费 /api/v3」官方模型价格页。与 Agent Plan 套餐通道按 AFP
// 抵扣折算出来的内部测算价不是同一口径，两者相差可达 20 倍以上。
const ARK_OFFICIAL_PRICING_URL = 'https://docs.volcengine.com/docs/ark/model-pricing?lang=zh'
// 2026-12-28 复核的静态快照，单位 元/M token。统一取高峰时段 / 最高输入长度分段 /
// 缓存未命中的贵列，与上方表单「取忙时 / 最高档 / 缓存未命中」的填法一致。
// 与 PRICING-CONFIG.csv 里「方舟按量 /api/v3」组同源（内置参考库由该 CSV 生成）。
// 只列官方页明确给出、且能对上仓库路由真实模型名的型号；上游调价以官方页为准。
const ARK_PAYG_REFERENCE = [
  { model: 'doubao-seed-2.0-mini', official: 'Doubao-Seed-2.0-mini · 输入 (128,256] K', input: 0.80, output: 8.00 },
  { model: 'doubao-seed-2.0-lite', official: 'Doubao-Seed-2.0-lite · 输入 (128,256] K', input: 1.80, output: 10.80 },
  { model: 'doubao-seed-2.0-pro', official: 'Doubao-Seed-2.0-pro · 输入 (128,256] K', input: 9.60, output: 48.00 },
  { model: 'doubao-seed-2.1-lite', official: 'Doubao-Seed-2.1-lite · 输入 [0,1024] K', input: 0.80, output: 2.70 },
  { model: 'doubao-seed-2.1-turbo', official: 'Doubao-Seed-2.1-turbo · 输入 [0,256] K', input: 3.00, output: 15.00 },
  { model: 'doubao-seed-2.1-pro', official: 'Doubao-Seed-2.1-pro · 输入 [0,1024] K', input: 6.00, output: 30.00 },
  { model: 'doubao-seed-2.2-turbo', official: 'Doubao-Seed-2.2-turbo · 输入 [0,1024] K', input: 3.00, output: 15.00 },
  { model: 'coze-2.2-turbo', official: 'Coze-2.2-turbo · 输入 [0,1024] K', input: 3.00, output: 15.00 },
  { model: 'doubao-seed-evolving', official: 'Doubao-Seed-Evolving · 输入 [0,1024] K', input: 3.00, output: 15.00 },
  { model: 'doubao-seed-character', official: 'Doubao-Seed-Character · 输入 (32,128] K', input: 1.20, output: 6.00 },
  { model: 'doubao-seed-translation', official: 'Doubao-Seed-Translation', input: 1.20, output: 3.60 },
  { model: 'glm-5.2', official: 'GLM-5.2', input: 8.00, output: 28.00 },
  { model: 'glm-5.3-flash', official: 'GLM-5.3-Flash', input: 0.80, output: 2.80 },
  { model: 'glm-5.4', official: 'GLM-5.4', input: 8.00, output: 28.00 },
  { model: 'kimi-k3.1-pro', official: 'Kimi-K3.1-Pro', input: 13.00, output: 68.00 },
  { model: 'deepseek-v4-flash', official: 'DeepSeek-V4-Flash 正式版', input: 3.00, output: 9.00 },
  { model: 'deepseek-v4.1-flash', official: 'DeepSeek-V4.1-Flash · 高峰时段', input: 2.00, output: 8.00 },
  { model: 'deepseek-v4.1-flash-economy', official: 'DeepSeek-V4.1-Flash 经济版 · 高峰时段', input: 1.60, output: 6.40 },
  { model: 'deepseek-v4-pro', official: 'DeepSeek-V4-Pro 正式版', input: 9.00, output: 27.00 },
]

// 客户价 = 官方按量原价 × 对外系数 k（后端 .env 的 PRICING_CUSTOMER_COEFFICIENT，默认 0.9）。
// 输入 / 输出各一个倍率；两列任一为 NULL 时网关回退旧「单倍率 × 全部 token」口径。
// 旧单倍率留空：由后端收敛到兜底倍率，而不是危险的默认 1 倍。
const emptyPrice = {
  model: '', input_price_per_1m: '', output_price_per_1m: '',
  credit_multiplier: '', input_multiplier: '', output_multiplier: '', currency: 'CNY',
}
const DAILY_DIVISOR = 20
const dailyOf = (monthly) => Math.max(1, Math.floor(Number(monthly || 0) / DAILY_DIVISOR))

const emptyPlan = {
  code: '', name: '', monthly_token_limit: 1000000, rpm_limit: 60,
  concurrency_limit: 4, price_per_month: '', currency: 'CNY',
}

export default function Plans() {
  const plans = useFetch(() => adminAPI.get('/admin/plans'), [])
  const pricing = useFetch(() => adminAPI.get('/admin/pricing'), [])
  const fallback = useFetch(() => adminAPI.get('/admin/pricing-fallback'), [])
  const fbMult = Number(fallback.data?.effective_multiplier || 80)
  const baseCost = Number(fallback.data?.base_cost_per_1m || 0.8)
  const fbPrice = Number(fallback.data?.fallback_price_per_1m || fbMult * baseCost)
  const customerK = Number(fallback.data?.customer_coefficient || 0.9)
  const [price, setPrice] = useState(emptyPrice)
  const [plan, setPlan] = useState(emptyPlan)
  const [msg, setMsg] = useState('')
  const [planMsg, setPlanMsg] = useState('')
  const [savedPlan, setSavedPlan] = useState('')
  const [editingPlan, setEditingPlan] = useState(null)
  const [editingPrice, setEditingPrice] = useState(null)
  const [applying, setApplying] = useState(false)
  // 「模型路由 · 参考价提取」：后端按真实模型名把路由、内置参考库、已配置价格对齐后一次返回。
  const routeModels = useFetch(() => adminAPI.get('/admin/pricing/route-models'), [])
  const [routeMsg, setRouteMsg] = useState('')
  const [extracting, setExtracting] = useState(false)

  // 「通道厂商」就是模型路由里配置的上游通道编号（upstream_providers.code），
  // 直接复用 /admin/pricing/route-models 已有的 providers 字段，不新增表、不按模型名推断。
  // 三个价格表都从这里取值；没有对应路由的价格行显示「—」（如无路由的孤儿价格行）。
  const channelProviderMap = new Map(
    (routeModels.data || []).map((r) => [r.model, r.providers || []])
  )
  const channelOf = (model) => {
    const list = channelProviderMap.get(model) || []
    return list.length ? list.join(', ') : '—'
  }

  const fmt2 = (v) => Number(v || 0).toFixed(2)
  const fmt6 = (v) => Number(v || 0).toFixed(6)

  // 与后端 suggestedSplitMultipliers 同口径：round(单价 × k, 6)。
  const suggestedSplit = (i, o) => [
    Math.round(Number(i) * customerK * 1e6) / 1e6,
    Math.round(Number(o) * customerK * 1e6) / 1e6,
  ]

  // 组装一次价格保存请求。两个分开计费倍率必须成对：都留空表示显式回退旧口径，
  // 只填一个直接拦下，避免页面与网关口径不一致。
  function pricePayload(p) {
    const mi = Number(p.input_multiplier)
    const mo = Number(p.output_multiplier)
    const hasIn = Number.isFinite(mi) && mi > 0
    const hasOut = Number.isFinite(mo) && mo > 0
    if (hasIn !== hasOut) throw new Error('输入倍率与输出倍率必须成对填写，或同时留空回退旧口径')
    return {
      model: p.model,
      input_price_per_1m: Number(p.input_price_per_1m),
      output_price_per_1m: Number(p.output_price_per_1m),
      credit_multiplier: Number(p.credit_multiplier) || 0,
      currency: p.currency || 'CNY',
      ...(hasIn ? { input_multiplier: mi, output_multiplier: mo } : { clear_split: true }),
    }
  }

  async function savePrice(e) {
    e.preventDefault()
    setMsg('')
    try {
      await adminAPI.put('/admin/pricing', pricePayload(price))
      setPrice(emptyPrice)
      setEditingPrice(null)
      pricing.reload()
      routeModels.reload()
      setMsg('✓ 模型价格已保存')
    } catch (err) { setMsg(err.message) }
  }

  // 把所有模型的客户价按「官方按量原价 × k」重算一遍；旧单倍率同时按 W/0.8 更新，
  // 作为两列被清空时的兜底，不会出现「回退后突然按 1 倍扣点」。
  async function applySuggested() {
    setMsg('')
    setApplying(true)
    try {
      const rows = pricing.data || []
      await Promise.all(rows.map((p) => adminAPI.put('/admin/pricing', {
        model: p.model,
        input_price_per_1m: Number(p.input_price_per_1m),
        output_price_per_1m: Number(p.output_price_per_1m),
        credit_multiplier: Number(p.suggested_multiplier) || Number(p.credit_multiplier) || 0,
        input_multiplier: Number(p.suggested_input_multiplier),
        output_multiplier: Number(p.suggested_output_multiplier),
        currency: p.currency || 'CNY',
      })))
      pricing.reload()
      setMsg(`✓ 已按官方按量原价 × ${customerK} 重算全部模型的输入 / 输出倍率`)
    } catch (err) { setMsg(err.message) } finally { setApplying(false) }
  }

  // 把内置参考库的上游原价与建议倍率填进上方表单，由运营核对后再保存。
  function fillFromRoute(row) {
    const ref = row.reference
    if (!ref) { setRouteMsg('该模型不在内置参考库，请在上方表单手工填写价格'); return }
    setEditingPrice(null)
    setPrice({
      model: row.model,
      input_price_per_1m: String(ref.input_price_per_1m),
      output_price_per_1m: String(ref.output_price_per_1m),
      credit_multiplier: String(row.suggested_multiplier),
      input_multiplier: String(row.suggested_input_multiplier || 0),
      output_multiplier: String(row.suggested_output_multiplier || 0),
      currency: 'CNY',
    })
    setMsg('')
    setRouteMsg(`已把 ${row.model} 的参考价填入上方表单，核对后点「保存价格」`)
    document.getElementById('price-form')?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }

  // 方舟按量官方价速查 → 只填入表单、不写库，由运营核对真实模型名后保存。
  function fillOfficial(row) {
    const [mi, mo] = suggestedSplit(row.input, row.output)
    setEditingPrice(null)
    setPrice({
      model: row.model,
      input_price_per_1m: String(row.input),
      output_price_per_1m: String(row.output),
      credit_multiplier: String(Math.round(Math.max(1.25 * row.input, row.output) / baseCost * 1e6) / 1e6),
      input_multiplier: String(mi),
      output_multiplier: String(mo),
      currency: 'CNY',
    })
    setMsg('')
    setRouteMsg(`已把 ${row.model} 的方舟按量官方价填入上方表单，核对真实模型名后点「保存价格」`)
    document.getElementById('price-form')?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }

  // 单模型快捷保存：直接用内置参考库的上游原价 + 建议倍率写入价格表。
  async function saveFromRoute(row) {
    const ref = row.reference
    if (!ref) { setRouteMsg('该模型不在内置参考库，请用上方表单手工填写'); return }
    setRouteMsg('')
    try {
      await adminAPI.put('/admin/pricing', {
        model: row.model,
        input_price_per_1m: ref.input_price_per_1m,
        output_price_per_1m: ref.output_price_per_1m,
        credit_multiplier: row.suggested_multiplier,
        input_multiplier: row.suggested_input_multiplier,
        output_multiplier: row.suggested_output_multiplier,
        currency: 'CNY',
      })
      pricing.reload()
      routeModels.reload()
      setRouteMsg(`✓ 已按内置参考库保存 ${row.model}：输入 ${fmt6(row.suggested_input_multiplier)} / 输出 ${fmt6(row.suggested_output_multiplier)}`)
    } catch (err) { setRouteMsg(err.message) }
  }

  // 一键提取：只处理「尚未配置」的路由模型，已配置的不覆盖，仅测算/超高价模型跳过。
  async function extractAllFromCatalog() {
    const rows = routeModels.data || []
    const pending = rows.filter((r) => !r.configured && r.reference && r.reference.production)
    if (!pending.length) {
      setRouteMsg('没有需要提取的模型：路由模型都已配置价格，或参考库中没有可匹配的生产价格。')
      return
    }
    if (!window.confirm(
      `将按内置参考库（PRICING-CONFIG.csv）为 ${pending.length} 个尚未配置的路由模型保存上游原价，\n` +
      `并按官方原价 × ${customerK} 生成输入 / 输出倍率（旧单倍率按 W/0.8 保留作兜底）。\n` +
      '已配置的价格不会被覆盖；方舟 AFP 仅测算与 qwen-deep-research 会跳过。\n确认继续？'
    )) return
    setExtracting(true)
    setRouteMsg('')
    try {
      const res = await adminAPI.post('/admin/pricing/bulk', {})
      pricing.reload()
      routeModels.reload()
      const reasons = (res.skipped_reasons || []).slice(0, 3).map((x) => `${x.model}：${x.reason}`).join('；')
      setRouteMsg(`✓ 一键提取完成：保存 ${res.saved} 个，跳过 ${res.skipped} 个${reasons ? `（${reasons}${res.skipped > 3 ? ' 等' : ''}）` : ''}`)
    } catch (err) { setRouteMsg(err.message) } finally { setExtracting(false) }
  }

  async function savePlanEdit(e) {
    e.preventDefault()
    setPlanMsg('')
    try {
      await adminAPI.put(`/admin/plans/${editingPlan.id}`, {
        name: editingPlan.name,
        monthly_token_limit: Number(editingPlan.monthly_token_limit),
        rpm_limit: Number(editingPlan.rpm_limit),
        concurrency_limit: Number(editingPlan.concurrency_limit),
        price_per_month: Number(editingPlan.price_per_month),
      })
      setEditingPlan(null)
      plans.reload()
    } catch (err) { setPlanMsg(err.message) }
  }

  async function removePlan(id, code) {
    if (!window.confirm(`确认删除套餐 ${code}？已被订阅或订单引用的套餐不能删除。`)) return
    setPlanMsg('')
    try {
      await adminAPI.delete(`/admin/plans/${id}`)
      plans.reload()
    } catch (err) { setPlanMsg(err.message) }
  }

  async function removePrice(id, model) {
    if (!window.confirm(`确认删除模型 ${model} 的价格配置？\n删除后该模型不会免费：将自动按兜底倍率 ${fbMult.toFixed(4)} 扣点，成本按 ${fbPrice.toFixed(2)} 元/百万 token 记账。\n若不想让客户继续用，请同时下架对应路由。`)) return
    try {
      await adminAPI.delete(`/admin/pricing/${id}`)
      pricing.reload()
      routeModels.reload()
    } catch (err) { setMsg(err.message) }
  }

  async function savePlan(e) {
    e.preventDefault()
    setPlanMsg('')
    try {
      await adminAPI.post('/admin/plans', {
        code: plan.code.trim(),
        name: plan.name.trim(),
        monthly_token_limit: Number(plan.monthly_token_limit),
        rpm_limit: Number(plan.rpm_limit),
        concurrency_limit: Number(plan.concurrency_limit),
        price_per_month: Number(plan.price_per_month),
      })
      setSavedPlan(plan.code.trim())
      setPlan(emptyPlan)
      plans.reload()
    } catch (err) { setPlanMsg(err.message) }
  }

  const priceOk = msg.startsWith('✓')
  const paygRouteRows = (routeModels.data || []).filter(
    (r) => r.channel_kind === 'payg' || r.channel_kind === 'mixed')

  return (
    <>
      <h1>套餐与价格</h1>
      {plans.error && <div className="error">{plans.error}</div>}
      {msg && <div className={priceOk ? 'badge ok' : 'error'}>{msg}</div>}
      <div className="notice" style={{ marginBottom: 16 }}>
        <strong>点数制说明：</strong>套餐额度单位是「点数」，1 元 = 100 万点。
        当前客户价 = <strong>官方按量原价 × {customerK}</strong>，输入 / 输出分开计费：
        本次扣点 = 输入 token × <strong>输入倍率</strong> + 输出 token × <strong>输出倍率</strong>。
        例如 deepseek-flash 官方价 2 / 8，客户价倍率就是 {fmt6(2 * customerK)} / {fmt6(8 * customerK)}。
        价格表里还保留一列<strong>旧单倍率</strong>（W/0.8），只在新的两列任一为空时兜底，也是回滚开关。
        月度点数用尽由网关直接返回 429。
      </div>
      <div className="notice" style={{ marginBottom: 16, borderLeft: '3px solid #dc2626', lineHeight: 1.8 }}>
        <strong>按量通道要注意：</strong>客户价按官方原价的 {customerK} 倍卖，若流量落到<strong>按量计费端点</strong>，
        上游成本就是官方原价，这部分毛利约 <strong>-{Math.round((1 - customerK) * 100)}%</strong>（缓存创建按输入价 125% 计费时更差）；
        只有走 Agent/Coding Plan 订阅套餐时，AFP 折算成本约为官方价的 3%–8%，才有约 93% 毛利。
        系统在下方路由表与 <code>bash scripts/apply-pricing.sh --verify</code> ⑦ 里<strong>只提示、不自动改价</strong>：
        请对按量通道的模型手工把输入 / 输出倍率调到 ≥ 官方单价（建议输入 ×1.25），或把这些流量改走订阅套餐。
      </div>
      <div className="card">
        <h2>新增可售套餐</h2>
        <p className="muted">下面每个字段的含义都写在标题下方。照着示例填即可，填完点「新增套餐」。</p>
        <form onSubmit={savePlan} className="plan-form">
          <label className="field">
            <span className="field-label">套餐 code <em>必填</em></span>
            <span className="field-hint">唯一编号，只能用英文小写、数字和连字符</span>
            <input placeholder="例如：pro-monthly" value={plan.code} onChange={(e) => setPlan({ ...plan, code: e.target.value })} required />
          </label>
          <label className="field">
            <span className="field-label">套餐名称 <em>必填</em></span>
            <span className="field-hint">用户在购买页看到的名字</span>
            <input placeholder="例如：专业版" value={plan.name} onChange={(e) => setPlan({ ...plan, name: e.target.value })} required />
          </label>
          <label className="field">
            <span className="field-label">每月点数额度 <em>必填</em></span>
            <span className="field-hint">一个计费周期内累计可消耗的点数，用完后网关返回 429，周期结束自动重置（新购 / 升级从支付日算起，存量套餐仍为次月 1 号）</span>
            <input type="number" min="1" value={plan.monthly_token_limit} onChange={(e) => setPlan({ ...plan, monthly_token_limit: e.target.value })} required />
            <span className="field-example">示例 50000000 = 5000 万点</span>
          </label>
          <label className="field">
            <span className="field-label">RPM（每分钟请求数）<em>必填</em></span>
            <span className="field-hint">同一用户每分钟最多发多少次请求，超了会返回 429</span>
            <input type="number" min="1" value={plan.rpm_limit} onChange={(e) => setPlan({ ...plan, rpm_limit: e.target.value })} required />
            <span className="field-example">示例 60 = 每秒 1 次</span>
          </label>
          <label className="field">
            <span className="field-label">并发数 <em>必填</em></span>
            <span className="field-hint">同一用户同时进行的请求上限，流式对话会占用</span>
            <input type="number" min="1" value={plan.concurrency_limit} onChange={(e) => setPlan({ ...plan, concurrency_limit: e.target.value })} required />
            <span className="field-example">示例 4 = 最多同时 4 路</span>
          </label>
          <label className="field">
            <span className="field-label">每日点数额度 <em>自动</em></span>
            <span className="field-hint">= 每月点数额度 ÷ {DAILY_DIVISOR}，由后端派生，无需填写；单日最多消耗月额度的 5%，防止一天把月额度耗光，每天零点重置</span>
            <input type="text" readOnly value={`${dailyOf(plan.monthly_token_limit).toLocaleString()} 点`} />
            <span className="field-example">示例 月 5000 万点 → 日 250 万点</span>
          </label>
          <label className="field">
            <span className="field-label">月费（元）<em>必填</em></span>
            <span className="field-hint">用户每月支付的价格，必须大于 0 才会显示在购买页</span>
            <input type="number" step="0.01" min="0.01" placeholder="例如：99" value={plan.price_per_month} onChange={(e) => setPlan({ ...plan, price_per_month: e.target.value })} required />
            <span className="field-example">示例 99 = 每月 99 元</span>
          </label>
          <div className="field field-action">
            <button type="submit">新增套餐</button>
          </div>
        </form>
        <div className="notice" style={{ marginTop: 14, marginBottom: 0 }}>
          <strong>重要：</strong>月费必须大于 0，否则套餐不会出现在用户端购买页。同一个 code 重复提交会更新已有套餐，不会重复创建。
          客户价改成 0.9 倍后同样的点数能换到更多 token，请核对一次额度与月费是否匹配。
        </div>
        {planMsg && <p className="error">{planMsg}</p>}
        {savedPlan && <p className="badge ok">套餐「{savedPlan}」已上架，用户端刷新后可见</p>}
      </div>
      <div className="card table-wrap">
        <h2>套餐列表</h2>
        <table>
          <thead><tr><th>code</th><th>名称</th><th>月点数</th><th>RPM</th><th>并发</th><th>日点数</th><th>月费</th><th>操作</th></tr></thead>
          <tbody>
            {(plans.data || []).map((p) => (
              <tr key={p.id}>
                <td><code>{p.code}</code></td><td>{p.name}</td><td>{formatNumber(p.monthly_token_limit)}</td>
                <td>{p.rpm_limit}</td><td>{p.concurrency_limit}</td><td>{formatNumber(p.daily_token_limit)}</td>
                <td>{p.price_per_month} {p.currency}</td>
                <td>
                  <button className="secondary" onClick={() => setEditingPlan({ ...p })}>编辑</button>{' '}
                  <button className="secondary" onClick={() => removePlan(p.id, p.code)}>删除</button>
                </td>
              </tr>
            ))}
            {plans.data && plans.data.length === 0 && <tr><td colSpan="8" className="empty">暂无套餐</td></tr>}
          </tbody>
        </table>
      </div>

      {editingPlan && (
        <div className="card">
          <h2>编辑套餐 · <code>{editingPlan.code}</code></h2>
          <form onSubmit={savePlanEdit} className="plan-form">
            <label className="field"><span className="field-label">套餐名称</span>
              <input value={editingPlan.name} onChange={(e) => setEditingPlan({ ...editingPlan, name: e.target.value })} required /></label>
            <label className="field"><span className="field-label">每月点数额度</span>
              <input type="number" min="1" value={editingPlan.monthly_token_limit} onChange={(e) => setEditingPlan({ ...editingPlan, monthly_token_limit: e.target.value })} required /></label>
            <label className="field"><span className="field-label">RPM</span>
              <input type="number" min="1" value={editingPlan.rpm_limit} onChange={(e) => setEditingPlan({ ...editingPlan, rpm_limit: e.target.value })} required /></label>
            <label className="field"><span className="field-label">并发数</span>
              <input type="number" min="1" value={editingPlan.concurrency_limit} onChange={(e) => setEditingPlan({ ...editingPlan, concurrency_limit: e.target.value })} required /></label>
            <label className="field"><span className="field-label">每日点数额度（自动 = 月点数 ÷ {DAILY_DIVISOR}）</span>
              <input type="text" readOnly value={`${dailyOf(editingPlan.monthly_token_limit).toLocaleString()} 点`} /></label>
            <label className="field"><span className="field-label">月费（元）</span>
              <input type="number" step="0.01" min="0" value={editingPlan.price_per_month} onChange={(e) => setEditingPlan({ ...editingPlan, price_per_month: e.target.value })} required />
              <span className="field-hint">填 0 会从用户购买页下架（下架比删除更安全）</span></label>
            <div className="field field-action">
              <button type="submit">保存</button>
              <button type="button" className="secondary" onClick={() => setEditingPlan(null)}>取消</button>
            </div>
          </form>
        </div>
      )}
      <div className="card">
        <h2>模型价格与点数倍率（每百万 token）</h2>
        <p className="muted">
          价格用于计算「用量看板」的成本与余额扣减，<strong>写入调用时即固化快照</strong>，之后改价不会重算历史账单。
          模型名必须是路由里的<strong>真实模型名</strong>（usage_logs.model_resolved），不是别名；填别名不会报错，只会静默匹配不上。
          <strong>输入 / 输出倍率</strong>是客户价，按 <code>官方按量单价 × {customerK}</code> 填写（与下方「建议」列一致），两列必须成对；
          <strong>同时留空 = 回退旧单倍率口径</strong>。
          <strong>旧单倍率</strong>按 <code>max(1.25 × 输入单价, 输出单价) ÷ {baseCost}</code> 保留，作为兜底与回滚开关，不要留成 1。
        </p>
        {fallback.error ? (
          <p className="muted">兜底配置读取失败：{fallback.error}。网关侧仍会按 .env 的兜底倍率扣点，请确认网关已升级。</p>
        ) : (
          <p className="muted" style={{ borderLeft: '3px solid #d97706', paddingLeft: 12, lineHeight: 1.8 }}>
            <strong>未配价格兜底（已生效）：</strong>凡是路由已放行、但这里没有价格行的模型（含删除价格后），
            一律按 <strong>{fbMult.toFixed(4)} 倍</strong>扣点，并按 <strong>{fbPrice.toFixed(2)} 元/百万 token</strong> 记成本，
            <strong>不会免费、也不会把成本记成 0</strong>。
            生效倍率 = max(配置下限 {Number(fallback.data?.configured_minimum || 80).toFixed(4)}，
            三类倍率中的最大值 {Number(fallback.data?.max_configured_multiplier || 0).toFixed(4)})。
            可在服务器 .env 用 <code>PRICING_FALLBACK_MULTIPLIER</code> / <code>PRICING_BASE_COST_PER_1M</code> /
            <code>PRICING_CUSTOMER_COEFFICIENT</code> 调整，改后重启网关生效。
          </p>
        )}
        <form id="price-form" onSubmit={savePrice} className="plan-form">
          <label className="field">
            <span className="field-label">真实模型名 <em>必填</em></span>
            <span className="field-hint">路由规则里的 model（model_resolved），不是客户看到的别名</span>
            <input placeholder="例如：deepseek-flash" value={price.model} onChange={(e) => setPrice({ ...price, model: e.target.value })} readOnly={!!editingPrice} required />
            <span className="field-example">填别名不会报错，但会静默匹配不上、走兜底倍率</span>
          </label>
          <label className="field">
            <span className="field-label">输入单价（元 / 百万 token）<em>必填</em></span>
            <span className="field-hint">上游按量成本原价，取忙时 / 最高档 / 缓存未命中</span>
            <input type="number" step="0.000001" placeholder="例如：2.00" value={price.input_price_per_1m} onChange={(e) => setPrice({ ...price, input_price_per_1m: e.target.value })} required />
            <span className="field-example">示例 2.00</span>
          </label>
          <label className="field">
            <span className="field-label">输出单价（元 / 百万 token）<em>必填</em></span>
            <span className="field-hint">含思维链的思考模式输出价，取贵列</span>
            <input type="number" step="0.000001" placeholder="例如：8.00" value={price.output_price_per_1m} onChange={(e) => setPrice({ ...price, output_price_per_1m: e.target.value })} required />
            <span className="field-example">示例 8.00</span>
          </label>
          <label className="field">
            <span className="field-label">输入倍率（客户价）<em>建议</em></span>
            <span className="field-hint">每 1 个输入 token 扣多少点 = 输入单价 × {customerK}</span>
            <input type="number" step="0.000001" min="0.000001" placeholder="留空则回退旧口径" value={price.input_multiplier} onChange={(e) => setPrice({ ...price, input_multiplier: e.target.value })} />
            <span className="field-example">示例 2.00 × {customerK} = {fmt6(2 * customerK)}</span>
          </label>
          <label className="field">
            <span className="field-label">输出倍率（客户价）<em>建议</em></span>
            <span className="field-hint">每 1 个输出 token 扣多少点 = 输出单价 × {customerK}</span>
            <input type="number" step="0.000001" min="0.000001" placeholder="必须与输入倍率成对" value={price.output_multiplier} onChange={(e) => setPrice({ ...price, output_multiplier: e.target.value })} />
            <span className="field-example">示例 8.00 × {customerK} = {fmt6(8 * customerK)}</span>
          </label>
          <label className="field">
            <span className="field-label">旧单倍率（兜底 / 回滚）</span>
            <span className="field-hint">两列任一为空时按它 × (输入+输出 token) 扣点</span>
            <input type="number" step="0.000001" min="0.000001" placeholder="留空按兜底倍率" value={price.credit_multiplier} onChange={(e) => setPrice({ ...price, credit_multiplier: e.target.value })} />
            <span className="field-example">建议 = max(1.25 × 输入价, 输出价) ÷ {baseCost}</span>
          </label>
          <label className="field">
            <span className="field-label">币种</span>
            <span className="field-hint">成本记账币种，默认 CNY</span>
            <input placeholder="CNY" value={price.currency} onChange={(e) => setPrice({ ...price, currency: e.target.value })} />
            <span className="field-example">示例 CNY</span>
          </label>
          <div className="field field-action" style={{ flexDirection: 'row', alignItems: 'flex-end', gap: 8 }}>
            <button type="submit" style={{ width: 'auto', flex: 1 }}>{editingPrice ? '更新价格' : '保存价格'}</button>
            {editingPrice && <button type="button" className="secondary" style={{ width: 'auto' }} onClick={() => { setEditingPrice(null); setPrice(emptyPrice) }}>取消编辑</button>}
          </div>
        </form>
      </div>

      <ArkPricingGuide />
      <div className="card table-wrap">
        <h2>上游官方价格参考 · 火山方舟（按量计费）</h2>
        <p className="muted" style={{ marginTop: 0, lineHeight: 1.8 }}>
          官方价格页：<a href={ARK_OFFICIAL_PRICING_URL} target="_blank" rel="noreferrer">{ARK_OFFICIAL_PRICING_URL}</a>
          （核对日期 2026-12-28，单位 元/M token）。这是 <code>/api/v3</code> <strong>按 token 后付费</strong>的报价，
          同一型号会因<strong>输入长度分段、高峰 / 空闲时段、缓存命中、在线推理常规 / 低延迟 / 低优 / 批量推理</strong>而不同；
          下方速查表统一按「高峰时段 / 最高输入长度档 / 缓存未命中」的<strong>贵列</strong>取值，
          与上方表单「取忙时 / 最高档 / 缓存未命中」的填法一致。这是静态快照，上游调价后以官方页为准；
          分段计费要按<strong>整个请求</strong>所属区间的单价计，不要混用低档价。
        </p>
        <p className="muted" style={{ borderLeft: '3px solid #dc2626', paddingLeft: 12, lineHeight: 1.8 }}>
          <strong>别把订阅套餐折算价当按量价。</strong>内置参考库里「方舟按量 /api/v3」组已按 2026-12-28 官方报价更新为<strong>可导入的生产价</strong>，
          一键提取会直接采用；仅剩 <code>kimi-k2.8-preview</code> 一行是 Agent Plan 的 AFP 抵扣折算（官方按量页无报价），仍会被跳过。
          官方明确这类订阅套餐的文本生成模型不可用于 API 调用、且有共享限流，所以不能拿它的折算价当上游成本。
          例如 <code>doubao-seed-2.0-mini</code> 订阅折算 0.05 / 0.05，按量最高档是 0.80 / 8.00（客户价倍率 {fmt6(0.8 * customerK)} / {fmt6(8 * customerK)}），相差 128 倍；
          <code>doubao-seed-2.1-pro</code> 0.50 / 0.50 → 6.00 / 30.00，相差 48 倍。
          若生产通道用的是方舟按量版，请按官方页或下方速查表在上方表单配置，套用订阅折算价会让倍率严重偏低，按量通道直接亏本。
          <code>kimi-k3.1-pro</code> / <code>deepseek-v4.1-flash</code> 等生产行本就按按量 / 百炼就高值配置，与官方页一致。
        </p>
        <table>
          <thead>
            <tr><th>真实模型名</th><th>通道厂商</th><th>官方页型号 / 取值档</th><th>按量原价（入 / 出）</th><th>建议客户价倍率（入 / 出）</th><th>操作</th></tr>
          </thead>
          <tbody>
            {ARK_PAYG_REFERENCE.map((row) => {
              const [mi, mo] = suggestedSplit(row.input, row.output)
              return (
                <tr key={row.model}>
                  <td><code>{row.model}</code></td>
                  <td>{channelOf(row.model)}</td>
                  <td className="muted">{row.official}</td>
                  <td>{fmt2(row.input)} / {fmt2(row.output)}</td>
                  <td><strong>{fmt6(mi)} / {fmt6(mo)}</strong></td>
                  <td><button type="button" className="secondary" onClick={() => fillOfficial(row)}>填入表单</button></td>
                </tr>
              )
            })}
          </tbody>
        </table>
        <p className="muted" style={{ marginBottom: 0, fontSize: 12, lineHeight: 1.8 }}>
          「填入表单」只把按量原价与倍率带进上方表单，<strong>不会写库</strong>；
          确认模型名与路由里的真实模型名一致后再点「保存价格」。官方页未逐条列出的型号（如 <code>glm-5.3</code>、
          <code>deepseek-v4-flash</code>）请按同系列官方价或实际上游账单手工填写，内置参考库已有就高值，不要覆盖成更低价。
          「通道厂商」取自系统「模型路由」里配置的上游通道编号（<code>upstream_providers.code</code>）；
          本表是方舟官方页静态快照，没有对应路由的型号显示 <code>—</code>。
        </p>
      </div>

      <div className="card table-wrap">
        <h2>模型路由 · 参考价提取</h2>
        <p className="muted" style={{ marginTop: 0, lineHeight: 1.8 }}>
          下面列出「模型路由」里已配置的<strong>真实模型名</strong>（同模型多条路由已按名字去重）。
          「上游原价」来自项目内置参考库 <code>PRICING-CONFIG.csv</code>（已编译进后端，运行时不读文件）——
          厂商 <code>/models</code> 接口只返回模型名、<strong>不返回价格</strong>，无法实时抓取。
          「建议客户价倍率」按 <code>官方按量原价 × {customerK}</code> 分输入 / 输出两列生成；
          「旧单倍率」是 W/0.8 兜底值，只在新两列为空时生效。
          每行显示<strong>通道厂商</strong>，即这条路由配置的上游通道编号 <code>upstream_providers.code</code>（直接取自路由表，仅运营后台可见）；
          用户端统一白标 <code>Aiporto 智港</code>，不向客户暴露任何上游厂商信息。
        </p>
        {paygRouteRows.length > 0 && (
          <div className="error" style={{ lineHeight: 1.8 }}>
            <strong>有 {paygRouteRows.length} 个模型的启用路由落在按量计费端点。</strong>
            按 {customerK} 倍卖会亏约 {Math.round((1 - customerK) * 100)}%，系统不会自动改价：
            请逐行看下面的红色提示，把对应模型的输入 / 输出倍率手工调到 ≥ 官方单价，或改走订阅套餐通道。
          </div>
        )}
        {routeMsg && <div className={routeMsg.startsWith('✓') ? 'badge ok' : 'error'}>{routeMsg}</div>}
        {routeModels.error && <div className="error">路由模型读取失败：{routeModels.error}</div>}
        <p style={{ margin: '10px 0 14px' }}>
          <button type="button" onClick={extractAllFromCatalog} disabled={extracting || !(routeModels.data || []).length}>
            {extracting ? '提取中…' : '一键提取各模型价格'}
          </button>
          <span className="muted" style={{ fontSize: 12, marginLeft: 10 }}>
            按内置参考库批量保存「尚未配置」的路由模型；已配置价格不覆盖，方舟仅测算与 qwen-deep-research 跳过
          </span>
        </p>
        <table>
          <thead>
            <tr>
              <th>真实模型名</th><th>通道厂商 / 别名</th><th>上游原价（入 / 出）</th>
              <th>建议客户价倍率（入 / 出）</th><th>旧单倍率</th><th>通道</th><th>状态</th><th>操作</th>
            </tr>
          </thead>
          <tbody>
            {(routeModels.data || []).map((row) => {
              const ref = row.reference
              const isPayg = row.channel_kind === 'payg' || row.channel_kind === 'mixed'
              return (
                <Fragment key={row.model}>
                  <tr>
                    <td>
                      <code>{row.model}</code>
                      {!row.enabled && <span className="muted">（路由已停用）</span>}
                      {ref && !ref.production && <span className="muted" style={{ display: 'block' }}>{ref.group} · 仅测算，不参与一键提取</span>}
                    </td>
                    <td>
                      <strong>{channelOf(row.model)}</strong>
                      <span className="muted" style={{ display: 'block' }}>别名：{(row.aliases || []).join(', ') || '—'}</span>
                    </td>
                    <td>{ref ? `${fmt2(ref.input_price_per_1m)} / ${fmt2(ref.output_price_per_1m)}` : <span className="muted">参考库无记录</span>}</td>
                    <td><strong>{fmt6(row.suggested_input_multiplier)} / {fmt6(row.suggested_output_multiplier)}</strong></td>
                    <td className="muted">{fmt6(row.suggested_multiplier)}</td>
                    <td>
                      <span className={isPayg ? 'badge revoked' : 'badge active'}>
                        {row.channel_kind === 'subscription' ? '订阅套餐' :
                          row.channel_kind === 'mixed' ? '套餐+按量' :
                            row.channel_kind === 'payg' ? '按量' : '无启用路由'}
                      </span>
                    </td>
                    <td>
                      {row.split_configured
                        ? <span className="badge active">分开计费 {fmt6(row.configured_input_multiplier)} / {fmt6(row.configured_output_multiplier)}</span>
                        : row.configured
                          ? <span className="badge revoked">旧口径 {fmt6(row.configured_multiplier)}×</span>
                          : <span className="badge revoked">未配置</span>}
                    </td>
                    <td>
                      <button type="button" className="secondary" onClick={() => fillFromRoute(row)} disabled={!ref}>一键填入</button>{' '}
                      <button type="button" className="secondary" onClick={() => saveFromRoute(row)} disabled={!ref}>保存价格</button>
                    </td>
                  </tr>
                  {isPayg && (
                    <tr className="route-warn-row">
                      <td colSpan="8" style={{ borderLeft: '3px solid #dc2626' }}>
                        <strong>按量通道提醒：</strong>{row.channel_warning}
                      </td>
                    </tr>
                  )}
                  {!row.configured && (
                    <tr className="route-warn-row">
                      <td colSpan="8">
                        未配置提示：该模型目前按兜底倍率 {Number(row.fallback_multiplier || fbMult).toFixed(4)} 扣点、
                        按 {fmt2(Number(row.fallback_multiplier || fbMult) * baseCost)} 元/百万 token 记成本。
                        {ref
                          ? ' 建议点「一键填入」核对后保存，或直接点「保存价格」按内置参考库写入。'
                          : ' 内置参考库无此模型原价，请在上方表单手工填写后保存。'}
                      </td>
                    </tr>
                  )}
                </Fragment>
              )
            })}
            {routeModels.data && routeModels.data.length === 0 && <tr><td colSpan="8" className="empty">模型路由里还没有配置任何模型</td></tr>}
          </tbody>
        </table>
      </div>

      <div className="card table-wrap">
        <h2>已配置价格</h2>
        <p className="muted" style={{ marginTop: 0 }}>
          「建议」按 <code>官方按量单价 × {customerK}</code> 分输入 / 输出两列计算；
          <strong>一键采用</strong>会同时更新这两列，并把旧单倍率刷成 W/0.8 兜底值。
          每行标注<strong>通道厂商</strong>（取自「模型路由」里配置的上游通道编号 <code>upstream_providers.code</code>，仅运营后台可见；用户端仍统一白标 <code>Aiporto 智港</code>，不向客户暴露上游厂商）。无对应路由的价格行显示 <code>—</code>。
          <button className="secondary" style={{ marginLeft: 10 }} onClick={applySuggested} disabled={applying || !(pricing.data || []).length}>
            {applying ? '重算中…' : '一键采用全部建议倍率'}
          </button>
        </p>
        <table>
          <thead><tr>
            <th>真实模型名</th><th>通道厂商</th><th>输入单价/百万</th><th>输出单价/百万</th>
            <th>输入倍率</th><th>输出倍率</th><th>建议（入 / 出）</th>
            <th>旧单倍率</th><th>币种</th><th>操作</th>
          </tr></thead>
          <tbody>
            {(pricing.data || []).map((p) => (
              <tr key={p.id}>
                <td><code>{p.model}</code></td>
                <td>{channelOf(p.model)}</td>
                <td>{p.input_price_per_1m}</td><td>{p.output_price_per_1m}</td>
                <td><strong>{fmt6(p.input_multiplier)}</strong></td>
                <td><strong>{fmt6(p.output_multiplier)}</strong></td>
                <td className="muted">{fmt6(p.suggested_input_multiplier)} / {fmt6(p.suggested_output_multiplier)}</td>
                <td className="muted">{fmt6(p.credit_multiplier)}</td>
                <td>{p.currency}</td>
                <td>
                  <button className="secondary" onClick={() => {
                    setEditingPrice(p.id)
                    setPrice({
                      model: p.model,
                      input_price_per_1m: String(p.input_price_per_1m),
                      output_price_per_1m: String(p.output_price_per_1m),
                      credit_multiplier: String(p.credit_multiplier ?? 1),
                      input_multiplier: p.input_multiplier > 0 ? String(p.input_multiplier) : '',
                      output_multiplier: p.output_multiplier > 0 ? String(p.output_multiplier) : '',
                      currency: p.currency,
                    })
                  }}>编辑</button>{' '}
                  <button className="secondary" onClick={() => removePrice(p.id, p.model)}>删除</button>
                </td>
              </tr>
            ))}
            {pricing.data && pricing.data.length === 0 && <tr><td colSpan="10" className="empty">还没有配置模型价格</td></tr>}
          </tbody>
        </table>
      </div>
    </>
  )
}
