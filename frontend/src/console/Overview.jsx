import { consoleAPI, formatNumber } from '../api'
import { useFetch } from '../components/useFetch'
import LineChart from '../components/LineChart'

export default function Overview() {
  const overview = useFetch(() => consoleAPI.get('/console/overview'), [])
  const daily = useFetch(() => consoleAPI.get('/console/usage/daily?days=30'), [])
  const o = overview.data || {}

  return (
    <>
      <h1>本月总览</h1>
      {overview.error && <div className="error">{overview.error}</div>}
      <div className="grid cols-4">
        <div className="stat"><div className="label">本月点数</div><div className="value">{formatNumber(o.month_credits ?? o.month_tokens)}</div></div>
        <div className="stat"><div className="label">剩余点数</div><div className="value">{formatNumber(o.remaining_credits ?? o.remaining_tokens)}</div></div>
        <div className="stat"><div className="label">本月费用</div><div className="value">{formatNumber(o.month_cost)}</div></div>
        <div className="stat"><div className="label">账户余额</div><div className="value">{formatNumber(o.balance)}</div></div>
      </div>
      <div className="card" style={{ marginTop: 18 }}>
        <div className="muted">套餐：{o.plan || '—'} · 每月 {formatNumber(o.monthly_credit_limit ?? o.monthly_token_limit)} 点 · 本月实际 {formatNumber(o.month_tokens)} tokens · 今日 {formatNumber(o.today_tokens)} tokens</div>
        <div className="muted" style={{ marginTop: 6 }}>点数 = token × 模型倍率；月度点数是网关真正会拦截的硬闸，用尽返回 429，按计费周期重置（新购 / 升级后从支付日算起，存量套餐仍为次月 1 号）。</div>
      </div>
      <div className="card"><LineChart points={daily.data || []} field="credits" title="近 30 天点数（套餐额度口径）" /></div>
      <div className="card"><LineChart points={daily.data || []} title="近 30 天原始 token" /></div>
    </>
  )
}
