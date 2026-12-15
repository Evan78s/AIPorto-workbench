import { useState } from 'react'
import { adminAPI } from '../api'
import { useFetch } from '../components/useFetch'
import { Field, FieldAction } from '../components/Field'

const emptyProvider = { code: '', base_url: '', protocol: 'openai_compatible' }
const emptyKey = { provider_id: '', plain_key: '', name: '', tenant_id: '', priority: 100, weight: 1 }

export default function Providers() {
  const providers = useFetch(() => adminAPI.get('/admin/providers'), [])
  const tenants = useFetch(() => adminAPI.get('/admin/tenants'), [])
  const [provider, setProvider] = useState(emptyProvider)
  const [keyForm, setKeyForm] = useState(emptyKey)
  const [keysFor, setKeysFor] = useState('')
  const keys = useFetch(
    () => (keysFor ? adminAPI.get(`/admin/providers/${keysFor}/keys`) : Promise.resolve([])),
    [keysFor]
  )
  const [msg, setMsg] = useState('')
  const [okMsg, setOkMsg] = useState('')
  const [editing, setEditing] = useState('')
  const [editForm, setEditForm] = useState({ base_url: '', protocol: 'openai_compatible' })

  function notify(err) {
    setOkMsg('')
    setMsg(err.message || String(err))
  }
  function success(text) {
    setMsg('')
    setOkMsg(text)
    setTimeout(() => setOkMsg(''), 4000)
  }

  async function addProvider(e) {
    e.preventDefault()
    try {
      await adminAPI.post('/admin/providers', provider)
      setProvider(emptyProvider)
      providers.reload()
      success('厂商已添加')
    } catch (err) { notify(err) }
  }

  async function addKey(e) {
    e.preventDefault()
    try {
      const res = await adminAPI.post(`/admin/providers/${keyForm.provider_id}/keys`, {
        plain_key: keyForm.plain_key,
        name: keyForm.name,
        tenant_id: keyForm.tenant_id,
        priority: Number(keyForm.priority),
        weight: Number(keyForm.weight),
      })
      setKeyForm({ ...emptyKey, provider_id: keyForm.provider_id })
      if (keysFor === keyForm.provider_id) keys.reload()
      providers.reload()
      success(`密钥已加密入库，掩码 ${res.key_hint}（明文不会再显示）`)
    } catch (err) { notify(err) }
  }

  function startEdit(p) {
    setEditing(p.id)
    setEditForm({ base_url: p.base_url, protocol: p.protocol })
  }

  async function saveEdit(e) {
    e.preventDefault()
    const p = (providers.data || []).find((x) => x.id === editing)
    if (!p) return
    try {
      // 后端 PUT 要求 base_url / protocol / status 三个字段都带上
      await adminAPI.put(`/admin/providers/${editing}`, {
        base_url: editForm.base_url,
        protocol: editForm.protocol,
        status: p.status,
      })
      setEditing('')
      providers.reload()
      success('厂商已更新，路由缓存最多 5 秒后生效')
    } catch (err) { notify(err) }
  }

  async function removeProvider(id, code) {
    if (!window.confirm(`确认停用厂商 ${code}？其所有密钥和路由会一并停用。`)) return
    try {
      await adminAPI.delete(`/admin/providers/${id}`)
      if (keysFor === id) setKeysFor('')
      providers.reload()
      success('厂商已停用')
    } catch (err) { notify(err) }
  }

  async function removeKey(id) {
    if (!window.confirm('确认停用这把厂商密钥？')) return
    try {
      await adminAPI.delete(`/admin/provider-keys/${id}`)
      keys.reload()
      providers.reload()
      success('密钥已停用')
    } catch (err) { notify(err) }
  }

  async function toggleProvider(id, current) {
    const next = current === 'active' ? 'archived' : 'active'
    const p = (providers.data || []).find((x) => x.id === id)
    if (!p) return
    try {
      await adminAPI.put(`/admin/providers/${id}`, { base_url: p.base_url, protocol: p.protocol, status: next })
      providers.reload()
      success(next === 'active' ? '厂商已启用' : '厂商已停用')
    } catch (err) { notify(err) }
  }

  return (
    <>
      <h1>厂商管理</h1>
      <p className="muted">配置上游模型厂商及其 API key。密钥经 AES-256-GCM 加密入库，页面只显示掩码，无法再次查看明文。</p>
      {msg && <div className="error">{msg}</div>}
      {okMsg && <div className="badge active">{okMsg}</div>}

      <div className="card table-wrap">
        <h2>厂商列表</h2>
        <table>
          <thead><tr><th>代号</th><th>API 地址</th><th>协议</th><th>密钥数</th><th>状态</th><th>操作</th></tr></thead>
          <tbody>
            {(providers.data || []).map((p) => (
              <tr key={p.id}>
                <td>{p.code}</td>
                <td>{p.base_url}</td>
                <td>{p.protocol}</td>
                <td>{p.key_count}</td>
                <td>{p.status}</td>
                <td>
                  <button className="secondary" onClick={() => setKeysFor(keysFor === p.id ? '' : p.id)}>密钥</button>{' '}
                  <button className="secondary" onClick={() => startEdit(p)}>编辑</button>{' '}
                  <button className="secondary" onClick={() => toggleProvider(p.id, p.status)}>{p.status === 'active' ? '停用' : '启用'}</button>{' '}
                  <button className="secondary" onClick={() => removeProvider(p.id, p.code)}>删除</button>
                </td>
              </tr>
            ))}
            {providers.data && providers.data.length === 0 && <tr><td colSpan="6" className="empty">暂无厂商，先在下方添加</td></tr>}
          </tbody>
        </table>
      </div>

      {editing && (
        <div className="card">
          <h2>编辑厂商 · {(providers.data || []).find((p) => p.id === editing)?.code || ''}</h2>
          <form onSubmit={saveEdit} className="plan-form">
            <Field label="API 根地址" required hint="厂商的 Base URL，只填版本根，网关会自己拼后续路径">
              <input placeholder="API 根地址" value={editForm.base_url} onChange={(e) => setEditForm({ ...editForm, base_url: e.target.value })} required />
            </Field>
            <Field label="协议" hint="标准协议会自动识别地址末尾的 /v1 /v3 /v4，不再多拼 /v1">
              <select value={editForm.protocol} onChange={(e) => setEditForm({ ...editForm, protocol: e.target.value })}>
                <option value="openai_compatible">openai_compatible（标准，自动识别 /v1 /v3 /v4）</option>
                <option value="openai_compatible_no_v1">openai_compatible_no_v1（强制无 /v1）</option>
              </select>
            </Field>
            <FieldAction><button>保存</button></FieldAction>
            <FieldAction><button type="button" className="secondary" onClick={() => setEditing('')}>取消</button></FieldAction>
          </form>
        </div>
      )}

      {keysFor && (
        <div className="card table-wrap">
          <h2>密钥 · {(providers.data || []).find((p) => p.id === keysFor)?.code || ''}</h2>
          {keys.error && <div className="error">{keys.error}</div>}
          <table>
            <thead><tr><th>名称</th><th>掩码</th><th>优先级</th><th>权重</th><th>归属租户</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              {(keys.data || []).map((k) => (
                <tr key={k.id}>
                  <td>{k.name}</td><td><code>{k.key_hint}</code></td>
                  <td>{k.priority}</td><td>{k.weight}</td>
                  <td>{k.tenant_id || '全局共享'}</td><td>{k.status}</td>
                  <td><button className="secondary" onClick={() => removeKey(k.id)}>停用</button></td>
                </tr>
              ))}
              {keys.data && keys.data.length === 0 && <tr><td colSpan="7" className="empty">该厂商暂无密钥</td></tr>}
            </tbody>
          </table>
        </div>
      )}

      <div className="card">
        <h2>新增厂商</h2>
        <form onSubmit={addProvider} className="plan-form">
          <Field label="厂商代号" required hint="运营后台识别厂商用的唯一编号，英文小写，不暴露给用户" example="如 deepseek">
            <input placeholder="如 deepseek" value={provider.code} onChange={(e) => setProvider({ ...provider, code: e.target.value })} required />
          </Field>
          <Field label="API 根地址" required hint="只填版本根；方舟按量 /api/v3，Agent Plan /api/plan/v3，不能填完整端点" example="如 https://api.deepseek.com">
            <input placeholder="如 https://api.deepseek.com" value={provider.base_url} onChange={(e) => setProvider({ ...provider, base_url: e.target.value })} required />
          </Field>
          <Field label="协议" hint="Claude Code 直连订阅套餐时选 anthropic_messages，其余用标准协议">
            <select value={provider.protocol} onChange={(e) => setProvider({ ...provider, protocol: e.target.value })}>
              <option value="openai_compatible">openai_compatible（标准，自动识别 /v1 /v3 /v4）</option>
              <option value="openai_compatible_no_v1">openai_compatible_no_v1（强制无 /v1）</option>
              <option value="anthropic_messages">anthropic_messages（Anthropic 原生，Claude Code 直连）</option>
            </select>
          </Field>
          <FieldAction><button>添加厂商</button></FieldAction>
        </form>
        <p className="muted">
          常见填法：DeepSeek 地址填 <code>https://api.deepseek.com</code>；方舟按量版填 <code>https://ark.cn-beijing.volces.com/api/v3</code>；
          Agent / Coding Plan 填 <code>.../api/plan/v3</code> 或 <code>.../api/coding/v3</code>。协议用标准 openai_compatible 即可，
          系统会自动识别地址末尾的 /v1 /v3 /v4，不再多拼 /v1。
          <br />订阅套餐若走 <strong>Anthropic 原生</strong>，地址填 <code>.../api/plan</code>（不带 /v3）并选 <code>anthropic_messages</code> 协议，
          网关会纯透传 <code>/v1/messages</code>，让 Claude Code 直连且无协议转换开销。
        </p>
      </div>

      <div className="card">
        <h2>添加厂商密钥</h2>
        <form onSubmit={addKey} className="plan-form">
          <Field label="厂商" required hint="这把密钥属于哪个厂商，只列出 active 厂商">
            <select value={keyForm.provider_id} onChange={(e) => setKeyForm({ ...keyForm, provider_id: e.target.value })} required>
              <option value="">选择厂商</option>
              {(providers.data || []).filter((p) => p.status === 'active').map((p) => (
                <option key={p.id} value={p.id}>{p.code}</option>
              ))}
            </select>
          </Field>
          <Field label="API Key 明文" required hint="只在提交这一刻传入，之后页面只显示掩码，数据库存加密密文">
            <input type="password" placeholder="提交后不可再查看" value={keyForm.plain_key} onChange={(e) => setKeyForm({ ...keyForm, plain_key: e.target.value })} required />
          </Field>
          <Field label="密钥名称" hint="可选，方便在密钥列表里辨认，不参与调用">
            <input placeholder="可选" value={keyForm.name} onChange={(e) => setKeyForm({ ...keyForm, name: e.target.value })} />
          </Field>
          <Field label="归属租户" hint="留空 = 全局共享（所有租户可用）；选了租户则只有该租户的路由能用">
            <select value={keyForm.tenant_id} onChange={(e) => setKeyForm({ ...keyForm, tenant_id: e.target.value })}>
              <option value="">全局共享（所有租户可用）</option>
              {(tenants.data || []).map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
            </select>
          </Field>
          <Field label="优先级" hint="数字越小越优先，同厂商多把密钥时按此顺序取用">
            <input type="number" value={keyForm.priority} onChange={(e) => setKeyForm({ ...keyForm, priority: e.target.value })} />
          </Field>
          <Field label="权重" hint="同优先级密钥之间的负载均衡权重，必须大于 0">
            <input type="number" value={keyForm.weight} onChange={(e) => setKeyForm({ ...keyForm, weight: e.target.value })} />
          </Field>
          <FieldAction><button>加密保存密钥</button></FieldAction>
        </form>
        <p className="muted">留空"归属租户"即全局共享。密钥只在提交这一刻传入，之后页面只显示掩码，数据库存加密后的密文。</p>
      </div>
    </>
  )
}
