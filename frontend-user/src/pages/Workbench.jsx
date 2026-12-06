import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'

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

// 一屏完成接入：选定模型别名 → 生成配置 → 复制进 Agent；同时集中管理 Key 与查看用量。
export default function Workbench() {
  const [plan, setPlan] = useState(null)
  const [limits, setLimits] = useState(null)
  const [keys, setKeys] = useState([])
  const [models, setModels] = useState([])
  const [config, setConfig] = useState(null)
  const [selected, setSelected] = useState('')
  const [filter, setFilter] = useState('')
  const [copyTip, setCopyTip] = useState('')
  const [error, setError] = useState('')

  const [createPw, setCreatePw] = useState('')
  const [rotatePw, setRotatePw] = useState('')
  const [keyName, setKeyName] = useState('')
  const [busy, setBusy] = useState('')
  const [newKey, setNewKey] = useState('')
  const [actionMsg, setActionMsg] = useState('')

  function reloadKeys() {
    return userAPI.keys().then((d) => setKeys(d.keys || [])).catch(() => {})
  }

  useEffect(() => {
    userAPI.myPlan().then(setPlan).catch((e) => setError(e.message))
    userAPI.limits().then(setLimits).catch(() => {})
    reloadKeys()
    userAPI.models().then((d) => {
      const list = d.models || []
      setModels(list)
      if (list.length && !selected) setSelected(list[0].alias)
    }).catch(() => {})
    userAPI.config().then(setConfig).catch(() => {})
  }, [])

  // 按别名去重，供下拉与列表使用（同一别名多家厂商只显示一次）。
  const aliases = useMemo(() => [...new Set(models.map((m) => m.alias))], [models])
  const visibleAliases = aliases.filter((a) => !filter || a.toLowerCase().includes(filter.toLowerCase()))

  const base = config?.api_base_url || 'https://gw.example.com'
  const chatPath = config?.chat_path || '/v1/chat/completions'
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

  const agentConfig = `API Base URL: ${base}/v1
API Key:       sk-wb-你的APIKey
Model:         ${modelAlias}`

  async function copyText(text, tip) {
    try {
      await navigator.clipboard.writeText(text)
      setCopyTip(tip); setTimeout(() => setCopyTip(''), 1800)
    } catch { setCopyTip('复制失败，请手动选中') }
  }

  async function createKey(e) {
    e.preventDefault()
    setBusy('create'); setActionMsg(''); setNewKey('')
    try {
      const res = await userAPI.createKey(createPw, keyName)
      setNewKey(res.api_key_plaintext || '')
      setActionMsg('✓ ' + (res.note || '已创建新 Key，请立即保存'))
      setCreatePw(''); setKeyName('')
      await reloadKeys()
    } catch (err) { setActionMsg(err.message) } finally { setBusy('') }
  }

  async function rotate(e) {
    e.preventDefault()
    setBusy('rotate'); setActionMsg(''); setNewKey('')
    try {
      const res = await userAPI.rotateKey(rotatePw)
      setNewKey(res.api_key_plaintext || '')
      setActionMsg('✓ ' + (res.note || '已生成新 Key'))
      setRotatePw('')
      await reloadKeys()
    } catch (err) { setActionMsg(err.message) } finally { setBusy('') }
  }

  const limit = Number(plan?.monthly_credit_limit ?? plan?.monthly_token_limit ?? 0)
  const used = Number(plan?.month_credits ?? plan?.month_tokens ?? 0)
  const pct = limit > 0 ? Math.min(100, Math.round(used / limit * 100)) : 0
  const activeKeys = keys.filter((k) => k.status === 'active')

  return (
    <div>
      <h1>模型配置</h1>
      <p className="muted">在这里集中完成接入：选模型、拿 Key、看用量。改完立即生效。</p>
      {error && <div className="card"><p className="error">{error}</p></div>}

      {/* ① 接入配置 */}
      <div className="card">
        <h2>① 接入配置 · 复制到你的 Agent</h2>
        <div className="form-field">
          <label>选择模型名（Model）</label>
          <div className="model-select-row">
            <input placeholder="搜索别名" value={filter} onChange={(e) => setFilter(e.target.value)} />
            <select value={selected} onChange={(e) => setSelected(e.target.value)}>
              {visibleAliases.map((a) => <option key={a} value={a}>{a}</option>)}
            </select>
            <button type="button" className="secondary" onClick={() => copyText(modelAlias, '✓ 模型别名已复制')}>复制别名</button>
          </div>
          <p className="muted">模型名就是代码里填的 <code>model</code> 值（网关里叫别名）；运营方可直接用 <code>deepseek-chat</code> 等厂商官方名，客户端填法与 DeepSeek 官方一致。同一模型名有多家厂商时网关自动分配。共 {aliases.length} 个可用模型。</p>
        </div>
        <div className="kv-table-wrap">
          <table className="kv-table">
            <tbody>
              <tr><th>API Base URL</th><td><code>{base}/v1</code> <button className="copy-btn" onClick={() => copyText(base + '/v1', '✓ Base URL 已复制')}>复制</button></td></tr>
              <tr><th>对话地址</th><td><code>{endpoint}</code></td></tr>
              <tr><th>API Key</th><td>{activeKeys.length
                ? <><code>{activeKeys[0].key_prefix}…</code> <span className="muted">（明文仅创建/轮换时显示一次）</span></>
                : <span className="muted">暂无 Key，请在下方创建</span>}</td></tr>
              <tr><th>模型名（Model）</th><td><code>{modelAlias}</code></td></tr>
            </tbody>
          </table>
        </div>
        <CodeBox title="Agent 通用配置（同 DeepSeek 官方：Base URL + Key + Model）" code={agentConfig} />
        <p className="muted" style={{ marginTop: 8 }}>与 DeepSeek 官方一样是 OpenAI 兼容三项配置，支持自定义 OpenAI 端点的 Agent 都能用。Claude Code 这类只认 Anthropic 协议的客户端也能直连网关：把 <code>ANTHROPIC_BASE_URL</code> 指向 <code>{base}</code>、Token 填同一个 Key，详见 <Link to="/docs">接入指南</Link>。</p>
        <CodeBox title="curl 快速验证" code={curlCode} />
        <p className="muted">完整示例见 <Link to="/docs">接入指南</Link>。程序也可调用 <code>GET /v1/models</code> 自动拉取可用模型名。</p>
      </div>

      {/* ② 可用模型 */}
      <div className="card">
        <h2>② 可用模型</h2>
        <p className="muted">运营方已接入、且你当前账号可调用的全部模型。点击模型名即设为上方接入配置。</p>
        {models.length === 0 ? (
          <p className="empty">暂无可用模型，请联系运营方在后台接入。</p>
        ) : (
          <div className="model-grid">
            {aliases.map((a) => {
              const rows = models.filter((m) => m.alias === a)
              return (
                <div className="model-card" key={a}>
                  <div className="model-card-head">
                    <code className="model-alias">{a}</code>
                    <button className={`copy-btn ${selected === a ? 'active' : ''}`} onClick={() => setSelected(a)}>
                      {selected === a ? '使用中' : '选用'}
                    </button>
                  </div>
                  <div className="model-meta">
                    <div><span>真实模型</span>{[...new Set(rows.map((r) => r.model))].join(' / ')}</div>
                    <div><span>厂商</span>{[...new Set(rows.map((r) => r.provider))].join(' / ')}</div>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* ③ API Key 管理 */}
      <div className="card">
        <h2>③ API Key 管理</h2>
        {keys.length === 0 ? (
          <p className="muted">还没有 API Key。有生效套餐后可在下方创建，或购买套餐由系统自动开通。</p>
        ) : (
          <table className="key-table">
            <thead><tr><th>Key 前缀</th><th>状态</th><th>本月用量</th><th>请求数</th><th>最近使用</th><th>开通时间</th></tr></thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id}>
                  <td><code>{k.key_prefix}…</code></td>
                  <td><span className={`badge ${k.status === 'active' ? 'ok' : ''}`}>{k.status === 'active' ? '正常' : k.status}</span></td>
                  <td>{num(k.month_tokens)} tokens</td>
                  <td>{num(k.requests)}</td>
                  <td className="muted">{k.last_used_at ? new Date(k.last_used_at).toLocaleString() : '—'}</td>
                  <td className="muted">{k.created_at ? new Date(k.created_at).toLocaleDateString() : '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <p className="muted">服务端只保存 Key 摘要，无法重新显示旧 Key 明文。需要新 Key 请在下方创建或轮换。</p>
      </div>

      {/* ④ 创建 / 轮换 */}
      <div className="card">
        <h2>④ 创建或轮换 Key</h2>
        <p className="muted">创建：新增一把 Key（可给不同应用分开用，最多 20 把）。轮换：作废旧 Key 并生成新 Key。两者都需要验证当前登录密码。</p>
        <div className="workbench-actions">
          <form onSubmit={createKey} className="form">
            <label>创建新 Key</label>
            <input type="password" value={createPw} onChange={(e) => setCreatePw(e.target.value)} placeholder="当前登录密码" required autoComplete="current-password" />
            <input value={keyName} onChange={(e) => setKeyName(e.target.value)} placeholder="备注名（可选，如：我的 Agent）" />
            <button type="submit" disabled={!!busy} className="secondary" style={{ alignSelf: 'flex-start' }}>
              {busy === 'create' ? '创建中…' : '创建 Key'}
            </button>
          </form>
          <form onSubmit={rotate} className="form">
            <label>轮换当前 Key（旧 Key 立即失效）</label>
            <input type="password" value={rotatePw} onChange={(e) => setRotatePw(e.target.value)} placeholder="当前登录密码" required autoComplete="current-password" />
            <button type="submit" disabled={!!busy} className="danger" style={{ alignSelf: 'flex-start' }}>
              {busy === 'rotate' ? '轮换中…' : '轮换 Key'}
            </button>
          </form>
        </div>
        {newKey && (
          <div className="new-key-box" style={{ marginTop: 14 }}>
            <p className="muted" style={{ margin: '0 0 6px' }}>新 Key（仅显示这一次，请立即保存）：</p>
            <code>{newKey}</code>
            <button type="button" className="secondary" onClick={() => copyText(newKey, '✓ Key 已复制')} style={{ marginTop: 10 }}>复制 Key</button>
          </div>
        )}
        {actionMsg && <p className={actionMsg.startsWith('✓') ? 'ok-msg' : 'error'}>{actionMsg}</p>}
        {copyTip && <p className="ok-msg">{copyTip}</p>}
      </div>

      {/* ⑤ 套餐用量 */}
      <div className="card">
        <h2>⑤ 套餐与用量</h2>
        {!plan || plan.status === 'none' ? (
          <p className="muted">你还没有购买套餐。<Link to="/plans">去选择套餐 →</Link></p>
        ) : (
          <>
            <div className="plan-head"><h3>{plan.plan}</h3><span className={`badge ${plan.status === 'active' ? 'ok' : ''}`}>{plan.status === 'active' ? '生效中' : plan.status}</span></div>
            <div className="usage-row"><span>本月点数</span><strong>{num(used)} / {num(limit)} 点</strong></div>
            <div className="progress"><div className="progress-fill" style={{ width: pct + '%' }} /></div>
            <div className="usage-row muted"><span>已用 {pct}%</span><span>剩余 {num(plan.remaining_credits ?? plan.remaining_tokens)} 点</span></div>
            <div className="stat-grid">
              <div className="stat"><div className="stat-label">每分钟请求（RPM）</div><div className="stat-value">{num(plan.rpm_limit)}</div></div>
              <div className="stat"><div className="stat-label">并发数</div><div className="stat-value">{num(plan.concurrency_limit)}</div></div>
              <div className="stat"><div className="stat-label">单日点数上限</div><div className="stat-value">{num(plan.daily_token_limit)}</div></div>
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
            <div className="usage-row"><span>今日点数（每把 Key 独立）</span>
              <strong className={limits.daily?.exhausted_keys > 0 ? 'quota-exhausted' : ''}>
                {num(limits.daily?.total_used)} 点
                {limits.daily?.exhausted_keys > 0 && ` · ${limits.daily.exhausted_keys}/${limits.daily.active_keys} 把已用尽`}
              </strong>
            </div>
            <p className="muted" style={{ fontSize: 12, margin: '6px 0' }}>
              单 Key 上限 {limits.daily?.key_limit > 0 ? num(limits.daily.key_limit) + ' 点' : '不限'} ·
              每日重置 {limits.daily_reset_beijing}
              {limits.source === 'ledger' && ' · 当前为账单口径'}
            </p>
          </div>
        )}
        <p className="muted" style={{ marginTop: 12 }}>
          点数 = token × 模型倍率；不同模型扣点速度不同。<strong>单日点数每日零点重置（按每把 Key 独立）、月点数按计费周期重置</strong>（新购 / 升级后从支付日算起，存量套餐仍为次月 1 号），用尽后调用返回 429。
          <Link to="/quota">查看四维度完整额度与每把 Key 明细 →</Link>　需要更多额度？<Link to="/plans">查看套餐 →</Link>
        </p>
      </div>
    </div>
  )
}
