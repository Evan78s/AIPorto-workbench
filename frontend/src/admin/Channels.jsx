import { useState } from 'react'
import { adminAPI } from '../api'
import { useFetch } from '../components/useFetch'
import { Field, FieldAction } from '../components/Field'

const empty = {
  name: '', alias: '', base_url: '', protocol: '',
  api_key: '', model: '', priority: 100, enabled: true,
}

const PROTOCOL_LABELS = {
  openai_compatible: 'OpenAI 兼容（标准，自动识别 /v1 /v3 /v4）',
  openai_compatible_no_v1: 'OpenAI 兼容 · 强制无 /v1（特殊上游）',
  anthropic_messages: 'Anthropic Messages 原生（Claude Code 直连网关，零协议转换）',
}

export default function Channels() {
  const channels = useFetch(() => adminAPI.get('/admin/channels'), [])
  const [form, setForm] = useState(empty)
  const [editing, setEditing] = useState(null)
  const [models, setModels] = useState([])
  const [msg, setMsg] = useState('')
  const [okMsg, setOkMsg] = useState('')
  const [busy, setBusy] = useState(false)
  const [testResult, setTestResult] = useState(null)
  const [testingId, setTestingId] = useState(null)
  const [warnMsg, setWarnMsg] = useState('')

  function notify(err) { setOkMsg(''); setMsg(err.message || String(err)) }
  function success(text) {
    setMsg(''); setOkMsg(text)
    setTimeout(() => setOkMsg(''), 4000)
  }

  async function reload() { await channels.reload() }

  async function save(e) {
    e.preventDefault()
    setBusy(true); setMsg(''); setWarnMsg('')
    try {
      const res = await adminAPI.post('/admin/channels', form)
      setWarnMsg(res?.warning || '')
      setForm(empty)
      await reload()
      success('通道已创建')
    } catch (err) { notify(err) } finally { setBusy(false) }
  }

  async function saveEdit(e) {
    e.preventDefault()
    setBusy(true); setMsg(''); setWarnMsg('')
    try {
      const payload = { ...editing }
      if (!payload.api_key) delete payload.api_key // 留空表示保留原 Key
      const res = await adminAPI.put(`/admin/channels/${editing.id}`, payload)
      setWarnMsg(res?.warning || '')
      setEditing(null); setModels([])
      await reload()
      success('通道已更新')
    } catch (err) { notify(err) } finally { setBusy(false) }
  }

  async function activate(c) {
    try {
      await adminAPI.post(`/admin/channels/${c.id}/activate`, {})
      await reload()
      success(`已切换到 ${c.name}`)
    } catch (err) { notify(err) }
  }

  async function remove(c) {
    if (!window.confirm(`确认删除通道「${c.name}」？该通道会立即停止生效。`)) return
    try {
      await adminAPI.delete(`/admin/channels/${c.id}`)
      await reload()
      success('通道已删除')
    } catch (err) { notify(err) }
  }

  async function fetchModels(id) {
    if (!id) return
    setBusy(true); setMsg('')
    try {
      const res = await adminAPI.post(`/admin/channels/${id}/models`, {})
      const list = res.models || []
      setModels(list)
      if (editing && list.length) setEditing((cur) => ({ ...cur, model: list[0] }))
      success(`已拉取 ${list.length} 个模型`)
    } catch (err) { notify(err) } finally { setBusy(false) }
  }

  async function testConnection(c) {
    setTestingId(c.id); setTestResult(null); setMsg('')
    try {
      const res = await adminAPI.post(`/admin/channels/${c.id}/test`, {})
      setTestResult({ ...res, channel: c.name })
    } catch (err) { notify(err) } finally { setTestingId(null) }
  }

  return (
    <>
      <h1>简易设置</h1>
      <p className="muted">
        像 CC Switch 一样配置：一条通道 = 一个模型别名 + 一个上游地址 + 一把 Key + 一个真实模型。
        同一别名下点「切换」即可启用目标通道、自动停用其他通道；改完立即生效。
        原有「厂商管理」「模型路由」两页仍保留，可作为高级设置继续使用，两边数据互通。
        这里建的通道都是<strong>对话能力</strong>（走 /v1/chat/completions、按 token 倍率计费）；
        生图 / 生视频等独立端点请到「模型路由」里选对应能力类型并配按次点数。
      </p>
      {msg && <div className="error" role="alert">{msg}</div>}
      {okMsg && <div className="badge active">{okMsg}</div>}
      {warnMsg && (
        <div className="card" style={{ borderLeft: '4px solid #d97706', marginBottom: 12 }}>
          <strong>配置提醒</strong>
          <p className="muted" style={{ marginTop: 6, marginBottom: 0 }}>{warnMsg}</p>
        </div>
      )}

      {testResult && (
        <div className={`card ${testResult.ok ? 'ok-msg' : 'error'}`}>
          <h2>{testResult.ok ? '✓ 连接成功' : '✗ 连接失败'} · {testResult.channel}</h2>
          <p><strong>请求地址：</strong><code>{testResult.url}</code></p>
          <p><strong>使用 Key：</strong><code>{testResult.key_hint || '(未显示)'}</code>　<strong>真实模型：</strong><code>{testResult.model || '(未设置)'}</code></p>
          {testResult.ok ? (
            <>
              <p><strong>耗时：</strong>{testResult.elapsed_ms} ms</p>
              <p><strong>回复：</strong>{testResult.reply || '(空)'}</p>
              <p>{testResult.message}</p>
            </>
          ) : (
            <>
              {testResult.status && <p><strong>HTTP 状态：</strong>{testResult.status}</p>}
              <p><strong>上游返回：</strong>{testResult.error}</p>
              {testResult.diagnose && <p><strong>诊断：</strong>{testResult.diagnose}</p>}
              <p className="muted">若这里的 Key 尾号和你刚保存的不一致，说明改到了别的通道，或保存时 API Key 输入框留空了（留空代表不修改）。</p>
            </>
          )}
        </div>
      )}

      <div className="card table-wrap">
        <h2>通道列表</h2>
        <table>
          <thead>
            <tr>
              <th>名称</th><th>模型别名</th><th>Base URL</th><th>协议</th>
              <th>真实模型</th><th>Key</th><th>状态</th><th>操作</th>
            </tr>
          </thead>
          <tbody>
            {(channels.data || []).map((c) => (
              <tr key={c.id}>
                <td><strong>{c.name}</strong></td>
                <td><code>{c.alias}</code></td>
                <td className="muted">{c.base_url}</td>
                <td className="muted">{c.protocol === 'anthropic_messages' ? 'Anthropic 原生' : c.protocol === 'openai_compatible_no_v1' ? '无 /v1' : '标准'}</td>
                <td><code>{c.model}</code></td>
                <td className="muted">{c.key_hint || '-'}</td>
                <td>
                  {c.enabled
                    ? <span className="badge active">当前生效</span>
                    : <span className="badge">备用</span>}
                </td>
                <td>
                  {!c.enabled && <button className="secondary" onClick={() => activate(c)}>切换</button>}
                  {c.enabled && <button className="secondary" disabled>使用中</button>}{' '}
                  <button onClick={() => testConnection(c)} disabled={testingId === c.id}>
                    {testingId === c.id ? '测试中…' : '测试连接'}
                  </button>{' '}
                  <button className="secondary" onClick={() => { setEditing({ ...c, api_key: '' }); fetchModels(c.id) }}>编辑</button>{' '}
                  <button className="secondary" onClick={() => remove(c)}>删除</button>
                </td>
              </tr>
            ))}
            {channels.data && channels.data.length === 0 && (
              <tr><td colSpan="8" className="empty">暂无通道，在下方添加第一条</td></tr>
            )}
          </tbody>
        </table>
      </div>

      {editing && (
        <div className="card">
          <h2>编辑通道 · <code>{editing.alias}</code></h2>
          <form onSubmit={saveEdit} className="plan-form">
            <Field label="通道名称" required hint="只用于运营后台辨认这个通道，不暴露给用户" example="如 火山方舟主账号">
              <input placeholder="如 火山方舟主账号" value={editing.name} onChange={(e) => setEditing({ ...editing, name: e.target.value })} required />
            </Field>
            <Field label="模型别名" required hint="客户在 model 里填的名字，会显示在用户端「可用模型」" example="如 ark-code-latest">
              <input placeholder="如 ark-code-latest" value={editing.alias} onChange={(e) => setEditing({ ...editing, alias: e.target.value })} required />
            </Field>
            <Field label="API 地址（Base URL）" required hint="只填版本根，网关会自己拼后面的路径；填完整端点 URL 会拼坏" example="如 https://ark.cn-beijing.volces.com/api/v3">
              <input placeholder="https://ark.cn-beijing.volces.com/api/v3" value={editing.base_url} onChange={(e) => setEditing({ ...editing, base_url: e.target.value })} required />
            </Field>
            <Field label="协议" hint="决定 Claude Code 走纯透传还是双向转换；留空自动识别">
              <select value={editing.protocol} onChange={(e) => setEditing({ ...editing, protocol: e.target.value })}>
                {Object.entries(PROTOCOL_LABELS).map(([v, label]) => <option key={v} value={v}>{label}</option>)}
              </select>
            </Field>
            <Field label="新 API Key" hint="只写不回显；留空则保留原 Key，填了新的会把旧 Key 归档">
              <input type="password" placeholder="留空则保留原 Key" value={editing.api_key} onChange={(e) => setEditing({ ...editing, api_key: e.target.value })} autoComplete="off" />
            </Field>
            <Field label="真实模型名" required hint="发给上游的模型名；订阅套餐必填且必须是套餐清单内的名称">
              <input list="edit-model-list" placeholder="真实模型名" value={editing.model} onChange={(e) => setEditing({ ...editing, model: e.target.value })} required />
              <datalist id="edit-model-list">{models.map((m) => <option key={m} value={m} />)}</datalist>
            </Field>
            <FieldAction><button type="button" className="secondary" onClick={() => fetchModels(editing.id)} disabled={busy}>拉取模型</button></FieldAction>
            <FieldAction><button type="button" className="secondary" onClick={() => setEditing((cur) => ({ ...cur, alias: cur.model }))} disabled={!editing.model}>别名同真实模型</button></FieldAction>
            {models.length > 0 && (
              <div className="model-chip-list" style={{ gridColumn: '1 / -1' }}>
                {models.map((m) => (
                  <button type="button" key={m} className={`model-chip ${editing.model === m ? 'active' : ''}`} onClick={() => setEditing((cur) => ({ ...cur, model: m }))}>{m}</button>
                ))}
              </div>
            )}
            <Field label="优先级" hint="数字越小越优先，同别名多通道时按此排序">
              <input type="number" value={editing.priority} onChange={(e) => setEditing({ ...editing, priority: e.target.value })} />
            </Field>
            <FieldAction><button disabled={busy}>保存</button></FieldAction>
            <FieldAction><button type="button" className="secondary" onClick={() => { setEditing(null); setModels([]) }}>取消</button></FieldAction>
          </form>
          <p className="muted">保存时如果填了新的 API Key，旧 Key 会被归档，不会继续参与调用。</p>
        </div>
      )}

      <div className="card">
        <h2>新增通道</h2>
        <form onSubmit={save} className="plan-form">
          <Field label="通道名称" required hint="只用于运营后台辨认这个通道，不暴露给用户" example="如 DeepSeek 主力">
            <input placeholder="如 DeepSeek 主力" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} required />
          </Field>
          <Field label="模型别名" required hint="客户在 model 里填的名字，会显示在用户端「可用模型」" example="如 deepseek-chat">
            <input placeholder="如 deepseek-chat" value={form.alias} onChange={(e) => setForm({ ...form, alias: e.target.value })} required />
          </Field>
          <Field label="API 地址（Base URL）" required hint="只填版本根；订阅套餐填 /api/plan/v3 或 /api/coding/v3，按量填 /api/v3" example="如 https://api.deepseek.com">
            <input placeholder="https://api.deepseek.com" value={form.base_url} onChange={(e) => setForm({ ...form, base_url: e.target.value })} required />
          </Field>
          <Field label="协议" hint="留空自动识别；Claude Code 直连选「Anthropic Messages 原生」">
            <select value={form.protocol} onChange={(e) => setForm({ ...form, protocol: e.target.value })}>
              <option value="">自动识别协议</option>
              {Object.entries(PROTOCOL_LABELS).map(([v, label]) => <option key={v} value={v}>{label}</option>)}
            </select>
          </Field>
          <Field label="API Key" required hint="只写、提交后不可再查看；用该厂商已保存的密钥">
            <input type="password" placeholder="只写，不回显" value={form.api_key} onChange={(e) => setForm({ ...form, api_key: e.target.value })} required autoComplete="off" />
          </Field>
          <Field label="真实模型名" hint="发给上游的模型名；按量端点留空同别名，订阅套餐必填且必须是套餐清单内的名称">
            <input placeholder="按量端点留空同别名；订阅套餐必填" value={form.model} onChange={(e) => setForm({ ...form, model: e.target.value })} />
          </Field>
          <FieldAction><button type="button" className="secondary" onClick={() => setForm((cur) => ({ ...cur, alias: cur.model }))} disabled={!form.model}>别名同真实模型</button></FieldAction>
          <Field label="优先级" hint="数字越小越优先，同别名多通道时按此排序">
            <input type="number" value={form.priority} onChange={(e) => setForm({ ...form, priority: e.target.value })} />
          </Field>
          <FieldAction><button disabled={busy}>{busy ? '保存中…' : '添加通道'}</button></FieldAction>
        </form>
        <p className="muted">
          <strong>别名可以与厂商真实模型名完全相同</strong>（如 <code>deepseek-chat</code>、<code>ark-code-latest</code>），建议直接用官方名，用户端看到的就是可辨识的模型名。填好真实模型名后点「别名同真实模型」即可一键同步。
          <br />按量计费的火山方舟填 <code>https://ark.cn-beijing.volces.com/api/v3</code>，创建后点「编辑 → 拉取模型」可带出真实模型名。
          <br />若用的是 <strong>Agent Plan / Coding Plan 订阅套餐</strong>，Base URL 填 <code>.../api/plan/v3</code> 或 <code>.../api/coding/v3</code>，协议用「标准」即可（系统自动识别 /v3，不再多拼 /v1）。这类套餐<strong>不支持自动拉取，「真实模型」必填且必须是套餐清单内的名称</strong>（如 <code>ark-code-latest</code>、<code>deepseek-v4-flash</code>、<code>deepseek-v4.1-flash</code>、<code>glm-5.4</code>）——留空回退成 <code>deepseek-flash</code> 这类按量别名，上游会返回 404 <code>UnsupportedModel</code> / <code>does not support the agent plan feature</code>。<strong>官方明确订阅套餐的文本生成模型不可用于对外 API 调用</strong>，用于对外售卖有套餐停用 / 封号风险，生产环境建议改用按量计费端点；改完真实模型名后，还要在「套餐与价格」按新名字配好倍率（漏配会走兜底倍率、用户点数暴涨）。
          <br /><strong>让 Claude Code 直连网关</strong>：新增一条通道，协议选「Anthropic Messages 原生」，Base URL 填订阅套餐的 Anthropic 端点 <code>https://ark.cn-beijing.volces.com/api/plan</code>（或 <code>.../api/coding</code>，不带 /v3），真实模型手动填 <code>ark-code-latest</code>。网关会纯透传、不做协议转换；用户把 <code>ANTHROPIC_BASE_URL</code> 指向 <code>https://gw.aiporto.net</code> 即可，无需 CC Switch。原生协议没有 <code>/models</code> 端点，请用「测试连接」验证。
        </p>
      </div>
    </>
  )
}
