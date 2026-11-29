import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'

// 把后端按「别名+厂商」返回的平铺列表，聚合成按别名分组的视图。
// 同一别名挂多家厂商时，网关会按优先级/权重自动分配，用户只需记住别名。
function groupByAlias(rows) {
  const map = new Map()
  for (const row of rows) {
    if (!map.has(row.alias)) map.set(row.alias, [])
    map.get(row.alias).push(row)
  }
  return [...map.entries()].map(([alias, items]) => ({
    alias,
    providers: [...new Set(items.map((i) => i.provider))],
    models: [...new Set(items.map((i) => i.model))],
  }))
}

export default function Models() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState('')
  const [copied, setCopied] = useState('')

  useEffect(() => {
    userAPI.models()
      .then((data) => setRows(data.models || []))
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }, [])

  const groups = useMemo(() => groupByAlias(rows), [rows])
  const visible = groups.filter((g) =>
    !filter || g.alias.toLowerCase().includes(filter.toLowerCase()) ||
    g.models.some((m) => m.toLowerCase().includes(filter.toLowerCase())) ||
    g.providers.some((p) => p.toLowerCase().includes(filter.toLowerCase())))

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
        同一别名若有多家厂商，网关会自动按优先级分配，你无需关心具体厂商。
      </p>

      {loading && <div className="card"><p className="muted">加载中…</p></div>}
      {error && <div className="card"><p className="error">{error}</p></div>}
      {!loading && !error && (
        <>
          <div className="card">
            <div className="models-toolbar">
              <input
                placeholder="搜索别名 / 模型 / 厂商"
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
              />
              <span className="muted">共 {visible.length} 个可用别名</span>
            </div>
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
                  <div className="model-meta">
                    <div><span>真实模型</span>{g.models.join(' / ')}</div>
                    <div><span>厂商</span>{g.providers.join(' / ')}</div>
                  </div>
                </div>
              ))}
            </div>
          </div>

          <div className="card">
            <h2>怎么调用</h2>
            <p>
              用你的 API Key 调用 <code>POST /v1/chat/completions</code>，把 <code>model</code> 填成上面的别名。
              也可以调用 <code>GET /v1/models</code> 让程序自动获取当前可用模型列表。
            </p>
            <p className="muted">
              还没有 API Key？先到 <Link to="/plans">选择套餐</Link>，支付后到 <Link to="/orders">我的订单</Link> 领取。
              完整示例见 <Link to="/docs">接入指南</Link>。
            </p>
          </div>
        </>
      )}
    </div>
  )
}
