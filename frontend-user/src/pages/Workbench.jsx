import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'
import { DISPLAY_PROVIDER } from '../branding'

const num = (n) => Number(n || 0).toLocaleString()

function CodeBox({ title, code }) {
  const [copied, setCopied] = useState(false)
  function copy() {
    navigator.clipboard?.writeText(code).then(() => {
      setCopied(true); setTimeout(() => setCopied(false), 1500)
    }).catch(() => {})
  }
  return (
    <div className="code-block">
      <div className="code-head">
        <span>{title}</span>
        <button className="copy-btn" onClick={copy}>{copied ? '已复制' : '复制'}</button>
      </div>
      <pre><code>{code}</code></pre>
    </div>
  )
}

// 一屏完成接入：选定模型别名 → 生成配置 → 复制进 Agent。
// API Key 的领取 / 轮换统一收敛到全局 /keys 页，套餐与额度分别到 /plans、/quota。
export default function Workbench() {
  const [plan, setPlan] = useState(null)
  const [limits, setLimits] = useState(null)
  const [models, setModels] = useState([])
  const [config, setConfig] = useState(null)
  const [selected, setSelected] = useState('')
  const [filter, setFilter] = useState('')
  const [copyTip, setCopyTip] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    userAPI.myPlan().then(setPlan).catch((e) => setError(e.message))
    userAPI.limits().then(setLimits).catch(() => {})
    userAPI.models().then((d) => {
      const list = d.models || []
      setModels(list)
      if (list.length && !selected) setSelected(list[0].alias)
    }).catch(() => {})
    userAPI.config().then(setConfig).catch(() => {})
  }, [])

  // 按别名去重，供下拉与列表使用（同一别名挂多个上游通道只显示一次）。
  const aliases = useMemo(() => [...new Set(models.map((m) => m.alias))], [models])
  // 功能性质按别名合并去重，标签文案同样由后端下发（与 /models 页同源）。
  const kindByAlias = useMemo(() => {
    const m = new Map()
    for (const r of models) {
      if (!m.has(r.alias)) m.set(r.alias, [])
      const code = r.kind || 'text'
      if (!m.get(r.alias).some((k) => k.code === code)) {
        m.get(r.alias).push({ code, label: r.kind_label || '文本对话', note: r.kind_note || '' })
      }
    }
    return m
  }, [models])
  // 支持的输入模态同样按别名合并去重，文案由后端下发（与 /models 页同源）。
  const modalityByAlias = useMemo(() => {
    const m = new Map()
    for (const r of models) {
      if (!m.has(r.alias)) m.set(r.alias, [])
      const codes = r.input_modalities || []
      const labels = r.input_modality_labels || []
      codes.forEach((code, i) => {
        if (!m.get(r.alias).some((x) => x.code === code)) {
          m.get(r.alias).push({ code, label: labels[i] || code })
        }
      })
    }
    return m
  }, [models])
  const visibleAliases = aliases.filter((a) => !filter || a.toLowerCase().includes(filter.toLowerCase()))

  const base = config?.api_base_url || 'https://gw.example.com'
  const chatPath = config?.chat_path || '/v1/chat/completions'
  const openaiBase = config?.openai_base_url || base + '/v1'
  const anthropicBase = config?.anthropic_base_url || base
  const messagesPath = config?.messages_path || '/v1/messages'
  const endpoint = base + chatPath
  const modelAlias = selected || '你的模型别名'

  const curlCode = `curl ${endpoint} \\
  -H "Authorization: Bearer sk-wb-你的APIKey" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "${modelAlias}",
    "messages": [{"role": "user", "content": "你好"}],
    "stream": false
  }'`

  const agentConfig = `API Base URL: ${openaiBase}
API Key:       sk-wb-你的APIKey
Model:         ${modelAlias}`

  const claudeConfig = `ANTHROPIC_BASE_URL: ${anthropicBase}
ANTHROPIC_AUTH_TOKEN: sk-wb-你的APIKey
ANTHROPIC_MODEL: ${modelAlias}`

  async function copyText(text, tip) {
    try {
      await navigator.clipboard.writeText(text)
      setCopyTip(tip); setTimeout(() => setCopyTip(''), 1800)
    } catch { setCopyTip('复制失败，请手动选中') }
  }

  const limit = Number(plan?.monthly_credit_limit ?? plan?.monthly_token_limit ?? 0)
  const used = Number(plan?.month_credits ?? plan?.month_tokens ?? 0)
  const pct = limit > 0 ? Math.min(100, Math.round(used / limit * 100)) : 0

  return (
    <div>
      <h1>模型配置</h1>
      <p className="muted">在这里选模型、复制接入配置、看用量。API Key 统一在 <Link to="/keys">API Key 页</Link> 获取与轮换，套餐在 <Link to="/plans">套餐</Link>，额度在 <Link to="/quota">额度用量</Link>。改完立即生效。</p>
      {error && <div className="card"><p className="error">{error}</p></div>}

      {/* ① 接入配置 */}
      <div className="card">
        <h2>① 接入配置 · 复制到你的 Agent</h2>
        <div className="form-field">
          <label>选择模型名（Model）</label>
          <div className="model-select-row">
            <input placeholder="搜索别名" value={filter} onChange={(e) => setFilter(e.target.value)} />
            <select value={selected} onChange={(e) => setSelected(e.target.value)}>
              {visibleAliases.map((a) => (
                <option key={a} value={a}>
                  {a}（{(kindByAlias.get(a) || []).map((k) => k.label).join(' / ') || '文本对话'}）
                </option>
              ))}
            </select>
            <button type="button" className="secondary" onClick={() => copyText(modelAlias, '✓ 模型别名已复制')}>复制别名</button>
          </div>
          <p className="muted">模型名就是代码里填的 <code>model</code> 值（网关里叫别名），由网关映射到真实模型；运营方也可用 <code>deepseek-chat</code> 等官方名，客户端填法与 DeepSeek 官方一致。厂商统一显示为 <strong>{DISPLAY_PROVIDER}</strong>，同一模型名有多个通道时网关自动分配。下拉里的括号标注了<strong>功能性质</strong>（文本对话 / 图片生成 / 视频生成 …），完整能力说明见 <Link to="/models">可用模型</Link>。共 {aliases.length} 个可用模型。</p>
        </div>
        <div className="kv-table-wrap">
          <table className="kv-table">
            <tbody>
              <tr><th>API Base URL<br /><span className="muted">OpenAI 兼容客户端</span></th><td><code>{openaiBase}</code> <button className="copy-btn" onClick={() => copyText(openaiBase, '✓ Base URL 已复制')}>复制</button><div className="muted">带 <code>/v1</code>；客户端自己拼 <code>/chat/completions</code>、<code>/models</code></div></td></tr>
              <tr><th>ANTHROPIC_BASE_URL<br /><span className="muted">Claude Code / CC Switch</span></th><td><code>{anthropicBase}</code> <button className="copy-btn" onClick={() => copyText(anthropicBase, '✓ Claude Code 地址已复制')}>复制</button><div className="muted"><strong>不带 <code>/v1</code></strong>；Claude Code 自己拼 <code>{messagesPath}</code></div></td></tr>
              <tr><th>对话地址</th><td><code>{endpoint}</code></td></tr>
              <tr><th>API Key</th><td><Link to="/keys">到「API Key」页领取或轮换 →</Link> <span className="muted">（明文只在领取 / 创建 / 轮换时显示一次；一个账户只有一把，升级、降级都沿用）</span></td></tr>
              <tr><th>模型名（Model）</th><td><code>{modelAlias}</code></td></tr>
            </tbody>
          </table>
        </div>
        <div className="config-callout">
          <strong>两类地址别混用</strong>：带 <code>/v1</code> 的 <code>{openaiBase}</code> 给 OpenAI 兼容 Agent（Cursor、Cline、Cherry Studio、OpenAI SDK 等）；<strong>不带 <code>/v1</code></strong> 的 <code>{anthropicBase}</code> 给 Claude Code / CC Switch 的 Claude Code 供应商。口诀 <code>填的地址 + 客户端自己拼的路径 = /v1/xxx</code>；别填用户中心域名 <code>https://www.aiporto.net</code>（返回网页 HTML 而非 JSON）。完整对照见 <Link to="/docs">接入指南 · 配置速查</Link>。
        </div>
        <CodeBox title="OpenAI 兼容 Agent 配置（同 DeepSeek 官方：Base URL + Key + Model）" code={agentConfig} />
        <CodeBox title="Claude Code / CC Switch 配置（ANTHROPIC_* 环境变量）" code={claudeConfig} />
        <p className="muted" style={{ marginTop: 8 }}>上面两段分别复制到对应客户端；两段用的是同一把 <code>sk-wb-</code> Key 与同一个模型别名。Claude Code 直连时无需本地协议转换代理，详见 <Link to="/docs">接入指南</Link>。</p>
        <CodeBox title="curl 快速验证" code={curlCode} />
        <p className="muted">完整示例见 <Link to="/docs">接入指南</Link>。程序也可调用 <code>GET /v1/models</code> 自动拉取可用模型名。</p>
      </div>

      {/* ② 可用模型 */}
      <div className="card">
        <h2>② 可用模型</h2>
        <p className="muted">运营方已接入、且你当前账号可调用的全部模型，标签说明每个模型的<strong>功能性质</strong>与<strong>支持的输入模态</strong>；点击「选用」即设为上方接入配置，完整能力说明与按类型筛选见 <Link to="/models">可用模型</Link>。</p>
        {models.length === 0 ? (
          <p className="empty">暂无可用模型，请联系运营方在后台接入。</p>
        ) : (
          <div className="model-grid">
            {aliases.map((a) => {
              const rows = models.filter((m) => m.alias === a)
              const kinds = kindByAlias.get(a) || []
              const mods = modalityByAlias.get(a) || []
              return (
                <div className="model-card" key={a}>
                  <div className="model-card-head">
                    <code className="model-alias">{a}</code>
                    <button className={`copy-btn ${selected === a ? 'active' : ''}`} onClick={() => setSelected(a)}>
                      {selected === a ? '使用中' : '选用'}
                    </button>
                  </div>
                  <div className="kind-badges">
                    {kinds.map((k) => (
                      <span key={k.code} className={`kind-badge kind-${k.code}`} title={k.note}>{k.label}</span>
                    ))}
                  </div>
                  <div className="modality-badges">
                    <span className="muted">支持输入：</span>
                    {mods.length ? mods.map((m) => (
                      <span key={m.code} className={`modality-badge modality-${m.code}`}>{m.label}</span>
                    )) : <span className="muted">文本</span>}
                  </div>
                  <div className="model-meta">
                    <div><span>真实模型</span>{[...new Set(rows.map((r) => r.model))].join(' / ')}</div>
                    <div><span>厂商</span>{DISPLAY_PROVIDER}</div>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* ③ 套餐与用量 */}
      <div className="card">
        <h2>③ 套餐与用量</h2>
        {!plan || plan.status === 'none' ? (
          <p className="muted">你还没有购买套餐。<Link to="/plans">去选择套餐 →</Link></p>
        ) : (
          <>
            <div className="plan-head"><h3>{plan.plan}</h3><span className={`badge ${plan.status === 'active' ? 'ok' : ''}`}>{plan.status === 'active' ? '生效中' : plan.status}</span></div>
            <div className="usage-row"><span>本月点数（账户级）</span><strong>{num(used)} / {num(limit)} 点</strong></div>
            <div className="progress"><div className="progress-fill" style={{ width: pct + '%' }} /></div>
            <div className="usage-row muted"><span>已用 {pct}%</span><span>剩余 {num(plan.remaining_credits ?? plan.remaining_tokens)} 点</span></div>
            <div className="stat-grid">
              <div className="stat"><div className="stat-label">每分钟请求（RPM）</div><div className="stat-value">{num(plan.rpm_limit)}</div></div>
              <div className="stat"><div className="stat-label">并发数</div><div className="stat-value">{num(plan.concurrency_limit)}</div></div>
              <div className="stat"><div className="stat-label">账户当日点数上限</div><div className="stat-value">{num(plan.daily_token_limit)}</div></div>
              <div className="stat"><div className="stat-label">套餐月费</div><div className="stat-value">{plan.currency} {Number(plan.price_per_month || 0).toFixed(2)}</div></div>
            </div>
          </>
        )}
        {limits?.has_tenant && (
          <div className="workbench-quota" style={{ marginTop: 16 }}>
            {(limits.diagnosis || []).length > 0 && (
              <div className="quota-alert" style={{ borderRadius: 8, padding: 12, marginBottom: 12 }}>
                <strong>当前调用会被限流（429）：</strong>
                <ul style={{ margin: '8px 0 0', paddingLeft: 20, lineHeight: 1.7, fontSize: 13 }}>
                  {(limits.diagnosis || []).map((x, i) => <li key={i}>{x}</li>)}
                </ul>
              </div>
            )}
            <div className="usage-row"><span>今日点数（账户级 · 所有 Key 共用）</span>
              <strong className={limits.daily?.exhausted_keys > 0 ? 'quota-exhausted' : ''}>
                {num(limits.daily?.total_used)} 点
                {limits.daily?.exhausted_keys > 0 && ' · 已用尽'}
              </strong>
            </div>
            <p className="muted" style={{ fontSize: 12, margin: '6px 0' }}>
              账户日上限 {limits.daily?.key_limit > 0 ? num(limits.daily.key_limit) + ' 点' : '不限'} ·
              每日重置 {limits.daily_reset_beijing}
              {limits.source === 'ledger' && ' · 当前为账单口径'}
            </p>
          </div>
        )}
        <p className="muted" style={{ marginTop: 12 }}>
          点数 = token × 模型倍率；不同模型扣点速度不同。<strong>四个维度额度全部账户级共用一份，不是每把 Key 各一份</strong>；当日点数每日零点重置，月点数按计费周期重置（新购 / 升级后从支付日算起，存量套餐仍为次月 1 号），用尽后调用返回 429。
          <Link to="/quota">查看四维度完整额度 →</Link>　需要更多额度？<Link to="/plans">升级 / 降级套餐 →</Link>
        </p>
        {copyTip && <p className="ok-msg">{copyTip}</p>}
      </div>
    </div>
  )
}
