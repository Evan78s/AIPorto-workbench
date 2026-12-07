import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'
import QuotaPanel from '../components/QuotaPanel'

const num = (n) => Number(n || 0).toLocaleString('zh-CN')
const money = (n) => '¥' + Number(n || 0).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 4 })
const when = (s) => {
  if (!s) return '—'
  const d = new Date(s)
  return isNaN(d.getTime()) ? '—' : d.toLocaleString('zh-CN', { hour12: false })
}

function DailyChart({ points }) {
  const max = Math.max(1, ...points.map((p) => Number(p.credits || 0)))
  const width = 800
  const height = 170
  const padding = 24
  const barWidth = points.length > 0 ? Math.max(2, (width - padding * 2) / points.length - 3) : 0

  return (
    <svg viewBox={`0 0 ${width} ${height}`} width="100%" height="170" role="img" aria-label="近 30 天点数用量柱状图">
      <line x1={padding} y1={height - 28} x2={width - padding} y2={height - 28} stroke="#e5e7eb" strokeWidth="1" />
      {points.map((p, i) => {
        const value = Number(p.credits || 0)
        const barHeight = Math.max(2, Math.round(value / max * (height - 55)))
        const x = padding + i * ((width - padding * 2) / Math.max(points.length, 1))
        const y = height - 28 - barHeight
        return <rect key={p.label + i} x={x} y={y} width={barWidth} height={barHeight} rx="2" fill="#2563eb" opacity="0.82">
          <title>{p.label}：{num(value)} 点（{num(p.tokens)} tokens）</title>
        </rect>
      })}
      <text x={padding} y={height - 8} fontSize="11" fill="#6b7280">{points[0]?.label || ''}</text>
      <text x={width - padding} y={height - 8} fontSize="11" fill="#6b7280" textAnchor="end">{points[points.length - 1]?.label || ''}</text>
    </svg>
  )
}

export default function UsageBilling() {
  const [days, setDays] = useState(30)
  const [data, setData] = useState(null)
  const [error, setError] = useState('')
  const [exporting, setExporting] = useState(false)

  useEffect(() => {
    let alive = true
    setError('')
    setData(null)
    userAPI.usage(days)
      .then((d) => { if (alive) setData(d) })
      .catch((e) => { if (alive) setError(e.message) })
    return () => { alive = false }
  }, [days])

  async function exportCSV() {
    setError(''); setExporting(true)
    try { await userAPI.downloadUsageCSV(days) }
    catch (e) { setError(e.message) }
    finally { setExporting(false) }
  }

  if (error) return <div className="card"><p className="error">{error}</p></div>
  if (!data) return <div className="card"><p className="muted">加载中…</p></div>

  const o = data.overview || {}
  const daily = data.daily || []
  const byModel = data.by_model || []
  const recharges = data.recharges || []
  const limit = Number(o.monthly_credit_limit ?? o.monthly_token_limit ?? 0)
  const used = Number(o.month_credits ?? o.month_tokens ?? 0)
  // 与额度面板 newLimitGauge 用同一公式（保留 1 位小数），两处百分比完全一致。
  const pct = limit > 0 ? Math.min(100, Math.round(used / limit * 1000) / 10) : 0

  return (
    <div>
      <div className="plan-head">
        <h1>用量与账单</h1>
        <span className="spacer" style={{ flex: 1 }} />
        <select value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label="统计天数">
          <option value={7}>近 7 天</option>
          <option value={30}>近 30 天</option>
          <option value={90}>近 90 天</option>
        </select>
        <button className="secondary" onClick={exportCSV} disabled={exporting} style={{ marginLeft: 10 }}>
          {exporting ? '导出中…' : '导出 CSV'}
        </button>
      </div>
      <p className="muted">使用邮箱登录会话查看自己的用量、费用与充值记录，无需控制台令牌。</p>

      {!data.has_tenant && (
        <div className="card">
          <p className="muted">你还没有已开通的套餐租户。{data.note}</p>
          <Link to="/plans" className="btn">去选择套餐 →</Link>
        </div>
      )}

      <QuotaPanel compact />

      <div className="card">
        <h2>本计费周期账单总览</h2>
        <p className="muted" style={{ marginTop: 0 }}>
          统计周期 <strong>{when(data.billing_period_start)}</strong> ~ <strong>{when(data.monthly_reset_at)}</strong>。
          已用点数与上方「额度与用量」面板<strong>同源</strong>（同一计费周期、同一网关硬闸计数器，含处理中请求的预扣），因此两处进度一致；下方费用与 token 为已入账账单口径，可能略有差异。
          {data.credits_source === 'ledger' && ' 当前限流计数器不可用，已用点数按本周期已入账用量统计。'}
        </p>
        <div className="stat-grid">
          <div className="stat"><div className="stat-label">本月点数</div><div className="stat-value">{num(used)}</div></div>
          <div className="stat"><div className="stat-label">剩余点数</div><div className="stat-value">{num(o.remaining_credits ?? o.remaining_tokens)}</div></div>
          <div className="stat"><div className="stat-label">本月费用</div><div className="stat-value">{money(o.month_cost)}</div></div>
          <div className="stat"><div className="stat-label">账户余额</div><div className="stat-value">{money(o.balance)}</div></div>
        </div>
        <div className="usage-block">
          <div className="usage-row">
            <span>套餐：{o.plan || '未设置'}</span>
            <strong>{num(used)} / {num(limit)} 点</strong>
          </div>
          <div className="progress"><div className="progress-fill" style={{ width: pct + '%' }} /></div>
          <div className="usage-row muted">
            <span>已用 {pct}%</span>
            <span>本月实际 {num(o.month_tokens)} tokens · 今日 {num(o.today_tokens)} tokens</span>
          </div>
        </div>
        <p className="muted">{data.note}</p>
      </div>

      <div className="card">
        <h2>近 {data.days} 天点数</h2>
        {daily.length === 0 ? <p className="muted">暂无数据</p> : <DailyChart points={daily} />}
      </div>

      <div className="card table-wrap">
        <h2>按模型统计</h2>
        <table className="key-table">
          <thead><tr><th>模型</th><th>请求数</th><th>token</th><th>点数</th><th>费用</th></tr></thead>
          <tbody>
            {byModel.map((m) => (
              <tr key={m.label}>
                <td><code>{m.label}</code></td>
                <td>{num(m.requests)}</td>
                <td>{num(m.tokens)}</td>
                <td><strong>{num(m.credits)}</strong></td>
                <td>{money(m.cost)}</td>
              </tr>
            ))}
            {byModel.length === 0 && <tr><td className="empty" colSpan="5">暂无数据</td></tr>}
          </tbody>
        </table>
        <p className="muted" style={{ marginTop: 10 }}>点数已按各模型倍率折算，因此同一 token 数在不同模型上扣点不同。</p>
      </div>

      <div className="card table-wrap">
        <h2>充值与调整记录</h2>
        <table className="key-table">
          <thead><tr><th>流水号</th><th>金额</th><th>币种</th><th>备注</th><th>时间</th></tr></thead>
          <tbody>
            {recharges.map((r) => (
              <tr key={r.reference_id}>
                <td><code>{r.reference_id}</code></td>
                <td>{Number(r.amount).toFixed(2)}</td>
                <td>{r.currency}</td>
                <td>{r.description}</td>
                <td className="muted">{r.created_at}</td>
              </tr>
            ))}
            {recharges.length === 0 && <tr><td className="empty" colSpan="5">暂无充值记录</td></tr>}
          </tbody>
        </table>
        <p className="muted" style={{ marginTop: 12 }}>需要查看订单与支付状态，请前往「我的订单」。</p>
        <Link to="/orders" className="btn secondary">查看我的订单 →</Link>
      </div>
    </div>
  )
}
