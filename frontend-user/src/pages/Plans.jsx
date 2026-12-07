import { useCallback, useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { userAPI, loadSession } from '../api'

const CHANNEL_LABELS = { alipay: '支付宝', wechat: '微信支付', manual: '对公转账' }
const num = (n) => Number(n || 0).toLocaleString('zh-CN')
const money = (n) => '¥' + Number(n || 0).toFixed(2)
const pct = (r) => (Number(r || 0) * 100).toFixed(1) + '%'
const when = (s) => {
  if (!s) return '本计费周期结束时'
  const d = new Date(s)
  return isNaN(d.getTime()) ? '本计费周期结束时' : d.toLocaleString('zh-CN', { hour12: false })
}

export default function Plans() {
  const [plans, setPlans] = useState([])
  const [channels, setChannels] = useState([])
  const [selected, setSelected] = useState(null)
  const [channel, setChannel] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState(null)
  const [quotes, setQuotes] = useState({})
  const [quotesError, setQuotesError] = useState('')
  const [quotesLoading, setQuotesLoading] = useState(false)
  const navigate = useNavigate()

  const loadQuotes = useCallback(() => {
    if (!loadSession()) { setQuotes({}); setQuotesError(''); return }
    setQuotesLoading(true)
    setQuotesError('')
    return userAPI.upgradeQuotes().then((d) => {
      const map = {}
      ;(d.quotes || []).forEach((q) => { map[String(q.plan_id)] = q })
      setQuotes(map)
    }).catch((e) => {
      // 报价失败必须显式告知：静默按原价展示会让用户以为「升级补差价没计算」。
      setQuotes({})
      setQuotesError(e.message || '升级报价加载失败')
    }).finally(() => setQuotesLoading(false))
  }, [])

  useEffect(() => {
    userAPI.plans().then(setPlans).catch((e) => setError(e.message))
    userAPI.channels().then((d) => {
      setChannels(d.channels || [])
      if ((d.channels || []).length) setChannel(d.channels[0])
    }).catch((e) => setError(e.message))
    loadQuotes()
  }, [loadQuotes])

  const quoteFor = (p) => (p ? quotes[String(p.id)] : null)
  const isUpgrade = (p) => quoteFor(p)?.order_kind === 'upgrade'
  const isDowngrade = (p) => quoteFor(p)?.order_kind === 'downgrade'
  const isUnavailable = (p) => quoteFor(p)?.order_kind === 'unavailable'
  const payable = (p) => {
    const q = quoteFor(p)
    if (q?.order_kind === 'upgrade') return Number(q.amount)
    if (q?.order_kind === 'downgrade') return 0
    return Number(p.price_per_month)
  }
  const activeQuote = Object.values(quotes).find((q) => q.has_active && q.current_plan)
  const selectedQuote = quoteFor(selected)
  const up = selectedQuote?.upgrade || null
  const dg = selectedQuote?.downgrade || null

  async function checkout() {
    if (!selected) return
    if (isUnavailable(selected)) {
      setError(selectedQuote?.reason || '当前套餐不可切换')
      return
    }
    setError(''); setBusy(true)
    try {
      // 降级不走支付渠道，后端落单即 paid 并预约下周期生效。
      const res = await userAPI.createOrder(selected.id, channel || 'manual')
      if (res.order_kind === 'downgrade') {
        // 把报价里的生效时间一并留在结果里，避免清空 selected 后拿不到。
        setResult({ ...res, effective_at: dg?.effective_at })
        setSelected(null)
        setQuotes({})
        return
      }
      if (res.payment_url) {
        window.location.href = res.payment_url // 支付宝电脑网站支付跳转
        return
      }
      setResult(res) // 微信二维码 / 对公转账信息在本页展示
      navigate('/orders/' + encodeURIComponent(res.order_no), { state: { fresh: res } })
    } catch (err) { setError(err.message) } finally { setBusy(false) }
  }

  return (
    <div>
      <h1>选择套餐</h1>
      <p className="muted">
        一个账户<strong>只有一个生效套餐</strong>：已有套餐时选更高档按「升级补差价」合并，选更低档按「降级」预约下周期生效，两者都<strong>沿用原来的 API Key</strong>，不另发新凭据、不需要重新领取。订单只是购买记录，Key 统一在 <Link to="/keys">API Key 页</Link> 获取与轮换。
        额度按「点数」计：基准模型 1 token = 10 点，更贵的模型按倍率扣更多点，用满即止；标准换算为 1 元 = 100 万点，一次典型对话约 20,000 点（约 ¥0.02）。额度是<strong>账户级</strong>的，所有 Key 共用一份，不会叠加。
      </p>

      {activeQuote && (
        <div className="card notice">
          <strong>当前套餐：{activeQuote.current_plan.name}（{money(activeQuote.current_plan.price)}/月）</strong>
          {activeQuote.price_note && <p className="muted" style={{ margin: '6px 0 0' }}>{activeQuote.price_note}</p>}
          {activeQuote.warning && <p className="error" style={{ margin: '6px 0 0' }}>{activeQuote.warning}</p>}
          <p className="muted" style={{ margin: '6px 0 0' }}>
            选更高档 = <strong>升级补差价</strong>：沿用原 API Key，补差价 = 新套餐全价 − 旧套餐剩余价值抵扣，支付后从该时刻起算完整新周期、月用量清零并立即获得完整新套餐额度。
            选更低档 = <strong>降级</strong>：不收钱、不退款，当前周期继续用原套餐，周期结束自动切到低档，同样沿用原 Key、月用量不清零。当前档无需操作。
          </p>
        </div>
      )}
      {quotesError && (
        <div className="card notice" role="alert">
          <strong>升级 / 降级报价未加载：{quotesError}</strong>
          <p className="muted" style={{ margin: '6px 0 0' }}>
            当前展示的是套餐<strong>原价，不是补差价</strong>。请重新加载报价后再下单；若持续失败，请联系运营方检查存量套餐配置。
          </p>
          <button className="secondary" style={{ marginTop: 10 }} onClick={loadQuotes} disabled={quotesLoading}>
            {quotesLoading ? '加载中…' : '重新加载报价'}
          </button>
        </div>
      )}
      {error && <p className="error" role="alert">{error}</p>}
      {result && result.bank_info && <div className="card notice"><pre>{result.bank_info}</pre></div>}

      {result && result.order_kind === 'downgrade' && (
        <div className="card notice">
          <h2 style={{ marginTop: 0 }}>降级已提交 · 无需支付</h2>
          <p className="muted">{result.note}</p>
          <p className="muted">订单号 <code>{result.order_no}</code> · 金额 {money(result.amount)} · 状态：已生效预约。</p>
          <p className="muted" style={{ marginBottom: 0 }}>
            当前计费周期仍按原套餐额度使用，<strong>{when(result.effective_at)}</strong> 自动切到新套餐；期间 API Key、已用点数、账单都不变。
          </p>
          <div style={{ marginTop: 12 }}>
            <Link to="/quota" className="btn secondary">查看额度与周期 →</Link>
            <Link to="/orders" className="btn secondary" style={{ marginLeft: 10 }}>查看订单记录 →</Link>
          </div>
        </div>
      )}

      <div className="plan-grid">
        {(plans || []).map((p) => {
          const q = quoteFor(p)
          const month = Number(p.monthly_credit_limit ?? p.monthly_token_limit)
          const day = Number(p.daily_token_limit)
          const approx = (credits) => Math.round(credits / 20000).toLocaleString('zh-CN')
          const upgrade = isUpgrade(p)
          const downgrade = isDowngrade(p)
          const unavailable = isUnavailable(p)
          return (
            <div
              key={p.id}
              className={`card plan ${selected?.id === p.id ? 'selected' : ''} ${unavailable ? 'unavailable' : ''}`}
              onClick={() => { if (!unavailable) setSelected(p) }}
            >
              {(upgrade || downgrade || unavailable) && (
                <div className="upgrade-tag">
                  {upgrade && <span className="badge ok">升级补差价</span>}
                  {downgrade && <span className="badge">降级 · 下周期生效</span>}
                  {unavailable && <span className="badge">当前档 / 不可切换</span>}
                </div>
              )}
              <h2>{p.name}</h2>
              <div className="price">
                {money(payable(p))}
                <small>{upgrade ? ' 补差价（一次性）' : downgrade ? ' · 本次无需支付' : '/月'}</small>
              </div>
              {upgrade && (
                <div className="plan-price-orig muted">
                  新套餐 {money(p.price_per_month)}/月 · 抵扣旧套餐剩余价值 {money(q.upgrade?.residual_credit)}（剩余 {pct(q.upgrade?.remaining_ratio)}）
                </div>
              )}
              {downgrade && (
                <div className="plan-price-orig muted">
                  当前周期仍用原套餐 · 下周期起 {money(p.price_per_month)}/月 · {when(q.downgrade?.effective_at)} 生效
                </div>
              )}
              {unavailable && <p className="upgrade-reason muted">{q.reason}</p>}
              <ul>
                <li>每月 {month.toLocaleString()} 点{month > 0 && <span className="muted"> ≈ {approx(month)} 次对话</span>}</li>
                <li>{p.rpm_limit} 次/分钟（RPM）</li>
                <li>并发 {p.concurrency_limit} · 单日 {day.toLocaleString()} 点{day > 0 && <span className="muted"> ≈ {approx(day)} 次/天</span>}</li>
              </ul>
            </div>
          )
        })}
        {plans.length === 0 && !error && <p className="muted">暂无可售套餐，请联系运营方配置。</p>}
      </div>

      {selected && (
        <div className="card checkout">
          <h2>{isUpgrade(selected) ? '升级结算' : isDowngrade(selected) ? '降级确认' : '结算'} · {selected.name}</h2>

          {isUpgrade(selected) && up && (
            <>
              <div className="upgrade-detail">
                <h3>升级结算明细（{up.from_name} → {up.to_name}）</h3>
                <div className="kv"><span>新套餐全价</span><span>{money(up.full_price)}/月</span></div>
                <div className="kv"><span>旧套餐剩余价值抵扣</span><span>− {money(up.residual_credit)}（当前剩余 {pct(up.remaining_ratio)}）</span></div>
                <div className="kv"><span>当前周期已用点数</span><span>{num(selectedQuote.used_credits)} 点</span></div>
                <div className="kv"><span>实付补差价</span><strong>{money(up.amount_due || selectedQuote.amount)}</strong></div>
                <div className="kv"><span>升级后完整额度</span><span>{num(up.full_monthly_limit)} 点 / 周期</span></div>
              </div>
              {selectedQuote.price_note && <p className="muted" style={{ fontSize: 12, margin: '10px 0 0' }}>{selectedQuote.price_note}</p>}
              {selectedQuote.warning && <p className="error" style={{ fontSize: 12, margin: '10px 0 0' }}>{selectedQuote.warning}</p>}
              <p className="muted" style={{ fontSize: 12, marginTop: 12 }}>
                支付成功后<strong>沿用原 API Key</strong>、不另发新 Key、不需要重新领取凭据；从支付时刻起算一个完整计费周期，月用量清零、立即获得完整新套餐额度，周期结束自动重置。金额已按下单时的剩余点数锁定，支付期间继续调用不会改价。{up.note}
              </p>
            </>
          )}

          {isDowngrade(selected) && dg && (
            <>
              <div className="upgrade-detail">
                <h3>降级预约明细（当前套餐 → {dg.to_name}）</h3>
                <div className="kv"><span>本次支付金额</span><strong>{money(0)}（不收钱、不退款）</strong></div>
                <div className="kv"><span>目标套餐月费</span><span>{money(dg.to_price)}/月</span></div>
                <div className="kv"><span>生效时间</span><span>{when(dg.effective_at)}</span></div>
                <div className="kv"><span>生效前</span><span>继续按当前套餐额度使用</span></div>
                <div className="kv"><span>API Key</span><span>沿用原 Key，不变</span></div>
              </div>
              <p className="muted" style={{ fontSize: 12, marginTop: 12 }}>
                降级不走支付渠道，提交后立即生效为「下周期预约」；当前周期的已用点数、账单、额度都不清零，周期结束自动切换到低档。{dg.note}
              </p>
            </>
          )}

          {!isDowngrade(selected) && (
            <>
              <p>支付方式：</p>
              <div className="channels">
                {channels.map((c) => (
                  <label key={c} className={`channel ${channel === c ? 'active' : ''}`}>
                    <input type="radio" name="channel" value={c} checked={channel === c} onChange={() => setChannel(c)} />
                    {CHANNEL_LABELS[c] || c}
                  </label>
                ))}
              </div>
            </>
          )}

          <button onClick={checkout} disabled={busy || isUnavailable(selected) || (!isDowngrade(selected) && !channel)}>
            {busy ? '提交中…'
              : isDowngrade(selected) ? '确认降级 · 无需支付'
                : isUpgrade(selected) ? `确认升级 · 支付补差价 ${money(payable(selected))}`
                  : `确认支付 ${money(payable(selected))}`}
          </button>
          {isDowngrade(selected) && (
            <p className="muted" style={{ fontSize: 12, marginTop: 10, marginBottom: 0 }}>
              确认后可在 <Link to="/orders">我的订单</Link> 查看这条 0 元记录；如改变主意，可在生效前再选更高档升级（会覆盖这次预约），或联系运营方撤销。
            </p>
          )}
        </div>
      )}
    </div>
  )
}
