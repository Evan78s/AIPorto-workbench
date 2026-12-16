import { useEffect, useState } from 'react'
import { adminAPI } from '../api'
import { useFetch } from '../components/useFetch'
import { Field, FieldAction } from '../components/Field'

const emptyRoute = {
  model_alias: '', provider_id: '', model: '', tenant_id: '', priority: 100,
  model_kind: 'text', input_modalities: ['text'],
  capability: 'chat', endpoint_path: '', credits_per_call: 0,
}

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

// 支持的输入模态多选：选项文案与用户端「可用模型」同源（GET /admin/modalities）。
// auto 用它做「请求所需模态 ⊆ 模型能力」的覆盖匹配，必须逐模型配置。
function ModalityCheckboxes({ value, onChange, modalities }) {
  const selected = Array.isArray(value) ? value : ['text']
  return (
    <div style={{ gridColumn: '1 / -1' }} className="modality-picker">
      <span className="muted">支持的输入模态：</span>
      {(modalities || []).map((m) => (
        <label key={m.code} title={m.note} style={{ marginRight: 14, cursor: 'pointer' }}>
          <input type="checkbox" checked={selected.includes(m.code)} onChange={(e) => {
            const next = e.target.checked ? [...selected, m.code] : selected.filter((c) => c !== m.code)
            onChange(next.length ? next : ['text'])
          }} /> {m.label}
        </label>
      ))}
      <span className="muted">（auto 按请求所需模态选能覆盖、且当前策略打分最高的模型）</span>
    </div>
  )
}

// 能力类型下拉：决定走哪个网关端点、哪套计费，以及是否参与 auto / 拨测。
// 选项、端点路径模板与计费说明都来自 GET /admin/capabilities（internal/capability）。
function CapabilitySelect({ value, onChange, capabilities }) {
  return (
    <select value={value || 'chat'} onChange={(e) => onChange(e.target.value)}
      title="能力类型：决定该路由走哪个端点与计费口径">
      {(capabilities || []).map((c) => (
        <option key={c.code} value={c.code} title={c.note}>{c.label}</option>
      ))}
    </select>
  )
}

// 策略分数保留 1 位小数，避免浮点长尾撑坏表格；文案与权重由后端下发。
function fmtScore(v) { return Number(v || 0).toFixed(1) }

export default function Routes() {
  const routes = useFetch(() => adminAPI.get('/admin/routes'), [])
  const providers = useFetch(() => adminAPI.get('/admin/providers'), [])
  const tenants = useFetch(() => adminAPI.get('/admin/tenants'), [])
  // 功能性质选项来自后端 internal/modelkind，前后端共用一份文案；
  // 清单接口失败时留「默认」占位，仍可提交（后端按 text 兜底）。
  const kinds = useFetch(() => adminAPI.get('/admin/model-kinds'), [])
  // 输入模态选项来自后端 internal/modality，前后端共用一份文案。
  const modalities = useFetch(() => adminAPI.get('/admin/modalities'), [])
  // 能力类型与 Base URL 推荐值来自 internal/capability，前后端共用一份文案。
  const capabilities = useFetch(() => adminAPI.get('/admin/capabilities'), [])
  // auto 智能路由的只读状态：网关内置虚拟别名，不需要在这里新增路由行。
  const autoStatus = useFetch(() => adminAPI.get('/admin/auto-route/status'), [])
  // 已登记模态的中文标签由后端 supported_modalities + modalities 清单推导，
  // 不写死「文本 / 图片」，将来网关适配音频 / 视频端点时这里自动跟着变。
  const supportedLabels = (autoStatus.data?.supported_modalities || [])
    .map((m) => (autoStatus.data.modalities || []).find((i) => i.code === m)?.label || m)
    .join(' / ')
  const [form, setForm] = useState(emptyRoute)
  const [editing, setEditing] = useState(null)
  const [msg, setMsg] = useState('')
  const [okMsg, setOkMsg] = useState('')
  const [warnMsg, setWarnMsg] = useState('')
  const [modelsFor, setModelsFor] = useState('')   // 新增表单当前拉取模型的厂商 id
  const [modelOptions, setModelOptions] = useState([])
  const [editFetched, setEditFetched] = useState(false)
  const [editingModels, setEditingModels] = useState([])
  // 后台可选的智能调度策略（A 效果+速度 / B 效果+费用）与路由定时拨测设置。
  // 草稿由 status 接口同步，保存后随路由缓存生效；策略清单文案来自后端。
  const [strategyDraft, setStrategyDraft] = useState('')
  const [probeEnabled, setProbeEnabled] = useState(true)
  const [probeInterval, setProbeInterval] = useState(300)
  const [savingConfig, setSavingConfig] = useState(false)
  useEffect(() => {
    if (!autoStatus.data) return
    setStrategyDraft(autoStatus.data.strategy || '')
    setProbeEnabled(autoStatus.data.probe_enabled !== false)
    setProbeInterval(autoStatus.data.probe_interval_seconds || 300)
  }, [autoStatus.data])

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

  function notify(err) { setOkMsg(''); setWarnMsg(''); setMsg(err.message || String(err)) }
  function success(text) {
    setMsg(''); setOkMsg(text)
    setTimeout(() => setOkMsg(''), 4000)
  }

  async function addRoute(e) {
    e.preventDefault()
    try {
      const res = await adminAPI.post('/admin/routes', form)
      setWarnMsg(res?.warning || '')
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
      const res = await adminAPI.put(`/admin/routes/${editing.id}`, {
        provider_id: editing.provider_id,
        model: editing.model,
        priority: Number(editing.priority),
        enabled: editing.enabled,
        model_kind: editing.model_kind || 'text',
        input_modalities: editing.input_modalities || ['text'],
        capability: editing.capability || 'chat',
        endpoint_path: editing.endpoint_path || '',
        credits_per_call: Number(editing.credits_per_call || 0),
      })
      setWarnMsg(res?.warning || '')
      setEditing(null)
      routes.reload()
      success('路由已更新')
    } catch (err) { notify(err) }
  }

  async function saveConfig(e) {
    e.preventDefault()
    if (!strategyDraft) { notify(new Error('请先选择一个智能调度策略')); return }
    setSavingConfig(true)
    try {
      await adminAPI.put('/admin/auto-route/config', {
        strategy: strategyDraft,
        probe_enabled: probeEnabled,
        probe_interval_seconds: Number(probeInterval),
      })
      autoStatus.reload()
      success('智能调度策略与拨测设置已保存，随路由缓存（默认 5s）生效')
    } catch (err) { notify(err) }
    finally { setSavingConfig(false) }
  }

  return (
    <>
      <h1>模型路由管理</h1>
      <p className="muted">
        客户用别名调用，网关按路由翻译成厂商真实模型。租户专属路由优先于全局路由，可实现"某个客户单独用别的模型"。
        <strong>功能性质</strong>（文本对话 / 图片理解 / 图片生成 / 视频生成 …）在这里配置，会展示到用户端「可用模型」；
        <strong>支持的输入模态</strong>决定 auto 智能路由能否选中该模型，能力分档（如「文本+图片」与「文本+图片+音频+视频」）逐模型勾选。
        存量路由默认为「文本对话 + 仅文本输入」，接入多模态模型时记得改。
        <strong>能力类型</strong>决定这条路由走哪个网关端点与哪套计费（对话按 token 倍率、生图 / 生视频按次点数），
        详见下方「能力端点配置」。<strong>只改「功能性质」不会让任何 URL 变化</strong>：客户端调用地址固定，
        列表「能力 / 端点」列显示的网关对外端点与网关内部拼出的上游地址，都由「能力类型」决定。
      </p>
      {msg && <div className="error">{msg}</div>}
      {okMsg && <div className="badge active">{okMsg}</div>}
      {warnMsg && (
        <div className="card" style={{ borderLeft: '4px solid #d97706', marginBottom: 12 }}>
          <strong>配置提醒</strong>
          <p className="muted" style={{ marginTop: 6, marginBottom: 0, whiteSpace: 'pre-line' }}>{warnMsg}</p>
        </div>
      )}

      <div className="card table-wrap">
        <h2>路由列表</h2>
        <table>
          <thead><tr><th>模型别名</th><th>厂商</th><th>真实模型</th><th title="网关对外端点：由「能力类型」决定，与「功能性质」无关；不是厂商上游地址">能力 / 端点</th><th>功能性质</th><th>支持输入</th><th>端点路径覆盖</th><th>按次点数</th><th>作用域</th><th>优先级</th><th>状态</th><th>操作</th></tr></thead>
          <tbody>
            {(routes.data || []).map((r) => (
              <tr key={r.id}>
                <td><code>{r.model_alias}</code></td>
                <td>{r.provider_code}</td>
                <td>{r.model}</td>
                <td title={(capabilities.data?.capabilities || []).find((c) => c.code === r.capability)?.note || ''}>
                  {r.capability_label || '对话与文本生成'}
                  <div className="muted"><code>{(capabilities.data?.capabilities || []).find((c) => c.code === r.capability)?.endpoint || '/v1/chat/completions'}</code></div>
                </td>
                <td>{r.model_kind_label || '文本对话'}</td>
                <td>{(r.input_modality_labels || ['文本']).join(' / ')}</td>
                <td>{r.endpoint_path ? <code>{r.endpoint_path}</code> : <span className="muted">内置模板</span>}</td>
                <td>{r.capability === 'chat' ? '—' : (r.credits_per_call || <span className="muted">未配置</span>)}</td>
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
            {routes.data && routes.data.length === 0 && <tr><td colSpan="12" className="empty">暂无路由，先在下方添加</td></tr>}
          </tbody>
        </table>
      </div>

      <div className="card">
        <h2>auto 智能路由</h2>
        <p className="muted">
          网关内置虚拟别名 <code>auto</code>：从请求体提取<strong>所需输入模态</strong>，
          在本页配置的「支持的输入模态」里找<strong>能覆盖该集合</strong>的模型，
          再按下方<strong>后台选定的智能调度策略</strong>对效果、速度 / 费用加权打分，取分最高的；
          点数按<strong>实际切换到的模型</strong>计费。效果与速度由网关<strong>定时拨测实际通道</strong>实测，
          不需要运营逐条填分，也不按模型名推断或另建映射表。
          候选池只包含 <strong>chat 能力</strong>的路由；生图 / 生视频走独立端点与按次计费，不参与 auto。
        </p>
        {autoStatus.error && <p className="error">状态读取失败：{autoStatus.error}</p>}
        {autoStatus.data && (
          <>
            <p className="muted">
              当前状态：<strong>{autoStatus.data.enabled ? '已启用' : '未启用'}</strong>
              （.env 的 <code>AUTO_ROUTE_ENABLED</code>，默认开启，改后需重启网关）。
              网关端点当前可承接的输入模态：<strong>{supportedLabels || '—'}</strong>。
              标注了音频 / 视频等尚未适配模态的模型依然会<strong>自动算入候选池</strong>（下表「待端点适配」），
              但请求真的需要这些模态时会返回 400 明确报错，不会静默落到只支持文本的模型上。
            </p>
            {autoStatus.data.explicit_route_exists && (
              <p className="error">已存在名为 auto 的真实路由，智能路由不接管，以该路由配置为准。</p>
            )}

            <h3 style={{ marginBottom: 8 }}>智能调度策略（后台可配置选择）</h3>
            <div style={{ display: 'grid', gap: 10, marginBottom: 12 }}>
              {(autoStatus.data.strategies || []).map((s) => (
                <label key={s.code} style={{
                  display: 'block', cursor: 'pointer', padding: '10px 12px',
                  border: strategyDraft === s.code ? '2px solid #3478f6' : '1px solid rgba(128,128,128,.35)',
                  borderRadius: 8,
                }}>
                  <input type="radio" name="auto-strategy" checked={strategyDraft === s.code}
                    onChange={() => setStrategyDraft(s.code)} />{' '}
                  <strong>{s.name} · {s.label}</strong>：{s.description}
                  <div className="muted" style={{ marginTop: 4 }}>
                    维度 {s.dimensions.join(' + ')}｜权重 效果 {s.quality_weight} / {s.second_label} {s.second_weight}｜{s.probe_note}
                  </div>
                </label>
              ))}
            </div>
            <form onSubmit={saveConfig} className="grid cols-4" style={{ marginBottom: 16 }}>
              <label className="muted" style={{ gridColumn: '1 / -1' }}>
                <input type="checkbox" checked={probeEnabled} onChange={(e) => setProbeEnabled(e.target.checked)} />{' '}
                启用路由定时拨测（对每条启用路由发极小、答案可校验的请求，实测效果与速度）
              </label>
              <label className="muted">拨测间隔（秒，60–3600）
                <input type="number" min="60" max="3600" value={probeInterval}
                  onChange={(e) => setProbeInterval(e.target.value)} />
              </label>
              <button disabled={savingConfig}>{savingConfig ? '保存中…' : '保存策略与拨测设置'}</button>
              <span className="muted" style={{ alignSelf: 'center' }}>
                当前生效：<strong>{(autoStatus.data.strategy_info || {}).label || autoStatus.data.strategy}</strong>
                ｜拨测 {autoStatus.data.probe_enabled ? '开启' : '关闭'} / {autoStatus.data.probe_interval_seconds}s
              </span>
            </form>

            <div className="table-wrap">
              <table>
                <thead><tr>
                  <th>候选别名（按当前策略优先序）</th><th>支持输入模态</th>
                  <th>效果分</th><th>速度分</th><th>省钱分</th><th>总分</th>
                  <th>拨测样本</th><th>输入倍率（约）</th><th>状态</th>
                </tr></thead>
                <tbody>
                  {(autoStatus.data.candidates || []).map((c) => (
                    <tr key={c.alias}>
                      <td><code>{c.alias}</code></td>
                      <td>{(c.modality_labels || []).join(' / ')}</td>
                      <td>{fmtScore(c.quality)}</td>
                      <td>{fmtScore(c.speed)}</td>
                      <td>{fmtScore(c.thrift)}</td>
                      <td><strong>{fmtScore(c.score)}</strong></td>
                      <td title={c.latency_ms ? `近期平均延迟 ${c.latency_ms} ms` : '尚无拨测样本'}>
                        {c.samples || 0}{!c.samples && <span className="muted"> · 待拨测</span>}
                      </td>
                      <td>{c.multiplier}</td>
                      <td>{!c.usable ? <span className="muted">效果偏低 · 仅作兜底</span>
                        : c.ready ? <strong>已就绪</strong>
                          : <span className="muted">已入队 · {(c.pending || []).join(' / ')} 待端点适配</span>}</td>
                    </tr>
                  ))}
                  {(!autoStatus.data.candidates || autoStatus.data.candidates.length === 0) && (
                    <tr><td colSpan="9" className="empty">暂无可用路由，auto 请求会返回 404</td></tr>
                  )}
                </tbody>
              </table>
            </div>
            <p className="muted">
              分数口径：效果分来自近期拨测成功率（含指令遵循校验），速度分与省钱分分别在候选池内按延迟、
              点数倍率相对归一化；策略 A 用「效果 × {0.6} + 速度 × {0.4}」，策略 B 用「效果 × {0.6} + 省钱 × {0.4}」。
              尚无拨测样本的候选拿中性分 50，既不排最后也不抢第一；当前所有候选都没样本时，
              两种策略都退化为按点数倍率升序，与旧版 auto 行为一致。
            </p>
            <p className="muted">
              <strong>后台新增模型会自动算入队列</strong>：本页勾好「支持的输入模态」并在「套餐与价格」配好倍率后，
              新模型会在路由缓存（<code>ROUTE_CACHE_TTL</code>，默认 5s）内自动进入候选池，首轮定时拨测后拿到实测评分；
              无需改代码或另建映射表；端点补齐后状态自动变为「已就绪」。
              拨测请求不写用量日志、不扣客户点数、不进账本，只更新拨测评分表。
            </p>
            <p className="muted">
              客户端可用 <code>X-Aiporto-Kind</code> 请求头显式指定所需模态
              （<code>{(autoStatus.data.supported_modalities || []).join(' / ')}</code>，可逗号分隔），
              网关回显 <code>X-Aiporto-Auto-Model</code> 响应头说明实际选中的别名；这两个头不会透传给上游。
              没有模型能覆盖所需模态时明确报错，不会静默降级；故障转移切到更贵的模型时，结算会按实际命中模型扣点。
              想让某个模型不参与自动选择，停用它的路由即可。
            </p>
          </>
        )}
      </div>

      <div className="card">
        <h2>能力端点配置（生图 / 生视频）</h2>
        <p className="muted">
          <strong>用户端不用改 aiporto 的地址</strong>：客户端 Base URL 与 <code>/v1/chat/completions</code> 保持原样，
          只把 <code>model</code> 换成下面配好的生图 / 生视频别名，网关会按「模型名 → 能力类型」自动切到对应的上游 URL
          并按次计费，成功响应还会包装成对话格式让 agent 直接读到结果。这里的端点是网关内部路径与可选的原生调用方式，
          不是要求客户改配置。
        </p>
        <p className="muted">
          火山方舟 Agent Plan 的图片生成、视频生成不是 <code>/chat/completions</code>，而是版本化 Base URL 之后的独立路径。
          <strong>不要把完整端点 URL 填进厂商的 Base URL</strong>：Base URL 只放版本根，网关会在后面拼能力路径，
          填了完整 URL 会再拼一次客户端路径必然出错。因此拆成两层，运营各配各的。
        </p>
        <p className="muted">
          <strong>这套能力目前是火山方舟专属</strong>：内置路径模板与请求体 / 响应适配都按方舟生图、生视频格式实现，
          其它服务商没有这个限制，保持「对话与文本生成」即可，行为完全不变。保存路由时网关会校验「能力 × 厂商 Base URL」：
          给非方舟厂商选了生图 / 生视频又不填「端点路径覆盖」会被<strong>拒绝保存</strong>（避免拼出必然失败的上游地址）；
          填了覆盖路径则允许保存但返回<strong>配置提醒</strong>，因为请求体格式仍需端点适配才能真正可用。
        </p>
        <p className="muted">
          <strong>订阅套餐必须处于有效期内</strong>：方舟生图 / 生视频能力走 Agent Plan 套餐端点，套餐到期或未订阅时上游会返回
          <code> 400 InvalidSubscription</code>（网关原样透传，客户端看到的是「does not have a valid AgentPlan subscription」）。
          这与 aiporto 的路由、按次点数、倍率配置都无关，运营侧改任何配置都不会让它恢复，只能到厂商控制台按报错里的账号 ID 核对套餐状态并续费。
          用「简易设置 → 测试连接」可以看到对应的精确诊断。
        </p>
        <h3 style={{ marginBottom: 8 }}>① 厂商层 · 版本化 Base URL（在「厂商管理」配）</h3>
        <div className="table-wrap">
          <table>
            <thead><tr><th>通道</th><th>Base URL</th><th>说明</th></tr></thead>
            <tbody>
              {(capabilities.data?.base_url_hints || []).map((h) => (
                <tr key={h.url}>
                  <td>{h.label}</td>
                  <td><code>{h.url}</code></td>
                  <td className="muted">{h.note}</td>
                </tr>
              ))}
              {!capabilities.data && <tr><td colSpan="3" className="empty">能力清单读取中…</td></tr>}
            </tbody>
          </table>
        </div>
        <p className="muted">
          两种通道的<strong>能力路径模板完全相同</strong>：从 Agent Plan 切到按量只改 Base URL 与 Key，路径一行都不用动。
          每条路由指向哪个厂商由上面的「厂商」列决定，所以「大部分走 Agent Plan、少数走按量」可以逐条混配。
        </p>
        <h3 style={{ marginBottom: 8 }}>② 路由层 · 能力类型与路径模板（在上方「新增 / 编辑路由」配）</h3>
        <div className="table-wrap">
          <table>
            <thead><tr><th>能力</th><th>适用通道</th><th>网关对外端点</th><th>上游路径模板（相对 Base URL）</th><th>计费</th><th>说明</th><th>客户端要不要改 URL</th></tr></thead>
            <tbody>
              {(capabilities.data?.capabilities || []).map((c) => (
                <tr key={c.code}>
                  <td>{c.label}</td>
                  <td className="muted">{c.provider_hint}</td>
                  <td><code>{c.endpoint}</code></td>
                  <td><code>{c.path_template}</code></td>
                  <td>{c.billing === 'per_call' ? '按次固定点数' : 'token 倍率'}</td>
                  <td className="muted">{c.credit_note}</td>
                  <td className="muted">{c.client_note}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="muted">
          视频是<strong>异步任务</strong>：<code>POST /v1/contents/generations/tasks</code> 创建（扣一次点）→
          <code>GET /v1/contents/generations/tasks/{'{id}'}</code> 轮询 → <code>DELETE /v1/contents/generations/tasks/{'{id}'}</code> 取消；
          查询 / 列表 / 取消都不扣点。响应头 <code>X-Aiporto-Capability-Model</code> 回显实际选中的别名，
          后续轮询用 <code>X-Aiporto-Model</code> 请求头或 <code>?model=</code> 带上它即可锁定同一条通道。
          若客户端坚持用原来的 <code>/v1/chat/completions</code>，轮询就在同一 URL 上带
          <code>X-Aiporto-Task-Id</code>（或 <code>?task_id=</code>），取消再加 <code>X-Aiporto-Task-Action: delete</code>，
          同样不扣点；响应头 <code>X-Aiporto-Capability</code> 回显本次切到的能力类型。
          端点路径模板留空用内置值；只有上游路径不同时才在「端点路径覆盖」里填相对路径（以 / 开头，不能填完整 URL）。
        </p>
        <p className="muted">
          <strong>按次点数</strong>与「套餐与价格」里的 token 倍率完全无关：套餐通道按 AFP 抵扣系数计费
          （图片按输入 / 输出图张数与像素档，视频按消耗 token × 系数），按量通道图片按元/张、视频按元/M token × <code>usage.completion_tokens</code>。
          网关只能按次扣一个固定点数，因此要按官方<strong>最高档</strong>换算，避免高价分辨率 / 长视频亏本；
          留 0 表示未配置，网关会明确拒绝调用而不是免费放行。上游受理成功即扣一次，受理失败全额退回。
        </p>
        <p className="muted">{capabilities.data?.per_call_price_formula}</p>
        <div className="table-wrap">
          <table>
            <thead><tr><th>模型（官方 AFP 规则）</th><th>条件</th><th>抵扣系数</th><th>保本点数</th><th>建议点数（含 20% 毛利）</th><th>说明</th></tr></thead>
            <tbody>
              {(capabilities.data?.per_call_price_hints || []).map((h, i) => (
                <tr key={`${h.model}-${i}`}>
                  <td><code>{h.model}</code></td>
                  <td>{h.condition}</td>
                  <td>{h.afp_coefficient}</td>
                  <td>{Number(h.break_even_credits).toLocaleString()}</td>
                  <td><strong>{Number(h.suggested_credits).toLocaleString()}</strong></td>
                  <td className="muted">{h.note}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="muted">{capabilities.data?.per_call_video_note}</p>
        <p className="muted">
          只有 <strong>chat 能力</strong>会走 chat 的 token 计费链路、auto 候选池与定时拨测；
          生图 / 生视频请求即使从 <code>/v1/chat/completions</code> 进来，也会在 token 预扣之前被分派到自己的端点与按次计费，
          不参与 auto，也不会被拨测器按对话探针误判为不健康。
        </p>
      </div>

      {editing && (
        <div className="card">
          <h2>编辑路由 · <code>{editing.model_alias}</code></h2>
          <form onSubmit={saveEdit} className="plan-form">
            <Field label="厂商" required hint="这条路由指向哪个上游通道，改厂商会清空已拉取的模型列表">
              <select value={editing.provider_id} onChange={(e) => {
                setEditing({ ...editing, provider_id: e.target.value, model: '' })
                setEditingModels([]); setEditFetched(false)
              }} required>
                {(providers.data || []).map((p) => <option key={p.id} value={p.id}>{p.code}</option>)}
              </select>
            </Field>
            <FieldAction><button type="button" className="secondary" onClick={() => fetchModels(editing.provider_id, 'edit')}>拉取模型</button></FieldAction>
            <Field label="真实模型名" required hint="发给上游的模型名，不是客户用的别名；可从下方拉取结果点选">
              <input list="edit-model-list" placeholder="可从拉取结果选" value={editing.model} onChange={(e) => setEditing({ ...editing, model: e.target.value })} required />
              <datalist id="edit-model-list">
                {editingModels.map((m) => <option key={m} value={m} />)}
              </datalist>
            </Field>
            <ModelPicker models={editingModels} value={editing.model} onPick={(m) => setEditing({ ...editing, model: m })} fetched={editFetched} />
            <Field label="优先级" hint="数字越小越优先；同一别名有多条路由时按此排序，租户专属路由优先于全局">
              <input type="number" value={editing.priority} onChange={(e) => setEditing({ ...editing, priority: e.target.value })} />
            </Field>
            <Field label="能力类型" hint="决定走哪个网关端点与哪套计费；改成生图 / 生视频会展开路径覆盖与按次点数">
              <CapabilitySelect value={editing.capability} onChange={(v) => setEditing({ ...editing, capability: v })} capabilities={capabilities.data?.capabilities} />
            </Field>
            <Field label="功能性质" hint="只用于用户端「可用模型」的标签与筛选，不改变调用地址、鉴权或计费；端点由下面的「能力类型」决定">
              <KindSelect value={editing.model_kind} onChange={(v) => setEditing({ ...editing, model_kind: v })} kinds={kinds.data?.kinds} />
            </Field>
            {(editing.capability || 'chat') !== 'chat' && (
              <>
                <Field label="端点路径覆盖" hint="相对厂商 Base URL 的路径，留空用内置模板；不能填完整 URL">
                  <input placeholder="留空用内置模板，如 /images/generations"
                    value={editing.endpoint_path || ''}
                    onChange={(e) => setEditing({ ...editing, endpoint_path: e.target.value })} />
                </Field>
                <Field label="按次点数" hint="每次调用固定扣的点数，与 token 倍率无关；留 0 表示未配置，网关会明确拒绝调用" example="1 元 = 100 万点、1 AFP = 2,000 点；doubao-seedream-5.0-flash 为 60 AFP/张，保本 120000 点，建议填 150000（含 20% 毛利）；其它模型见下方「按次点数参考」表">
                  <input type="number" min="0" placeholder="必填，0 = 调用会被拒绝"
                    value={editing.credits_per_call || 0}
                    onChange={(e) => setEditing({ ...editing, credits_per_call: e.target.value })} />
                </Field>
              </>
            )}
            <Field label="状态" hint="停用后这条路由不再参与解析，客户调用该别名会找不到可用路由">
              <select value={editing.enabled ? '1' : '0'} onChange={(e) => setEditing({ ...editing, enabled: e.target.value === '1' })}>
                <option value="1">启用</option><option value="0">停用</option>
              </select>
            </Field>
            <ModalityCheckboxes value={editing.input_modalities} onChange={(v) => setEditing({ ...editing, input_modalities: v })} modalities={modalities.data?.modalities} />
            <FieldAction><button>保存</button></FieldAction>
            <FieldAction><button type="button" className="secondary" onClick={() => setEditing(null)}>取消</button></FieldAction>
          </form>
        </div>
      )}

      <div className="card">
        <h2>新增路由</h2>
        <form onSubmit={addRoute} className="plan-form">
          <Field label="客户用的别名" required hint="客户在 model 里填的名字，会显示在用户端「可用模型」" example="如 deepseek-chat；可与真实模型名完全相同">
            <input placeholder="如 deepseek-chat" value={form.model_alias} onChange={(e) => setForm({ ...form, model_alias: e.target.value })} required />
          </Field>
          <Field label="厂商" required hint="这条路由指向哪个上游通道，只列出 active 厂商">
            <select value={form.provider_id} onChange={(e) => {
              setForm({ ...form, provider_id: e.target.value, model: '' })
              setModelOptions([]); setModelsFor('')
            }} required>
              <option value="">选择厂商</option>
              {(providers.data || []).filter((p) => p.status === 'active').map((p) => <option key={p.id} value={p.id}>{p.code}</option>)}
            </select>
          </Field>
          <FieldAction><button type="button" className="secondary" onClick={() => fetchModels(form.provider_id, 'new')}>拉取模型</button></FieldAction>
          <Field label="真实模型名" required hint="发给上游的模型名，不是客户用的别名；先拉模型再点下方芯片，也可手工填">
            <input list="new-model-list" placeholder="先拉模型再选" value={form.model} onChange={(e) => setForm({ ...form, model: e.target.value })} required />
            <datalist id="new-model-list">
              {modelsFor === form.provider_id && modelOptions.map((m) => <option key={m} value={m} />)}
            </datalist>
          </Field>
          <FieldAction><button type="button" className="secondary" onClick={() => setForm((cur) => ({ ...cur, model_alias: cur.model }))} disabled={!form.model}>别名同真实模型</button></FieldAction>
          <ModelPicker models={modelsFor === form.provider_id ? modelOptions : []} value={form.model} onPick={(m) => setForm({ ...form, model: m })} fetched={modelsFor === form.provider_id} />
          <Field label="作用域" hint="全局 = 所有租户可用；专属 = 只有该租户能用，且专属路由优先于全局">
            <select value={form.tenant_id} onChange={(e) => setForm({ ...form, tenant_id: e.target.value })}>
              <option value="">全局（所有租户）</option>
              {(tenants.data || []).map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
            </select>
          </Field>
          <Field label="优先级" hint="数字越小越优先；同一别名有多条路由时按此排序做负载均衡与失败转移">
            <input type="number" value={form.priority} onChange={(e) => setForm({ ...form, priority: e.target.value })} />
          </Field>
          <Field label="能力类型" hint="决定走哪个网关端点与哪套计费；选生图 / 生视频会展开路径覆盖与按次点数">
            <CapabilitySelect value={form.capability} onChange={(v) => setForm({ ...form, capability: v })} capabilities={capabilities.data?.capabilities} />
          </Field>
          <Field label="功能性质" hint="只用于用户端「可用模型」的标签与筛选，不改变调用地址、鉴权或计费；端点由下面的「能力类型」决定">
            <KindSelect value={form.model_kind} onChange={(v) => setForm({ ...form, model_kind: v })} kinds={kinds.data?.kinds} />
          </Field>
          {form.capability !== 'chat' && (
            <>
              <Field label="端点路径覆盖" hint="相对厂商 Base URL 的路径，留空用内置模板；不能填完整 URL">
                <input placeholder="留空用内置模板，如 /images/generations"
                  value={form.endpoint_path} onChange={(e) => setForm({ ...form, endpoint_path: e.target.value })} />
              </Field>
              <Field label="按次点数" hint="每次调用固定扣的点数，与 token 倍率无关；留 0 表示未配置，网关会明确拒绝调用" example="1 元 = 100 万点、1 AFP = 2,000 点；doubao-seedream-5.0-flash 为 60 AFP/张，保本 120000 点，建议填 150000（含 20% 毛利）；其它模型见下方「按次点数参考」表">
                <input type="number" min="0" placeholder="必填，0 = 调用会被拒绝"
                  value={form.credits_per_call} onChange={(e) => setForm({ ...form, credits_per_call: e.target.value })} />
              </Field>
            </>
          )}
          <ModalityCheckboxes value={form.input_modalities} onChange={(v) => setForm({ ...form, input_modalities: v })} modalities={modalities.data?.modalities} />
          <FieldAction><button>添加路由</button></FieldAction>
        </form>
        <p className="muted">先选厂商再点「拉取模型」，网关会用该厂商已保存的密钥调用上游 <code>/models</code> 接口，把模型列表填进输入框的候选项，选中后即为真实模型名。部分厂商不提供该接口，可手工填写。<strong>别名可以与真实模型名完全相同</strong>（如 <code>deepseek-chat</code>），填好后点「别名同真实模型」一键同步，用户端会直接显示厂商官方名，便于识别。同一别名可配多条路由指向不同厂商，网关按优先级做负载均衡与失败转移；租户专属路由优先于全局路由。<br />
        <strong>功能性质</strong>只用于用户端展示与筛选，不改变路由选择、鉴权或点数计费；
        <strong>支持的输入模态</strong>决定 auto 的覆盖匹配，同样不参与计费；
        <strong>能力类型</strong>才决定端点与计费口径，非 chat 能力必须配好按次点数才能被客户调用。
        三者选项文案都由后端统一提供。
        音频 / 视频等输入需先确认上游端点与网关协议兼容再勾选，否则模型虽已入候选池，请求真的带这类模态时会被明确拒绝。</p>
      </div>
    </>
  )
}
