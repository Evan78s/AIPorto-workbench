import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { userAPI, loadSession } from '../api'

const CHANNEL_LABELS = { alipay: '支付宝', wechat: '微信支付', manual: '对公转账' }
const num = (n) => Number(n || 0).toLocaleString('zh-CN')
const money = (n) => '¥' + Number(n || 0).toFixed(2)
const pct = (r) => (Number(r || 0) * 100).toFixed(1) + '%'

export default function Plans() {
  const [plans, setPlans] = useState([])
  const [channels, setChannels] = useState([])
  const [selected, setSelected] = useState(null)
  const [channel, setChannel] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState(null)
  const [quotes, setQuotes] = useState({})
  const navigate = useNavigate()

  useEffect(() => {
    userAPI.plans().then(setPlans).catch((e) => setError(e.message))
    userAPI.channels().then((d) => {
      setChannels(d.channels || [])
      if ((d.channels || []).length) setChannel(d.channels[0])
    }).catch((e) => setError(e.message))
    // 升级报价需要登录态；未登录或报价失败时静默按原价展示，不阻断购买页。
    if (loadSession()) {
      userAPI.upgradeQuotes().then((d) => {
        const map = {}
        ;(d.quotes || []).forEach((q) => { map[String(q.plan_id)] = q })
        setQuotes(map)
      }).catch(() => { /* 会话过期由 api 层统一处理，这里只降级为原价 */ })
    }
  }, [])

  const quoteFor = (p) => (p ? quotes[String(p.id)] : null)
  const isUpgrade = (p) => quoteFor(p)?.order_kind === 'upgrade'
  const isUnavailable = (p) => quoteFor(p)?.order_kind === 'unavailable'
  const payable = (p) => {
    const q = quoteFor(p)
    return q && q.order_kind === 'upgrade' ? Number(q.amount) : Number(p.price_per_month)
  }
  const activeQuote = Object.values(quotes).find((q) => q.has_active && q.current_plan)
  const selectedQuote = quoteFor(selected)
  const up = selectedQuote?.upgrade || null

  async function checkout() {
    if (!selected || !channel) return
    if (isUnavailable(selected)) {
      setError(selectedQuote?.reason || '当前套餐不可升级，请选择更高档套餐')
      return
    }
    setError(''); setBusy(true)
    try {
      const res = await userAPI.createOrder(selected.id, channel)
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
      <p className="muted">购买后立即开通专属 API Key 与用户中心用量账单。额度按「点数」计：基准模型 1 token = 10 点，更贵的模型按倍率扣更多点，用满即止。标准换算为 1 元 = 100 万点。作为参照：一次典型对话约 20,000 点（约 ¥0.02），下方已把额度换算成大致可用的对话次数。已有生效套餐的用户再选更高档会自动按「升级合并」处理：沿用原 API Key、按本月剩余点数比例补差价、本月已用量继承，次月 1 号恢复完整新套餐额度。</p>

      {activeQuote && (
        <div className="card notice">
          <strong>当前套餐：{activeQuote.current_plan.name}（{money(activeQuote.current_plan.price)}/月）</strong>
          <p className="muted" style={{ margin: '6px 0 0' }}>
            选择更高档套餐即<strong>升级补差价</strong>，不会另外开通一份新套餐：<strong>沿用原 API Key</strong>，不发新 Key、不需重新领取凭据；本月按已用比例折算，额度合并、只抬高上限；次月 1 号自动恢复完整新套餐额度。
          </p>
        </div>
      )}
      {error && <p className="error" role="alert">{error}</p>}
      {result && result.bank_info && <div className="card notice"><pre>{result.bank_info}</pre></div>}

      <div className="plan-grid">
        {(plans || []).map((p) => {
          const q = quoteFor(p)
          const month = Number(p.monthly_credit_limit ?? p.monthly_token_limit)
          const day = Number(p.daily_token_limit)
          const approx = (credits) => Math.round(credits / 20000).toLocaleString('zh-CN')
          const upgrade = isUpgrade(p)
          const unavailable = isUnavailable(p)
          return (
            <div
              key={p.id}
              className={`card plan ${selected?.id === p.id ? 'selected' : ''} ${unavailable ? 'unavailable' : ''}`}
              onClick={() => { if (!unavailable) setSelected(p) }}
            >
              {(upgrade || unavailable) && (
                <div className="upgrade-tag">
                  {upgrade && <span className="badge ok">升级补差价</span>}
                  {unavailable && <span className="badge">不可升级</span>}
                </div>
              )}
              <h2>{p.name}</h2>
              <div className="price">{money(payable(p))}<small>{upgrade ? ' 补差价 / 本月' : '/月'}</small></div>
              {upgrade && (
                <div className="plan-price-orig muted">
                  原价 {money(p.price_per_month)}/月 · 按本月剩余 {pct(q.upgrade?.remaining_ratio)} 折算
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
          <h2>{isUpgrade(selected) ? '升级结算' : '结算'} · {selected.name}</h2>

          {isUpgrade(selected) && up && (
            <>
              <div className="upgrade-detail">
                <h3>升级合并明细（{up.from_name} → {up.to_name}）</h3>
                <div className="kv"><span>套餐档差（全额）</span><span>{money(up.full_price_diff)}</span></div>
                <div className="kv"><span>本月已用 / 剩余比例</span><span>{num(selectedQuote.used_credits)} 点 · 剩余 {pct(up.remaining_ratio)}</span></div>
                <div className="kv"><span>本次计费比例</span><span>{pct(up.effective_ratio)}</span></div>
                <div className="kv"><span>实付补差价</span><strong>{money(up.amount_due)}</strong></div>
                <div className="kv"><span>升级后本月可用</span><span>{num(up.monthly_available)} 点</span></div>
                <div className="kv"><span>次月 1 号起完整额度</span><span>{num(up.next_month_full)} 点</span></div>
                <div className="kv"><span>当月折算量（计入已用）</span><span>{num(up.guard_offset)} 点</span></div>
              </div>
              {Number(up.effective_ratio) > Number(up.remaining_ratio) + 0.0001 && (
                <div className="upgrade-min-ratio">
                  本月剩余额度不足 10%，为避免「把旧套餐用满后近乎免费永久升档」，按最低 10% 比例计费；多付的部分已同步折算为更多本月可用额度，进度条不会比升级前更满。次月 1 号起仍恢复完整新套餐额度。
                </div>
              )}
              <p className="muted" style={{ fontSize: 12, marginTop: 12 }}>
                支付成功后<strong>沿用原 API Key</strong>、不另发新 Key、不需要重新领取凭据；本月已用量继承、只抬高上限。{up.note}
              </p>
            </>
          )}

          <p>支付方式：</p>
          <div className="channels">
            {channels.map((c) => (
              <label key={c} className={`channel ${channel === c ? 'active' : ''}`}>
                <input type="radio" name="channel" value={c} checked={channel === c} onChange={() => setChannel(c)} />
                {CHANNEL_LABELS[c] || c}
              </label>
            ))}
          </div>
          <button onClick={checkout} disabled={busy || !channel || isUnavailable(selected)}>
            {busy ? '提交中…' : isUpgrade(selected)
              ? `确认升级 · 支付补差价 ${money(payable(selected))}`
              : `确认支付 ${money(payable(selected))}`}
          </button>
        </div>
      )}
    </div>
  )
}
