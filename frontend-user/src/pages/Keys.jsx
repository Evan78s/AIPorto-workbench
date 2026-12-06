import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'

const num = (n) => Number(n || 0).toLocaleString('zh-CN')

function statusText(s) {
  return s === 'active' ? '正常' : s === 'revoked' ? '已停用' : s || '未知'
}

// 全局「API Key」页：一个账户只有一把生效 Key，领取 / 轮换都在这里完成。
// 订单详情不再承担发 Key 的职责；升级、降级都沿用这一把 Key。
export default function Keys() {
  const [keys, setKeys] = useState([])
  const [claimable, setClaimable] = useState(null)
  const [password, setPassword] = useState('')
  const [createPassword, setCreatePassword] = useState('')
  const [createName, setCreateName] = useState('')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [msg, setMsg] = useState('')
  const [plain, setPlain] = useState('')
  const [copied, setCopied] = useState(false)

  function reload() {
    return Promise.all([
      userAPI.keys().then((d) => setKeys(d.keys || [])).catch((e) => setError(e.message)),
      userAPI.keysClaimable().then(setClaimable).catch(() => setClaimable({ claimable: false, count: 0 })),
    ])
  }

  useEffect(() => { reload() }, [])

  const active = keys.filter((k) => k.status === 'active')
  const canClaim = !!claimable?.claimable

  function beforeAction() {
    setError(''); setMsg(''); setPlain(''); setCopied(false)
  }

  async function claim() {
    beforeAction(); setBusy('claim')
    try {
      const res = await userAPI.claimKey()
      setPlain(res.api_key_plaintext || '')
      setMsg('✓ ' + (res.note || '已领取 API Key'))
      await reload()
    } catch (err) { setError(err.message) } finally { setBusy('') }
  }

  async function rotate(e) {
    e.preventDefault()
    beforeAction(); setBusy('rotate')
    try {
      const res = await userAPI.rotateKey(password)
      setPlain(res.api_key_plaintext || '')
      setMsg('✓ ' + (res.note || '旧 Key 已停用，新 Key 已生成'))
      setPassword('')
      await reload()
    } catch (err) { setError(err.message) } finally { setBusy('') }
  }

  async function create(e) {
    e.preventDefault()
    beforeAction(); setBusy('create')
    try {
      const res = await userAPI.createKey(createPassword, createName)
      setPlain(res.api_key_plaintext || '')
      setMsg('✓ ' + (res.note || '已创建 API Key'))
      setCreatePassword(''); setCreateName('')
      await reload()
    } catch (err) { setError(err.message) } finally { setBusy('') }
  }

  async function copyKey() {
    if (!plain) return
    try {
      await navigator.clipboard.writeText(plain)
      setCopied(true); setTimeout(() => setCopied(false), 1500)
    } catch { setError('复制失败，请手动选中复制') }
  }

  return (
    <div>
      <h1>API Key</h1>
      <p className="muted">
        一个账户只有<strong>一把生效的 API Key</strong>，也只有一个生效套餐。额度（月点数、当日点数、RPM、并发）全部是<strong>账户级</strong>的：所有 Key 共用同一份额度，不会叠加，也不会出现「不同 Key 额度不同」。
        升级、降级套餐都<strong>沿用这一把 Key</strong>，不会另发新凭据；订单只是购买记录，不再用来领取 Key。
      </p>

      {error && <p className="error" role="alert">{error}</p>}
      {msg && <p className="ok-msg">{msg}</p>}

      <div className="card">
        <div className="plan-head">
          <h2>当前 API Key</h2>
          <span style={{ flex: 1 }} />
          <span className="badge ok">一个账户一把</span>
        </div>
        {active.length > 0 ? (
          <>
            <table className="key-table">
              <thead><tr><th>Key 前缀</th><th>状态</th><th>本月用量</th><th>请求数</th><th>最近使用</th><th>开通时间</th></tr></thead>
              <tbody>
                {keys.map((k) => (
                  <tr key={k.id}>
                    <td><code>{k.key_prefix}…</code></td>
                    <td><span className={`badge ${k.status === 'active' ? 'ok' : ''}`}>{statusText(k.status)}</span></td>
                    <td>{num(k.month_tokens)} tokens</td>
                    <td>{num(k.requests)}</td>
                    <td className="muted">{k.last_used_at ? new Date(k.last_used_at).toLocaleString('zh-CN') : '—'}</td>
                    <td className="muted">{k.created_at ? new Date(k.created_at).toLocaleDateString('zh-CN') : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <p className="muted" style={{ marginTop: 12 }}>
              服务端只保存 Key 摘要，<strong>无法重新显示旧 Key 明文</strong>。明文只在「首次领取 / 创建 / 轮换」时显示一次，请立即保存到安全的地方。
              历史已停用的 Key 记录保留在表中供对账，不会消耗额度，也不会触发 429。
            </p>
          </>
        ) : (
          <p className="muted">当前还没有生效的 API Key。{canClaim ? '你有一份待领取的 Key 明文，点击下方按钮领取。' : '购买套餐并支付成功后系统会自动开通；也可在下方自助创建。'}</p>
        )}

        {canClaim && (
          <div className="card notice" style={{ marginTop: 14 }}>
            <strong>有一份待领取的 API Key 明文</strong>
            <p className="muted" style={{ margin: '6px 0 12px' }}>
              待领取 {num(claimable.count)} 份。领取后明文只显示这一次，系统会同时清空订单里的临时凭据。
            </p>
            <button onClick={claim} disabled={!!busy}>{busy === 'claim' ? '领取中…' : '领取 API Key'}</button>
          </div>
        )}
      </div>

      {plain && (
        <div className="card">
          <h2>请立即保存（仅显示这一次）</h2>
          <div className="new-key-box">
            <p className="muted" style={{ margin: '0 0 6px' }}>API Key 明文：</p>
            <code>{plain}</code>
            <button type="button" className="secondary" onClick={copyKey} style={{ marginTop: 10 }}>
              {copied ? '已复制' : '复制 Key'}
            </button>
          </div>
          <p className="muted" style={{ marginTop: 10 }}>
            把它填到 <Link to="/workbench">模型配置</Link> 或你的 Agent 里；接入方式见 <Link to="/docs">接入指南</Link>。
          </p>
        </div>
      )}

      <div className="card">
        <h2>轮换 API Key</h2>
        <p className="muted">怀疑 Key 泄露或忘记保存时使用。验证当前登录密码后生成新 Key，<strong>旧 Key 立即停用</strong>，请及时更新所有应用配置。轮换不影响套餐、额度与账单，也无需重新购买。</p>
        <form onSubmit={rotate} className="form">
          <label>当前登录密码</label>
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} required autoComplete="current-password" placeholder="输入密码确认是你的操作" />
          <button type="submit" disabled={!!busy} className="danger" style={{ alignSelf: 'flex-start' }}>
            {busy === 'rotate' ? '正在轮换…' : '轮换并生成新 Key'}
          </button>
        </form>
      </div>

      {active.length === 0 && !canClaim && (
        <div className="card">
          <h2>创建 API Key（兜底）</h2>
          <p className="muted">正常情况下购买套餐后系统会自动开通一把 Key。仅当账户一把 Key 都没有时，才需要在这里验证密码自助创建；已有 Key 请用上方「轮换」。</p>
          <form onSubmit={create} className="form">
            <label>当前登录密码</label>
            <input type="password" value={createPassword} onChange={(e) => setCreatePassword(e.target.value)} required autoComplete="current-password" placeholder="当前登录密码" />
            <label>备注名（可选）</label>
            <input value={createName} onChange={(e) => setCreateName(e.target.value)} placeholder="如：我的 Agent" />
            <button type="submit" disabled={!!busy} className="secondary" style={{ alignSelf: 'flex-start' }}>
              {busy === 'create' ? '创建中…' : '创建 Key'}
            </button>
          </form>
        </div>
      )}

      <div className="card">
        <h2>接下来</h2>
        <p className="muted" style={{ marginTop: 0 }}>
          额度是账户级的，换 Key 不会增加额度；需要更多用量请 <Link to="/plans">升级套餐</Link>，用量与 429 原因请到 <Link to="/quota">额度用量</Link> 查看。
        </p>
        <Link to="/workbench" className="btn secondary">模型配置 →</Link>
        <Link to="/quota" className="btn secondary" style={{ marginLeft: 10 }}>额度用量 →</Link>
        <Link to="/docs" className="btn secondary" style={{ marginLeft: 10 }}>接入指南 →</Link>
      </div>
    </div>
  )
}
