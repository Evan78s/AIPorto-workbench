import { useState } from 'react'
import { useFetch } from '../components/useFetch'
import { consoleAPI } from '../api'

function CopyButton({ value, label }) {
  const [copied, setCopied] = useState(false)
  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch (_) {
      setCopied(false)
    }
  }
  return <button className="secondary" onClick={copy}>{copied ? '已复制' : label}</button>
}

export default function Snippets() {
  const { data, error } = useFetch(() => consoleAPI.get('/console/snippets'), [])

  return (
    <>
      <h1>调用示例</h1>
      {error && <div className="error">{error}</div>}
      <div className="notice">示例不会包含真实 API Key；请不要把真实 Key 提交到代码仓库。</div>

      <div className="card">
        <h2>三项配置</h2>
        <div className="kv"><span>API Base URL</span><code>{data?.api_base_url || '加载中…'}</code></div>
        <div className="kv"><span>API Key</span><code>sk-wb-...</code></div>
        <div className="kv"><span>Model</span><code>{data?.model || '加载中…'}</code></div>
        <p style={{ marginTop: 12 }}>
          {data?.api_base_url && <CopyButton value={data.api_base_url} label="复制 Base URL" />}
          {' '}
          {data?.model && data.model !== '<模型名>' && <CopyButton value={data.model} label="复制模型名" />}
        </p>
        {data?.models?.length > 0 && (
          <p className="muted">当前可用模型：{data.models.join('、')}</p>
        )}
      </div>

      <div className="card"><h2>curl</h2><pre>{data?.curl || '加载中…'}</pre></div>
      <div className="card"><h2>Python</h2><pre>{data?.python || '加载中…'}</pre></div>
      {data?.note && <p className="muted">{data.note}</p>}
    </>
  )
}
