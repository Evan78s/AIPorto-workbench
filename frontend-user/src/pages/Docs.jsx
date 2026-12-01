import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'

function CodeBlock({ title, code }) {
  const [copied, setCopied] = useState(false)
  function copy() {
    navigator.clipboard?.writeText(code).then(() => {
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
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

export default function Docs() {
  const [config, setConfig] = useState(null)
  const [tab, setTab] = useState('quickstart')

  useEffect(() => {
    userAPI.config().then(setConfig).catch(() => setConfig({ api_base_url: 'https://gw.example.com', chat_path: '/v1/chat/completions' }))
  }, [])

  const base = config?.api_base_url || 'https://gw.example.com'
  const endpoint = base + (config?.chat_path || '/v1/chat/completions')
  const modelsEndpoint = base + '/v1/models'

  const curlCode = `curl ${endpoint} \\
  -H "Authorization: Bearer sk-wb-你的APIKey" \\
  -H "Content-Type: application/json" \\
  -d '{
    "model": "你的模型名",
    "messages": [{"role": "user", "content": "你好"}],
    "stream": false
  }'`

  const pythonCode = `from openai import OpenAI

client = OpenAI(
    api_key="sk-wb-你的APIKey",
    base_url="${base}/v1",
)

resp = client.chat.completions.create(
    model="你的模型名",
    messages=[{"role": "user", "content": "你好"}],
)
print(resp.choices[0].message.content)`

  const jsCode = `import OpenAI from "openai";

const client = new OpenAI({
  apiKey: "sk-wb-你的APIKey",
  baseURL: "${base}/v1",
});

const resp = await client.chat.completions.create({
  model: "你的模型名",
  messages: [{ role: "user", content: "你好" }],
});
console.log(resp.choices[0].message.content);`

  const sseCode = `# 流式输出：把 stream 设为 true
curl -N ${endpoint} \\
  -H "Authorization: Bearer sk-wb-你的APIKey" \\
  -H "Content-Type: application/json" \\
  -d '{"model":"你的模型名","stream":true,
       "messages":[{"role":"user","content":"写首诗"}]}'`

  return (
    <div>
      <h1>API 接入指南</h1>
      <p className="muted">Aiporto 智港兼容 OpenAI 协议，一次接入即可调用多家大模型。按下面步骤配置即可开始使用。</p>

      <div className="doc-tabs">
        <button className={tab === 'quickstart' ? 'active' : ''} onClick={() => setTab('quickstart')}>快速开始</button>
        <button className={tab === 'clients' ? 'active' : ''} onClick={() => setTab('clients')}>客户端配置</button>
        <button className={tab === 'faq' ? 'active' : ''} onClick={() => setTab('faq')}>常见问题</button>
      </div>

      {tab === 'quickstart' && (
        <>
          <div className="card">
            <h2>① 拿 API Key</h2>
            <p>注册登录后进入 <Link to="/workbench">模型配置</Link>，创建 Key（明文只显示一次，请立即保存）。或到 <Link to="/orders">我的订单</Link> 详情领取。Key 形如 <code>sk-wb-xxxxxxxx</code>。</p>
            <p className="muted">还没有套餐？先到 <Link to="/plans">套餐</Link> 购买。</p>
          </div>

          <div className="card">
            <h2>② 复制三项配置</h2>
            <p>和 DeepSeek 官方一样，只需 Base URL、Key、模型名三项，其余代码不用改：</p>
            <table className="kv-table">
              <tbody>
                <tr><th>API Base URL</th><td><code>{base}/v1</code></td></tr>
                <tr><th>API Key</th><td><code>sk-wb-你的APIKey</code></td></tr>
                <tr><th>模型名（Model）</th><td>到 <Link to="/workbench">模型配置</Link> 一键复制；通常就是 <code>deepseek-chat</code> 这类官方名</td></tr>
              </tbody>
            </table>
            <p className="muted" style={{ marginTop: 10 }}>鉴权：<code>Authorization: Bearer sk-wb-你的APIKey</code>。完整对话地址 <code>{endpoint}</code>，模型列表 <code>{modelsEndpoint}</code>。支持 <code>stream: true</code> 流式输出。</p>
          </div>

          <div className="card">
            <h2>③ 发第一个请求</h2>
            <CodeBlock title="curl 示例" code={curlCode} />
            <p className="muted">把 <code>model</code> 换成上一步复制的模型名即可。若返回 <code>no route for model</code>，说明模型名未配置或厂商密钥未就绪，联系运营方。</p>
          </div>
        </>
      )}

      {tab === 'clients' && (
        <>
          <div className="card">
            <h2>和 DeepSeek 官方一样：OpenAI 兼容接入</h2>
            <p>本网关对外就是 OpenAI 兼容 API。任何支持自定义 OpenAI 端点的 Agent 软件（Cursor、Cline、OpenClaw、Continue、Cherry Studio 等）和官方 SDK 都按这三项填：把 DeepSeek 官方地址换成网关地址、Key 换成 <code>sk-wb-...</code> 即可。</p>
            <table className="kv-table">
              <tbody>
                <tr><th>API Base URL</th><td><code>{base}/v1</code></td></tr>
                <tr><th>API Key</th><td><code>sk-wb-你的APIKey</code></td></tr>
                <tr><th>模型名（Model）</th><td>到 <Link to="/models">可用模型</Link> 复制；运营方一般直接用 <code>deepseek-chat</code> 这类官方名，填法与 DeepSeek 官方完全一致</td></tr>
              </tbody>
            </table>
            <p className="muted" style={{ marginTop: 10 }}>如果工具只接受完整的对话地址，填 <code>{endpoint}</code>；程序也可调用 <code>GET /v1/models</code> 自动拉取模型名。</p>
            <CodeBlock title="Python（OpenAI SDK）" code={pythonCode} />
            <CodeBlock title="Node.js（OpenAI SDK）" code={jsCode} />
          </div>

          <div className="card">
            <h2>少数只走 Anthropic 协议的客户端</h2>
            <p className="muted">Claude Code 等工具不读上面的 OpenAI 三项配置，而是读 <code>ANTHROPIC_BASE_URL</code> / <code>ANTHROPIC_AUTH_TOKEN</code> / <code>ANTHROPIC_MODEL</code> 等变量。本网关目前只有 OpenAI 兼容端点，暂不能作为 <code>ANTHROPIC_BASE_URL</code>；这类工具请先直连厂商官方 Anthropic 端点（如火山方舟 <code>/api/plan</code>、<code>/api/coding</code>，模型填 <code>ark-code-latest</code>，不要填 <code>claude-sonnet-5</code>）。</p>
          </div>

          <div className="card">
            <h2>定制工作台 / 自己的应用</h2>
            <p>任何能发 HTTP 请求的程序都能接入：带上 Bearer Key、指定模型名、POST JSON 即可。流式场景把 <code>stream</code> 设为 <code>true</code> 并逐行读取 SSE 事件。</p>
            <CodeBlock title="流式请求（SSE）" code={sseCode} />
          </div>
        </>
      )}

      {tab === 'faq' && (
        <div className="card">
          <h2>常见问题</h2>
          <div className="faq">
            <h3>提示 401 / invalid session 怎么办？</h3>
            <p>检查 Key 是否填写正确、是否带了 <code>Bearer </code> 前缀，以及套餐是否过期。Key 明文只显示一次；遗失可到 <Link to="/workbench">模型配置</Link> 验证登录密码后自助创建或轮换，旧 Key 会立即停用。</p>
            <h3>提示 no route for model？</h3>
            <p>说明 <code>model</code> 填的模型名未配置。到 <Link to="/models">可用模型</Link> 查看可调用的模型名，或联系运营方添加路由。</p>
            <h3>提示额度不足 / 429？</h3>
            <p>本月 token 或 RPM/并发额度已用完。到 <Link to="/my-plan">我的套餐</Link> 查看用量，或升级套餐。</p>
            <h3>支持流式输出吗？</h3>
            <p>支持。请求体加 <code>"stream": true</code>，全链路 SSE 不缓冲，首字响应更快。</p>
            <h3>费用怎么计算？</h3>
            <p>按真实模型与输入/输出 token 计费，从套餐余额中扣减。具体单价由运营方在后台配置。</p>
          </div>
        </div>
      )}
    </div>
  )
}
