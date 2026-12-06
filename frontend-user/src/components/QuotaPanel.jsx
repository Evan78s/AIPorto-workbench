import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'

const num = (n) => Number(n || 0).toLocaleString('zh-CN')
const money = (n) => '¥' + Number(n || 0).toFixed(2)
const REFRESH_MS = 30000

function countdown(sec) {
  const s = Math.max(0, Math.floor(Number(sec || 0)))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (h > 0) return `${h} 小时 ${m} 分`
  if (m > 0) return `${m} 分 ${s % 60} 秒`
  return `${s} 秒`
}

function gaugeColor(pct, tone) {
  if (tone === 'danger') return 'var(--danger)'
  if (tone === 'muted') return '#94a3b8'
  if (pct >= 80) return '#f59e0b'
  return 'var(--accent)'
}

// 一个维度的额度卡。showBar=false 用于 RPM/并发这类「按 Key 独立、不能相除」的瞬时值。
function Gauge({ label, headline, pct = 0, tone = '', left, right, hint, showBar = true }) {
  const width = Math.min(100, Math.max(0, Number(pct || 0)))
  return (
    <div className="quota-gauge">
      <div className="quota-gauge-head">
        <span>{label}</span>
        <strong className={tone === 'danger' ? 'quota-exhausted' : ''}>{headline}</strong>
      </div>
      {showBar && (
        <div className="progress">
          <div className="progress-fill" style={{ width: width + '%', background: gaugeColor(width, tone) }} />
        </div>
      )}
      <div className="quota-gauge-foot muted"><span>{left}</span><span>{right}</span></div>
      {hint && <div className="quota-hint muted">{hint}</div>}
    </div>
  )
}

function statusText(s) {
  return s === 'active' ? '正常' : s === 'revoked' ? '已停用' : s || '未知'
}

export default function QuotaPanel({ compact = false }) {
  const [data, setData] = useState(null)
  const [error, setError] = useState('')
  const [updatedAt, setUpdatedAt] = useState('')
  const [refreshing, setRefreshing] = useState(false)

  const load = useCallback(async (manual = false) => {
    if (manual) setRefreshing(true)
    try {
      const d = await userAPI.limits()
      setData(d)
      setError('')
      setUpdatedAt(new Date().toLocaleTimeString('zh-CN', { hour12: false }))
    } catch (e) {
      setError(e.message)
    } finally {
      if (manual) setRefreshing(false)
    }
  }, [])

  useEffect(() => {
    load()
    const timer = setInterval(() => load(), REFRESH_MS)
    return () => clearInterval(timer)
  }, [load])

  if (error && !data) {
    return (
      <div className="card">
        <p className="error">{error}</p>
        <button className="secondary" onClick={() => load(true)}>重试</button>
      </div>
    )
  }
  if (!data) return <div className="card"><p className="muted">额度数据加载中…</p></div>

  if (!data.has_tenant) {
    return (
      <div className="card">
        <h2>额度与用量</h2>
        <p className="muted">你还没有已开通的套餐租户，暂时没有额度数据。{(data.daily || {}).note}</p>
        <Link to="/plans" className="btn">去选择套餐 →</Link>
      </div>
    )
  }

  const monthly = data.monthly || {}
  const daily = data.daily || {}
  const rpm = data.rpm || {}
  const conc = data.concurrency || {}
  const plan = data.plan || {}
  const keys = data.keys || []
  const diagnosis = data.diagnosis || []
  const guard = data.upgrade_guard || {}
  // 点数是内部单位（基准 1 token = 10 点），给限额配一个用户能感知的锚点：
  // 1 元 = 100 万点，一次典型对话约 20,000 点，按统一售价 1 元/百万点折合约 ¥0.02。
  const approxCalls = (credits) => Math.round(Number(credits || 0) / 20000).toLocaleString('zh-CN')
  const dailyHint = (daily.note || '') + (daily.prehold_typical > 0
    ? ` 当前扣点倍率 ${Number(daily.effective_multiplier || 0).toFixed(4)}（兜底 ${Number(daily.fallback_multiplier || 0).toFixed(4)}）：一次请求仅输出部分就预扣约 ${num(daily.prehold_typical)} 点（输入 token 另计）。`
    : '') + (daily.key_limit > 0
    ? ` 单 Key 日上限约等于 ${approxCalls(daily.key_limit)} 次典型对话（每次约 20,000 点）。`
    : '')

  const toolbar = (
    <div className="quota-toolbar">
      <div>
        <span className={`badge ${data.source === 'redis' ? 'ok' : ''}`}>
          {data.source === 'redis' ? '实时口径' : '账单口径'}
        </span>
        <span className="muted"> · {data.timezone_label} · 每 30 秒自动刷新{updatedAt && '，更新于 ' + updatedAt}</span>
      </div>
      <button className="secondary" onClick={() => load(true)} disabled={refreshing}>
        {refreshing ? '刷新中…' : '立即刷新'}
      </button>
    </div>
  )

  const alert = diagnosis.length > 0 && (
    <div className="card quota-alert">
      <h2>当前调用会被限流（429）的原因</h2>
      <ul>{diagnosis.map((x, i) => <li key={i}>{x}</li>)}</ul>
      <p className="muted" style={{ margin: 0 }}>
        额度按下方时间自动重置；如需立刻继续使用，可升级套餐，或改用仍有额度的 API Key。
      </p>
    </div>
  )

  // 升级合并会往月计数器注入折算量，使进度条与升级前连续；绝对「已用」数字会跳变。
  // 单独拆出「折算量 / 真实消耗」，否则用户会误以为凭空多扣了点数。
  const guardCard = guard.active && (
    <div className="card quota-guard">
      <h2>本月已用含「升级折算量」</h2>
      <div className="kv"><span>升级折算量（不是多扣点数）</span><strong>{num(guard.guard_offset)} 点</strong></div>
      <div className="kv"><span>真实调用消耗约</span><span>{num(guard.real_used)} 点</span></div>
      <div className="kv"><span>本月已用（含折算）</span><span>{num(monthly.used)} 点</span></div>
      <div className="kv"><span>次月 1 号起完整额度</span><span>{num(guard.next_month_full)} 点</span></div>
      <p className="quota-footnote muted" style={{ marginTop: 10 }}>{guard.note}</p>
    </div>
  )

  const gauges = (
    <div className="quota-grid">
      <Gauge
        label="本月点数（租户级）"
        headline={monthly.unlimited ? '不限' : monthly.exhausted ? '已用尽' : `${monthly.used_pct}%`}
        pct={monthly.used_pct}
        tone={monthly.exhausted ? 'danger' : monthly.unlimited ? 'muted' : ''}
        left={monthly.unlimited ? `已用 ${num(monthly.used)} 点 · 未设置上限` : `${num(monthly.used)} / ${num(monthly.limit)} 点`}
        right={monthly.unlimited ? '不拦截' : `剩余 ${num(monthly.remaining)} 点`}
        hint={`整个租户共用一份月点数；用尽后所有 Key 都返回 429，次月 1 号重置。${monthly.limit > 0 && !monthly.unlimited ? ` 该额度约等于 ${approxCalls(monthly.limit)} 次典型对话（每次约 20,000 点）。` : ''}${guard.active ? ' 本月已用含升级折算量，详见下方「升级折算」说明。' : ''}`}
      />
      <Gauge
        label="单日点数（每把 Key 独立）"
        headline={daily.exhausted_keys > 0 ? `${daily.exhausted_keys} / ${daily.active_keys} 把已用尽` : daily.blocked_keys > 0 ? `${daily.blocked_keys} 把剩余不足一次请求` : `${Math.round(daily.max_key_pct || 0)}%（最高一把）`}
        pct={daily.max_key_pct}
        tone={daily.exhausted_keys > 0 || daily.blocked_keys > 0 ? 'danger' : ''}
        left={`今日累计 ${num(daily.total_used)} 点`}
        right={daily.key_limit > 0 ? `单 Key 上限 ${num(daily.key_limit)} 点` : '单 Key 不限'}
        hint={dailyHint}
      />
      <Gauge
        label="每分钟请求（RPM）"
        headline={rpm.limit > 0 ? `${num(rpm.used)} / ${num(rpm.limit)}` : '不限'}
        pct={0}
        tone="muted"
        showBar={false}
        left="各 Key 当前合计瞬时值"
        right="单 Key 上限"
        hint={rpm.limit_note}
      />
      <Gauge
        label="并发数"
        headline={conc.limit > 0 ? `${num(conc.used)} / ${num(conc.limit)}` : '不限'}
        pct={0}
        tone="muted"
        showBar={false}
        left="各 Key 当前合计瞬时值"
        right="单 Key 上限"
        hint={conc.limit_note}
      />
    </div>
  )

  if (compact) {
    return (
      <>
        {toolbar}
        {alert}
        {guardCard}
        <div className="card">
          <div className="plan-head">
            <h2>额度与用量</h2>
            <span style={{ flex: 1 }} />
            <Link to="/quota" className="btn secondary">查看完整明细 →</Link>
          </div>
          {gauges}
          <p className="quota-footnote muted" style={{ margin: '14px 0 0' }}>
            每日重置：{data.daily_reset_beijing}（还有 {countdown(data.daily_reset_in_seconds)}） · 每月重置：{data.monthly_reset_beijing} · 套餐：{plan.name || '未设置'}
          </p>
          <p className="quota-footnote muted" style={{ margin: '6px 0 0' }}>{data.source_note}</p>
        </div>
      </>
    )
  }

  return (
    <>
      {toolbar}
      {alert}
      {guardCard}
      <div className="card">
        <div className="plan-head">
          <h2>额度与用量</h2>
          <span style={{ flex: 1 }} />
          <span className="muted">套餐：{plan.name || '未设置'}{plan.price_per_month > 0 && ` · ${plan.currency} ${Number(plan.price_per_month).toFixed(2)}/月`}</span>
        </div>
        {gauges}
      </div>

      <div className="card">
        <h2>重置时间</h2>
        <div className="quota-reset-grid">
          <div className="stat">
            <div className="stat-label">每日额度重置</div>
            <div className="stat-value">{data.daily_reset_beijing}</div>
            <div className="muted">还有 {countdown(data.daily_reset_in_seconds)}</div>
          </div>
          <div className="stat">
            <div className="stat-label">每月额度重置</div>
            <div className="stat-value">{data.monthly_reset_beijing}</div>
            <div className="muted">月点数归零</div>
          </div>
          <div className="stat">
            <div className="stat-label">计费周期起点</div>
            <div className="stat-value">{(data.billing_period_start || '').slice(0, 10)}</div>
            <div className="muted">服务器 {data.timezone}</div>
          </div>
        </div>
        <p className="quota-footnote muted" style={{ margin: '12px 0 0' }}>
          所有重置时间以网关服务器时区为准（{data.timezone_label}），上面同时给出北京时间方便对照。
        </p>
      </div>

      <div className="card table-wrap">
        <h2>每把 API Key 的额度明细</h2>
        <table className="key-table quota-key-table">
          <thead>
            <tr>
              <th>Key 前缀</th><th>状态</th><th>当日点数</th><th>RPM</th><th>并发</th>
              <th>本月点数</th><th>本月请求</th><th>最后调用</th>
            </tr>
          </thead>
          <tbody>
            {keys.map((k) => (
              <tr key={k.id}>
                <td><code>{k.key_prefix}…</code></td>
                <td><span className={`badge ${k.status === 'active' ? 'ok' : ''}`}>{statusText(k.status)}</span></td>
                <td>
                  <div className={k.daily_exhausted ? 'quota-exhausted' : ''}>
                    {k.daily_unlimited ? '不限' : `${num(k.daily_used)} / ${num(k.daily_limit)}`}
                  </div>
                  {!k.daily_unlimited && (
                    <div className="progress progress-sm">
                      <div className="progress-fill" style={{ width: Math.min(100, k.daily_pct || 0) + '%', background: gaugeColor(k.daily_pct || 0, k.daily_exhausted ? 'danger' : '') }} />
                    </div>
                  )}
                  <div className={k.daily_blocked ? 'quota-exhausted' : 'muted'}>
                    {k.daily_unlimited ? '不拦截' : k.daily_exhausted ? '已用尽 · 429' : k.daily_blocked ? `剩余 ${num(k.daily_remaining)} 点 · 不足一次请求` : `剩余 ${num(k.daily_remaining)} 点`}
                  </div>
                </td>
                <td>{k.rpm_limit > 0 ? `${num(k.rpm_used)} / ${num(k.rpm_limit)}` : '不限'}</td>
                <td>{k.concurrency_limit > 0 ? `${num(k.concurrency_used)} / ${num(k.concurrency_limit)}` : '不限'}</td>
                <td>{num(k.month_credits)}</td>
                <td>{num(k.month_requests)}</td>
                <td className="muted">{k.last_used_at ? String(k.last_used_at).slice(0, 16).replace('T', ' ') : '—'}</td>
              </tr>
            ))}
            {keys.length === 0 && <tr><td className="empty" colSpan="8">暂无 API Key</td></tr>}
          </tbody>
        </table>
        <p className="quota-footnote muted" style={{ marginTop: 10 }}>
          日点数、RPM、并发都按每把 Key 独立计数与拦截；本月点数为租户级共用。已停用的 Key 不消耗额度，也不会触发 429。网关在请求入口先预扣本次请求点数，剩余不足一次预扣时即使进度条未满也会返回 429 daily_credits。
        </p>
      </div>

      <div className="card">
        <h2>口径说明</h2>
        <p className="quota-footnote muted">{data.source_note}</p>
        <p className="quota-footnote muted">{data.note}</p>
        <p className="quota-footnote muted">账户余额 {money(data.balance)}，仅用于账单展示，不参与调用拦截。</p>
        {error && <p className="error">{error}（下方为上次成功获取的数据）</p>}
      </div>
    </>
  )
}
