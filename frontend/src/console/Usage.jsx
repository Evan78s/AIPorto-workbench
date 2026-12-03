import { consoleAPI, formatNumber } from '../api'
import { useFetch } from '../components/useFetch'
import LineChart from '../components/LineChart'

export default function Usage() {
  const daily = useFetch(() => consoleAPI.get('/console/usage/daily?days=30'), [])
  const byModel = useFetch(() => consoleAPI.get('/console/usage/by-model?days=30'), [])
  return (
    <>
      <h1>用量曲线</h1>
      {daily.error && <div className="error">{daily.error}</div>}
      {byModel.error && <div className="error">{byModel.error}</div>}
      <div className="card"><LineChart points={daily.data || []} field="credits" title="每日点数（套餐额度口径）" /></div>
      <div className="card"><LineChart points={daily.data || []} title="每日原始 token" /></div>
      <div className="card table-wrap">
        <h2>按模型</h2>
        <p className="muted" style={{ marginTop: 0 }}>点数已按各模型倍率折算，是套餐额度真正扣减的单位。</p>
        <table>
          <thead><tr><th>模型</th><th>请求数</th><th>token</th><th>点数</th><th>费用</th></tr></thead>
          <tbody>
            {(byModel.data || []).map((r) => (
              <tr key={r.label}><td>{r.label}</td><td>{formatNumber(r.requests)}</td><td>{formatNumber(r.tokens)}</td><td><strong>{formatNumber(r.credits)}</strong></td><td>{formatNumber(r.cost)}</td></tr>
            ))}
            {byModel.data && byModel.data.length === 0 && <tr><td colSpan="5" className="empty">暂无数据</td></tr>}
          </tbody>
        </table>
      </div>
    </>
  )
}
