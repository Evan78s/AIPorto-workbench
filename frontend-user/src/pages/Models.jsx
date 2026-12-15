import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'
import { DISPLAY_PROVIDER } from '../branding'

// 把后端按「别名 + 通道」返回的平铺列表，聚合成按别名分组的视图。
// 模型名已做别名映射，厂商名也统一映射成品牌别名（白标），
// 用户端不展示上游真实厂商编号；同一别名挂多个通道时网关按优先级自动分配。
// 功能性质（kind / kind_label / kind_note）与支持的输入模态（input_modalities /
// input_modality_labels）同样按别名去重合并：多通道配置不一致时全部列出，避免漏标能力。
// 标签文案由后端 internal/modelkind、internal/modality 下发，前端不另写映射表。
function groupByAlias(rows) {
  const map = new Map()
  for (const row of rows) {
    if (!map.has(row.alias)) map.set(row.alias, { models: new Set(), kinds: new Map(), modalities: new Map(), capabilities: new Map() })
    const g = map.get(row.alias)
    if (row.model) g.models.add(row.model)
    const code = row.kind || 'text'
    if (!g.kinds.has(code)) {
      g.kinds.set(code, {
        code,
        label: row.kind_label || '文本对话',
        note: row.kind_note || '',
      })
    }
    const cap = row.capability || 'chat'
    if (!g.capabilities.has(cap)) {
      g.capabilities.set(cap, {
        code: cap,
        label: row.capability_label || '对话与文本生成',
        endpoint: row.endpoint || '/v1/chat/completions',
        client_note: row.capability_note || '',
        credits: row.credits_per_call || 0,
      })
    }
    const labels = row.input_modality_labels || []
    const codes = row.input_modalities || []
    codes.forEach((code, i) => {
      if (!g.modalities.has(code)) g.modalities.set(code, labels[i] || code)
    })
  }
  return [...map.entries()].map(([alias, g]) => ({
    alias,
    models: [...g.models],
    kinds: [...g.kinds.values()],
    modalities: [...g.modalities.entries()].map(([code, label]) => ({ code, label })),
    capabilities: [...g.capabilities.values()],
  }))
}

export default function Models() {
  const [rows, setRows] = useState([])
  const [catalog, setCatalog] = useState([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState('')
  const [kindFilter, setKindFilter] = useState('all')
  const [copied, setCopied] = useState('')

  useEffect(() => {
    userAPI.models()
      .then((data) => {
        setRows(data.models || [])
        setCatalog(data.kinds || [])
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }, [])

  const groups = useMemo(() => groupByAlias(rows), [rows])
  // 类型选项优先用后端下发的清单；老版本后端没下发时从模型行推导，前端不另写一份映射表。
  const kindOptions = useMemo(() => {
    if (catalog.length) return catalog
    const m = new Map()
    for (const row of rows) {
      const code = row.kind || 'text'
      if (row.kind_label && !m.has(code)) m.set(code, { code, label: row.kind_label, note: row.kind_note || '' })
    }
    return [...m.values()]
  }, [catalog, rows])
  const counts = useMemo(() => {
    const c = {}
    for (const g of groups) for (const k of g.kinds) c[k.code] = (c[k.code] || 0) + 1
    return c
  }, [groups])
  const visible = groups.filter((g) => {
    if (kindFilter !== 'all' && !g.kinds.some((k) => k.code === kindFilter)) return false
    return !filter || g.alias.toLowerCase().includes(filter.toLowerCase()) ||
      g.models.some((m) => m.toLowerCase().includes(filter.toLowerCase()))
  })

  function copy(text) {
    navigator.clipboard?.writeText(text).then(() => {
      setCopied(text)
      setTimeout(() => setCopied(''), 1500)
    }).catch(() => {})
  }

  return (
    <div>
      <h1>可用模型</h1>
      <p className="muted">
        这里是运营方已在后台接入、并且你当前账号可以调用的全部模型。调用时把 <code>model</code> 字段填成下面的<strong>模型别名</strong>即可；
        模型名由网关统一映射，厂商统一显示为 <strong>{DISPLAY_PROVIDER}</strong>，底层通道由网关按优先级自动分配，你无需关心。
      </p>
      <p className="muted">
        每个模型都标注了<strong>功能性质</strong>（文本对话 / 图片理解 / 图片生成 / 视频生成 / 语音 / 向量嵌入 / 其他），
        把鼠标停在标签上可看该能力的说明，也可以按类型筛选。功能性质由运营在后台「模型路由」配置，仅说明模型能做什么，
        不改变调用方式与点数计费口径；图片 / 视频等非对话类模型需上游提供对应端点，接入前请以 <Link to="/docs">接入指南</Link> 为准。
      </p>
      <p className="muted">
        列表里的 <code>auto</code> 是<strong>智能路由</strong>：把 <code>model</code> 填成 <code>auto</code>，
        网关会提取本次请求<strong>所需的输入模态</strong>（文本 / 图片等），在「支持输入」能覆盖这些模态的模型里
        选点数倍率最低的，<strong>点数按实际切换到的模型计费</strong>，不用一直开着高价模型。
        目前端点支持文本与图片输入；音频 / 视频输入需要专门端点，暂未开放。
        实际选中的别名会在 <code>X-Aiporto-Auto-Model</code> 响应头里回显。
        <strong>注意：在对话地址上，<code>auto</code> 只在对话 / 文本模型里做智能调度</strong>，能力标注是「对话与文本生成」，
        因此客户端按 <code>GET /v1/models</code> 的 <code>capability</code> 判断时会提示「模型没有生图功能」；
        硬发生图 prompt 也只会得到某个对话模型的<strong>文字回答</strong>（例如「我不能直接给你 png/jpg 文件」），不是图片。
        要生成图片或视频，请把 <code>model</code> 直接换成对应的生图 / 生视频别名（见上面「网关端点」列）；
        若客户端支持原生端点，也可把 <code>model=auto</code> 打到 <code>/v1/images/generations</code> 或
        <code>/v1/contents/generations/tasks</code>，网关会按该能力的优先级自动挑一个具体别名并回显在
        <code>X-Aiporto-Capability-Model</code> / <code>X-Aiporto-Auto-Model</code> 里。
      </p>

      {loading && <div className="card"><p className="muted">加载中…</p></div>}
      {error && <div className="card"><p className="error">{error}</p></div>}
      {!loading && !error && (
        <>
          <div className="card">
            <div className="models-toolbar">
              <input
                placeholder="搜索别名 / 真实模型"
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
              />
              <span className="muted">共 {visible.length} 个可用别名</span>
            </div>
            {kindOptions.length > 0 && (
              <div className="kind-filters">
                <button className={`kind-filter ${kindFilter === 'all' ? 'active' : ''}`} onClick={() => setKindFilter('all')}>
                  全部 <span className="muted">{groups.length}</span>
                </button>
                {kindOptions.filter((k) => counts[k.code] > 0).map((k) => (
                  <button key={k.code} className={`kind-filter ${kindFilter === k.code ? 'active' : ''}`}
                    title={k.note} onClick={() => setKindFilter(k.code)}>
                    {k.label} <span className="muted">{counts[k.code]}</span>
                  </button>
                ))}
              </div>
            )}
            {visible.length === 0 && (
              <p className="empty">没有匹配的模型。若列表为空，请联系运营方在后台接入模型。</p>
            )}
            <div className="model-grid">
              {visible.map((g) => (
                <div className="model-card" key={g.alias}>
                  <div className="model-card-head">
                    <code className="model-alias">{g.alias}</code>
                    <button className="copy-btn" onClick={() => copy(g.alias)}>
                      {copied === g.alias ? '已复制' : '复制别名'}
                    </button>
                  </div>
                  <div className="kind-badges">
                    {g.kinds.map((k) => (
                      <span key={k.code} className={`kind-badge kind-${k.code}`} title={k.note}>{k.label}</span>
                    ))}
                  </div>
                  <div className="modality-badges">
                    <span className="muted">支持输入：</span>
                    {g.modalities.length ? g.modalities.map((m) => (
                      <span key={m.code} className={`modality-badge modality-${m.code}`}>{m.label}</span>
                    )) : <span className="muted">文本</span>}
                  </div>
                  <div className="model-meta">
                    <div><span>真实模型</span>{g.models.join(' / ')}</div>
                    <div><span>厂商</span>{DISPLAY_PROVIDER}</div>
                    {g.capabilities.map((c) => (
                      <div key={c.code}><span>网关端点</span><code>{c.endpoint}</code>
                        {c.credits ? ` · ${c.credits} 点/次` : ''}</div>
                    ))}
                    {g.capabilities.filter((c) => c.client_note && c.code !== 'chat').map((c) => (
                      <div key={`${c.code}-note`}><span>客户端配置</span>{c.client_note}</div>
                    ))}
                  </div>
                  {g.kinds.some((k) => k.note) && (
                    <p className="kind-note">{g.kinds.filter((k) => k.note).map((k) => k.note).join(' ')}</p>
                  )}
                </div>
              ))}
            </div>
          </div>

          <div className="card">
            <h2>怎么调用</h2>
            <p>
              用你的 API Key 调用 <code>POST /v1/chat/completions</code>，把 <code>model</code> 填成上面的别名。
              也可以调用 <code>GET /v1/models</code> 让程序自动获取当前可用模型列表；该列表的每条记录同样附带
              <code>kind</code> / <code>kind_label</code> 与 <code>input_modalities</code> / <code>input_modality_labels</code>，
              可直接用来判断模型能力与支持的输入模态；<code>endpoint</code> / <code>capability</code> / <code>capability_note</code>
              字段说明网关内部会切到哪个上游端点。
            </p>
            <p className="muted">
              <strong>切换到图片生成 / 视频生成模型时，地址不用改，但在对话地址上不能用 <code>auto</code></strong>：Base URL 和
              <code>POST /v1/chat/completions</code> 都保持原样，只把 <code>model</code> 换成对应别名，
              网关会按该模型的能力自动切到正确的上游 URL 并按次扣点，返回结果也会包装成对话格式供 agent 直接读取。
              Claude Code 等走 <code>/v1/messages</code> 的客户端同理。
              <code>auto</code> 只在下面的原生生图 / 生视频端点上可用（按该能力优先级自动挑别名）。
            </p>
            <p className="muted">
              需要原生格式时也可直接用 <code>POST /v1/images/generations</code> 与
              <code>POST /v1/contents/generations/tasks</code>（创建后轮询
              <code>GET /v1/contents/generations/tasks/{'{id}'}</code>）。视频任务若仍用原来的对话地址，
              轮询在同一 URL 上带 <code>X-Aiporto-Task-Id</code>（或 <code>?task_id=</code>），取消再加
              <code>X-Aiporto-Task-Action: delete</code>；查询与取消不扣点。
              按次点数在创建时扣一次，可用 <code>X-Aiporto-Model</code> 请求头指定同一条通道。
            </p>
            <p className="muted">
              还没有 API Key？先到 <Link to="/plans">选择套餐</Link>，支付后到 <Link to="/keys">API Key 页</Link> 领取（一个账户只有一把）。
              完整示例见 <Link to="/docs">接入指南</Link>。
            </p>
          </div>
        </>
      )}
    </div>
  )
}
