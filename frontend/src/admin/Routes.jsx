import { useState } from 'react'
import { adminAPI } from '../api'
import { useFetch } from '../components/useFetch'

const emptyRoute = { model_alias: '', provider_id: '', model: '', tenant_id: '', priority: 100, model_kind: 'text' }

// 把拉取到的模型显示成可见、可点击的芯片；点一下就填入「真实模型名」。
// 之前只用 <datalist>，那是浏览器原生隐藏下拉，页面上看不到拉取结果。
function ModelPicker({ models, value, onPick, fetched }) {
  if (!fetched) return <p className="muted" style={{ gridColumn: '1 / -1', margin: 0 }}>选好厂商后点「拉取模型」，这里会列出上游返回的模型。</p>
  if (!models.length) return (
    <p className="muted" style={{ gridColumn: '1 / -1', margin: 0 }}>
      该厂商没有返回可拉取的模型（可能不支持 /models 接口，或密钥无效）。可直接在上方输入框手工填写真实模型名。
    </p>
  )
  return (
    <div style={{ gridColumn: '1 / -1' }}>
      <p className="muted" style={{ margin: '4px 0 8px' }}>已拉取 {models.length} 个模型，点击填入：</p>
      <div className="model-chip-list">
        {models.map((m) => (
          <button type="button" key={m} className={`model-chip ${value === m ? 'active' : ''}`} onClick={() => onPick(m)}>{m}</button>
        ))}
      </div>
    </div>
  )
}

// 功能性质下拉：选项文案与用户端「可用模型」的标签同源（GET /admin/model-kinds），
// 不在前端另写一份映射。留空 = 后端按默认「文本对话」落库。
function KindSelect({ value, onChange, kinds }) {
  return (
    <select value={value || ''} onChange={(e) => onChange(e.target.value)}
      title="模型功能性质，会展示在用户端「可用模型」">
      <option value="">默认（文本对话）</option>
      {(kinds || []).map((k) => (
        <option key={k.code} value={k.code} title={k.note}>{k.label}</option>
      ))}
    </select>
  )
}

export default function Routes() {
  const routes = useFetch(() => adminAPI.get('/admin/routes'), [])
  const providers = useFetch(() => adminAPI.get('/admin/providers'), [])
  const tenants = useFetch(() => adminAPI.get('/admin/tenants'), [])
  // 功能性质选项来自后端 internal/modelkind，前后端共用一份文案；
  // 清单接口失败时留「默认」占位，仍可提交（后端按 text 兜底）。
  const kinds = useFetch(() => adminAPI.get('/admin/model-kinds'), [])
  // auto 智能路由的只读状态：网关内置虚拟别名，不需要在这里新增路由行。
  const autoStatus = useFetch(() => adminAPI.get('/admin/auto-route/status'), [])
  // 已就绪场景的中文标签由后端 supported_kinds + kinds 清单推导，不写死「文本/图片理解」，
  // 将来网关补了生图 / 生视频端点，这里会自动跟着变。
  const supportedLabels = (autoStatus.data?.supported_kinds || [])
    .map((k) => (autoStatus.data.kinds || []).find((i) => i.code === k)?.label || k)
    .join(' / ')
  const [form, setForm] = useState(emptyRoute)
  const [editing, setEditing] = useState(null)
  const [msg, setMsg] = useState('')
  const [okMsg, setOkMsg] = useState('')
  const [modelsFor, setModelsFor] = useState('')   // 新增表单当前拉取模型的厂商 id
  const [modelOptions, setModelOptions] = useState([])
  const [editFetched, setEditFetched] = useState(false)
  const [editingModels, setEditingModels] = useState([])

  async function fetchModels(pid, target) {
    if (!pid) { notify(new Error('请先选择厂商')); return }
    try {
      const res = await adminAPI.get(`/admin/providers/${pid}/models`)
      const list = res.models || []
      if (target === 'edit') { setEditingModels(list); setEditFetched(true) }
      else { setModelOptions(list); setModelsFor(pid) }
      success(`已从厂商拉取 ${list.length} 个模型`)
    } catch (err) { notify(err) }
  }

  function notify(err) { setOkMsg(''); setMsg(err.message || String(err)) }
  function success(text) {
    setMsg(''); setOkMsg(text)
    setTimeout(() => setOkMsg(''), 4000)
  }

  async function addRoute(e) {
    e.preventDefault()
    try {
      await adminAPI.post('/admin/routes', form)
      setForm(emptyRoute)
      routes.reload()
      success('路由已添加')
    } catch (err) { notify(err) }
  }

  async function toggle(r) {
    try {
      await adminAPI.put(`/admin/routes/${r.id}`, {
        provider_id: r.provider_id,
        model: r.model,
        priority: Number(r.priority),
        enabled: !r.enabled,
      })
      routes.reload()
      success(r.enabled ? '路由已停用' : '路由已启用')
    } catch (err) { notify(err) }
  }

  async function remove(id) {
    if (!window.confirm('确认删除这条路由？删除后立即生效。')) return
    try {
      await adminAPI.delete(`/admin/routes/${id}`)
      routes.reload()
      success('路由已删除')
    } catch (err) { notify(err) }
  }

  async function saveEdit(e) {
    e.preventDefault()
    try {
      await adminAPI.put(`/admin/routes/${editing.id}`, {
        provider_id: editing.provider_id,
        model: editing.model,
        priority: Number(editing.priority),
        enabled: editing.enabled,
        model_kind: editing.model_kind || 'text',
      })
      setEditing(null)
      routes.reload()
      success('路由已更新')
    } catch (err) { notify(err) }
  }

  return (
    <>
      <h1>模型路由管理</h1>
      <p className="muted">
        客户用别名调用，网关按路由翻译成厂商真实模型。租户专属路由优先于全局路由，可实现"某个客户单独用别的模型"。
        <strong>功能性质</strong>（文本对话 / 图片理解 / 图片生成 / 视频生成 …）在这里配置，会展示到用户端「可用模型」；
        存量路由默认为「文本对话」，接入非文本模型时记得改。
      </p>
      {msg && <div className="error">{msg}</div>}
      {okMsg && <div className="badge active">{okMsg}</div>}

      <div className="card table-wrap">
        <h2>路由列表</h2>
        <table>
          <thead><tr><th>模型别名</th><th>厂商</th><th>真实模型</th><th>功能性质</th><th>作用域</th><th>优先级</th><th>状态</th><th>操作</th></tr></thead>
          <tbody>
            {(routes.data || []).map((r) => (
              <tr key={r.id}>
                <td><code>{r.model_alias}</code></td>
                <td>{r.provider_code}</td>
                <td>{r.model}</td>
                <td>{r.model_kind_label || '文本对话'}</td>
                <td>{r.tenant_id ? '租户专属' : '全局'}</td>
                <td>{r.priority}</td>
                <td>{r.enabled ? '启用' : '停用'}</td>
                <td>
                  <button className="secondary" onClick={() => toggle(r)}>{r.enabled ? '停用' : '启用'}</button>{' '}
                  <button className="secondary" onClick={() => setEditing({ ...r, enabled: r.enabled })}>编辑</button>{' '}
                  <button className="secondary" onClick={() => remove(r.id)}>删除</button>
                </td>
              </tr>
            ))}
            {routes.data && routes.data.length === 0 && <tr><td colSpan="8" className="empty">暂无路由，先在下方添加</td></tr>}
          </tbody>
        </table>
      </div>

      <div className="card">
        <h2>auto 智能路由</h2>
        <p className="muted">
          网关内置虚拟别名 <code>auto</code>：按请求内容识别场景，自动选用该场景下<strong>点数倍率最低</strong>的可用模型，
          点数按<strong>实际切换到的模型</strong>计费，用户不必一直开着高价模型。
          场景由本页配置的「功能性质」（<code>model_kind</code>）决定，无需另建路由或映射表。
        </p>
        {autoStatus.error && <p className="error">状态读取失败：{autoStatus.error}</p>}
        {autoStatus.data && (
          <>
            <p className="muted">
              当前状态：<strong>{autoStatus.data.enabled ? '已启用' : '未启用'}</strong>
              （.env 的 <code>AUTO_ROUTE_ENABLED</code>，默认开启，改后需重启网关）。
              网关端点当前可承接：<strong>{supportedLabels || '—'}</strong>。
              其余场景的模型依然会<strong>自动算入候选队列</strong>（下表「待端点适配」），
              但网关还没有对应端点与异步任务协议，显式指定会返回 400 明确报错、不会静默回落文本。
            </p>
            {autoStatus.data.explicit_route_exists && (
              <p className="error">已存在名为 auto 的真实路由，智能路由不接管，以该路由配置为准。</p>
            )}
            <div className="table-wrap">
              <table>
                <thead><tr><th>场景</th><th>自动选用别名</th><th>输入倍率（约）</th><th>候选模型数</th><th>状态</th></tr></thead>
                <tbody>
                  {(autoStatus.data.targets || []).map((t) => (
                    <tr key={t.kind}>
                      <td>{t.kind_label}</td>
                      <td><code>{t.alias || '—'}</code></td>
                      <td>{t.multiplier}</td>
                      <td>{t.candidates}</td>
                      <td>{t.ready ? <strong>已就绪</strong> : <span className="muted">已入队 · 待端点适配</span>}</td>
                    </tr>
                  ))}
                  {(!autoStatus.data.targets || autoStatus.data.targets.length === 0) && (
                    <tr><td colSpan="5" className="empty">暂无可用路由，auto 请求会返回 404</td></tr>
                  )}
                </tbody>
              </table>
            </div>
            <p className="muted">
              <strong>后台新增模型会自动算入队列</strong>：本页把「功能性质」选成对应类型并配好价格后，
              新模型会在路由缓存（<code>ROUTE_CACHE_TTL</code>，默认 5s）内自动进入该场景候选，
              按倍率升序参与「最便宜」选择，无需改代码、加表或另建映射表；端点补齐后状态自动变为「已就绪」。
            </p>
            <p className="muted">
              客户端可用 <code>X-Aiporto-Kind</code> 请求头显式指定场景
              （<code>{(autoStatus.data.supported_kinds || []).join(' / ')}</code>），
              网关回显 <code>X-Aiporto-Auto-Model</code> 响应头说明实际选中的别名；这两个头不会透传给上游。
              场景没有对应模型时回落「文本对话」；故障转移切到更贵的模型时，结算会按实际命中模型扣点。
              想让某个模型不参与自动选择，停用它的路由即可。
            </p>
          </>
        )}
      </div>

      {editing && (
        <div className="card">
          <h2>编辑路由 · <code>{editing.model_alias}</code></h2>
          <form onSubmit={saveEdit} className="grid cols-4">
            <select value={editing.provider_id} onChange={(e) => {
              setEditing({ ...editing, provider_id: e.target.value, model: '' })
              setEditingModels([]); setEditFetched(false)
            }} required>
              {(providers.data || []).map((p) => <option key={p.id} value={p.id}>{p.code}</option>)}
            </select>
            <button type="button" className="secondary" onClick={() => fetchModels(editing.provider_id, 'edit')}>拉取模型</button>
            <input list="edit-model-list" placeholder="真实模型名（可从拉取结果选）" value={editing.model} onChange={(e) => setEditing({ ...editing, model: e.target.value })} required />
            <datalist id="edit-model-list">
              {editingModels.map((m) => <option key={m} value={m} />)}
            </datalist>
            <ModelPicker models={editingModels} value={editing.model} onPick={(m) => setEditing({ ...editing, model: m })} fetched={editFetched} />
            <input type="number" placeholder="优先级" value={editing.priority} onChange={(e) => setEditing({ ...editing, priority: e.target.value })} />
            <KindSelect value={editing.model_kind} onChange={(v) => setEditing({ ...editing, model_kind: v })} kinds={kinds.data?.kinds} />
            <select value={editing.enabled ? '1' : '0'} onChange={(e) => setEditing({ ...editing, enabled: e.target.value === '1' })}>
              <option value="1">启用</option><option value="0">停用</option>
            </select>
            <button>保存</button>
            <button type="button" className="secondary" onClick={() => setEditing(null)}>取消</button>
          </form>
        </div>
      )}

      <div className="card">
        <h2>新增路由</h2>
        <form onSubmit={addRoute} className="grid cols-3">
          <input placeholder="客户用的别名，如 deepseek-chat" value={form.model_alias} onChange={(e) => setForm({ ...form, model_alias: e.target.value })} required />
          <select value={form.provider_id} onChange={(e) => {
            setForm({ ...form, provider_id: e.target.value, model: '' })
            setModelOptions([]); setModelsFor('')
          }} required>
            <option value="">选择厂商</option>
            {(providers.data || []).filter((p) => p.status === 'active').map((p) => <option key={p.id} value={p.id}>{p.code}</option>)}
          </select>
          <button type="button" className="secondary" onClick={() => fetchModels(form.provider_id, 'new')}>拉取模型</button>
          <input list="new-model-list" placeholder="真实模型名（先拉模型再选）" value={form.model} onChange={(e) => setForm({ ...form, model: e.target.value })} required />
          <button type="button" className="secondary" onClick={() => setForm((cur) => ({ ...cur, model_alias: cur.model }))} disabled={!form.model}>别名同真实模型</button>
          <datalist id="new-model-list">
            {modelsFor === form.provider_id && modelOptions.map((m) => <option key={m} value={m} />)}
          </datalist>
          <ModelPicker models={modelsFor === form.provider_id ? modelOptions : []} value={form.model} onPick={(m) => setForm({ ...form, model: m })} fetched={modelsFor === form.provider_id} />
          <select value={form.tenant_id} onChange={(e) => setForm({ ...form, tenant_id: e.target.value })}>
            <option value="">全局（所有租户）</option>
            {(tenants.data || []).map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
          </select>
          <input type="number" placeholder="优先级" value={form.priority} onChange={(e) => setForm({ ...form, priority: e.target.value })} />
          <KindSelect value={form.model_kind} onChange={(v) => setForm({ ...form, model_kind: v })} kinds={kinds.data?.kinds} />
          <button>添加路由</button>
        </form>
        <p className="muted">先选厂商再点「拉取模型」，网关会用该厂商已保存的密钥调用上游 <code>/models</code> 接口，把模型列表填进输入框的候选项，选中后即为真实模型名。部分厂商不提供该接口，可手工填写。<strong>别名可以与真实模型名完全相同</strong>（如 <code>deepseek-chat</code>），填好后点「别名同真实模型」一键同步，用户端会直接显示厂商官方名，便于识别。同一别名可配多条路由指向不同厂商，网关按优先级做负载均衡与失败转移；租户专属路由优先于全局路由。<br />
        <strong>功能性质</strong>只用于用户端展示与筛选，不改变路由选择、鉴权或点数计费；选项文案由后端统一提供。
        图片 / 视频 / 语音等非对话类模型，请先确认上游端点与网关协议兼容再上架，避免用户端标注了能力却调不通。</p>
      </div>
    </>
  )
}
