import { useState } from 'react'
import { adminAPI, formatNumber } from '../api'
import { useFetch } from '../components/useFetch'

// 倍率留空：由后端收敛到兜底倍率，而不是危险的默认 1 倍。
const emptyPrice = { model: '', input_price_per_1m: '', output_price_per_1m: '', credit_multiplier: '', currency: 'CNY' }
const emptyPlan = {
  code: '', name: '', monthly_token_limit: 1000000, rpm_limit: 60,
  concurrency_limit: 4, daily_token_limit: 100000, price_per_month: '', currency: 'CNY',
}

export default function Plans() {
  const plans = useFetch(() => adminAPI.get('/admin/plans'), [])
  const pricing = useFetch(() => adminAPI.get('/admin/pricing'), [])
  const fallback = useFetch(() => adminAPI.get('/admin/pricing-fallback'), [])
  const fbMult = Number(fallback.data?.effective_multiplier || 20)
  const fbPrice = Number(fallback.data?.fallback_price_per_1m || 160)
  const baseCost = Number(fallback.data?.base_cost_per_1m || 8)
  const [price, setPrice] = useState(emptyPrice)
  const [plan, setPlan] = useState(emptyPlan)
  const [msg, setMsg] = useState('')
  const [planMsg, setPlanMsg] = useState('')
  const [savedPlan, setSavedPlan] = useState('')
  const [editingPlan, setEditingPlan] = useState(null)
  const [editingPrice, setEditingPrice] = useState(null)
  const [applying, setApplying] = useState(false)

  async function savePrice(e) {
    e.preventDefault()
    setMsg('')
    try {
      await adminAPI.put('/admin/pricing', {
        model: price.model,
        input_price_per_1m: Number(price.input_price_per_1m),
        output_price_per_1m: Number(price.output_price_per_1m),
        credit_multiplier: Number(price.credit_multiplier) || 0,
        currency: price.currency,
      })
      setPrice(emptyPrice)
      setEditingPrice(null)
      pricing.reload()
      setMsg('✓ 模型价格已保存')
    } catch (err) { setMsg(err.message) }
  }

  // 按固定基准（每点成本上界）把所有模型的点数倍率重算一遍，与定价方案 CSV 口径一致。
  async function applySuggested() {
    setMsg('')
    setApplying(true)
    try {
      const rows = pricing.data || []
      await Promise.all(rows.map((p) => adminAPI.put('/admin/pricing', {
        model: p.model,
        input_price_per_1m: Number(p.input_price_per_1m),
        output_price_per_1m: Number(p.output_price_per_1m),
        credit_multiplier: Number(p.suggested_multiplier) || 0,
        currency: p.currency || 'CNY',
      })))
      pricing.reload()
      setMsg('✓ 已按最坏单 token 成本口径重算全部模型的点数倍率')
    } catch (err) { setMsg(err.message) } finally { setApplying(false) }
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
        daily_token_limit: Number(editingPlan.daily_token_limit),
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
        daily_token_limit: Number(plan.daily_token_limit),
        price_per_month: Number(plan.price_per_month),
      })
      setSavedPlan(plan.code.trim())
      setPlan(emptyPlan)
      plans.reload()
    } catch (err) { setPlanMsg(err.message) }
  }

  const priceOk = msg.startsWith('✓')

  return (
    <>
      <h1>套餐与价格</h1>
      {plans.error && <div className="error">{plans.error}</div>}
      {msg && <div className={priceOk ? 'badge ok' : 'error'}>{msg}</div>}
      <div className="notice" style={{ marginBottom: 16 }}>
        <strong>点数制说明：</strong>套餐额度单位是「点数」，不是原始 token。
        每次调用扣点 =（输入 + 输出 token）× 该模型的<strong>点数倍率</strong>；
        以 deepseek-flash 为基准（倍率 1.0000）；更便宜的模型低于 1，更贵的模型高于 1（如 deepseek-v4-pro = 3.3750），消耗更快。
        月度点数用尽会由网关直接返回 429，不再只展示不拦，因此多厂商不同价也不会亏。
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
            <span className="field-hint">一个月内累计可消耗的点数，用完后网关返回 429，次月 1 号自动重置</span>
            <input type="number" min="1" value={plan.monthly_token_limit} onChange={(e) => setPlan({ ...plan, monthly_token_limit: e.target.value })} required />
            <span className="field-example">示例 1000000 = 100 万点（基准模型约等于 100 万 token）</span>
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
            <span className="field-label">每日点数额度 <em>必填</em></span>
            <span className="field-hint">单日最大点数，防止一天把月额度耗光，每天零点重置</span>
            <input type="number" min="1" value={plan.daily_token_limit} onChange={(e) => setPlan({ ...plan, daily_token_limit: e.target.value })} required />
            <span className="field-example">示例 100000 = 每天 10 万点</span>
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
          升级到点数制后旧套餐数值保持不变，但高倍率模型会更快消耗额度，建议核对一次额度与月费是否匹配。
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
            <label className="field"><span className="field-label">每日点数额度</span>
              <input type="number" min="1" value={editingPlan.daily_token_limit} onChange={(e) => setEditingPlan({ ...editingPlan, daily_token_limit: e.target.value })} required /></label>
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
          <strong>点数倍率</strong>决定该模型每 1 个 token 扣多少点，按
          <code> max(1.25 × 输入单价, 输出单价) ÷ {baseCost}</code> 填写（与下方「建议倍率」列一致）。
          新建时倍率<strong>留空会按兜底倍率保存</strong>，不要为图省事统一填 1。
        </p>
        {fallback.error ? (
          <p className="muted">兜底配置读取失败：{fallback.error}。网关侧仍会按 .env 的兜底倍率扣点，请确认网关已升级。</p>
        ) : (
          <p className="muted" style={{ borderLeft: '3px solid #d97706', paddingLeft: 12, lineHeight: 1.8 }}>
            <strong>未配价格兜底（已生效）：</strong>凡是路由已放行、但这里没有价格行的模型（含删除价格后），
            一律按 <strong>{fbMult.toFixed(4)} 倍</strong>扣点，并按 <strong>{fbPrice.toFixed(2)} 元/百万 token</strong> 记成本，
            <strong>不会免费、也不会把成本记成 0</strong>。
            生效倍率 = max(配置下限 {Number(fallback.data?.configured_minimum || 20).toFixed(4)}，
            已配置模型最大倍率 {Number(fallback.data?.max_configured_multiplier || 0).toFixed(4)})，上架更贵模型会自动抬升。
            可在服务器 .env 用 <code>PRICING_FALLBACK_MULTIPLIER</code> / <code>PRICING_BASE_COST_PER_1M</code> 调整，改后重启网关生效。
          </p>
        )}
        <form onSubmit={savePrice} className="grid cols-4">
          <input placeholder="真实模型名，如 deepseek-flash" value={price.model} onChange={(e) => setPrice({ ...price, model: e.target.value })} readOnly={!!editingPrice} required />
          <input type="number" step="0.000001" placeholder="输入单价" value={price.input_price_per_1m} onChange={(e) => setPrice({ ...price, input_price_per_1m: e.target.value })} required />
          <input type="number" step="0.000001" placeholder="输出单价" value={price.output_price_per_1m} onChange={(e) => setPrice({ ...price, output_price_per_1m: e.target.value })} required />
          <input type="number" step="0.0001" min="0.0001" placeholder="点数倍率（留空按兜底）" value={price.credit_multiplier} onChange={(e) => setPrice({ ...price, credit_multiplier: e.target.value })} />
          <input placeholder="币种" value={price.currency} onChange={(e) => setPrice({ ...price, currency: e.target.value })} />
          <button>{editingPrice ? '更新价格' : '保存价格'}</button>
          {editingPrice && <button type="button" className="secondary" onClick={() => { setEditingPrice(null); setPrice(emptyPrice) }}>取消编辑</button>}
        </form>
      </div>

      <div className="card table-wrap">
        <h2>已配置价格</h2>
        <p className="muted" style={{ marginTop: 0 }}>
          「建议倍率」按最坏单 token 成本 <code>max(1.25 × 输入单价, 输出单价) ÷ {baseCost}</code> 计算，
          与《转发费用与模型倍率设计方案》的 CSV 口径一致，<strong>可安全一键采用</strong>（旧的 3:1 混合价口径在 Agent 高输出占比下会亏本，已移除）。
          <button className="secondary" style={{ marginLeft: 10 }} onClick={applySuggested} disabled={applying || !(pricing.data || []).length}>
            {applying ? '重算中…' : '一键采用全部建议倍率'}
          </button>
        </p>
        <table>
          <thead><tr><th>真实模型名</th><th>输入单价/百万</th><th>输出单价/百万</th><th>点数倍率</th><th>建议倍率</th><th>币种</th><th>操作</th></tr></thead>
          <tbody>
            {(pricing.data || []).map((p) => (
              <tr key={p.id}>
                <td><code>{p.model}</code></td>
                <td>{p.input_price_per_1m}</td><td>{p.output_price_per_1m}</td>
                <td><strong>{Number(p.credit_multiplier || 1).toFixed(4)}</strong></td>
                <td className="muted">{Number(p.suggested_multiplier || 1).toFixed(4)}</td>
                <td>{p.currency}</td>
                <td>
                  <button className="secondary" onClick={() => {
                    setEditingPrice(p.id)
                    setPrice({ model: p.model, input_price_per_1m: String(p.input_price_per_1m),
                      output_price_per_1m: String(p.output_price_per_1m),
                      credit_multiplier: String(p.credit_multiplier ?? 1), currency: p.currency })
                  }}>编辑</button>{' '}
                  <button className="secondary" onClick={() => removePrice(p.id, p.model)}>删除</button>
                </td>
              </tr>
            ))}
            {pricing.data && pricing.data.length === 0 && <tr><td colSpan="7" className="empty">还没有配置模型价格</td></tr>}
          </tbody>
        </table>
      </div>
    </>
  )
}
