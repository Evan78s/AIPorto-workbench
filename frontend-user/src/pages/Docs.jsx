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
  const openaiBase = config?.openai_base_url || base + '/v1'
  const anthropicBase = config?.anthropic_base_url || base
  const messagesPath = config?.messages_path || '/v1/messages'
  const endpoint = base + (config?.chat_path || '/v1/chat/completions')
  const modelsEndpoint = base + '/v1/models'
  // 绕过 CC Switch 直接打网关，用来区分「客户端没配好」和「网关/上游有问题」。
  const probeCode = `curl -sS -i -X POST '${anthropicBase}${messagesPath}' \\
  -H 'Authorization: Bearer sk-wb-你的APIKey' \\
  -H 'anthropic-version: 2023-06-01' \\
  -H 'content-type: application/json' \\
  -d '{"model":"你的模型名","max_tokens":1,"messages":[{"role":"user","content":"."}]}'`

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
    base_url="${openaiBase}",
)

resp = client.chat.completions.create(
    model="你的模型名",
    messages=[{"role": "user", "content": "你好"}],
)
print(resp.choices[0].message.content)`

  const jsCode = `import OpenAI from "openai";

const client = new OpenAI({
  apiKey: "sk-wb-你的APIKey",
  baseURL: "${openaiBase}",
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

      {/* 配置速查：始终可见，不藏在 tab 里。两类地址由 /api/user/config 下发，前端不自己拼 /v1。 */}
      <div className="card">
        <h2>先看这里：两类客户端的 Base URL 不一样</h2>
        <p>网关地址是 <code>{base}</code>。<strong>带不带 <code>/v1</code> 取决于你的客户端用哪种协议，不是所有 Agent 统一填一个地址</strong>。口诀：<code>你填的地址 + 客户端自己拼的路径 = /v1/xxx</code>，不多不少。</p>
        <div className="table-wrap">
          <table>
            <thead><tr><th>你的客户端</th><th>Base URL 填</th><th>客户端自己会拼</th></tr></thead>
            <tbody>
              <tr>
                <td>OpenAI 兼容：Cursor、Cline、OpenClaw、Continue、Cherry Studio、OpenAI SDK / LangChain、CC Switch 里的 OpenAI 供应商</td>
                <td><code>{openaiBase}</code> <strong>（带 /v1）</strong></td>
                <td><code>/chat/completions</code>、<code>/models</code></td>
              </tr>
              <tr>
                <td>Anthropic 协议：Claude Code、CC Switch 的 Claude Code 供应商、Anthropic SDK 类 Agent</td>
                <td><code>{anthropicBase}</code> <strong>（不带 /v1）</strong></td>
                <td><code>{messagesPath}</code></td>
              </tr>
            </tbody>
          </table>
        </div>
        <p className="muted" style={{ marginTop: 12 }}>两项通用：<code>API Key = sk-wb-...</code>、<code>Model = 可用模型页里的别名</code>（不要填 <code>claude-*</code> 官方名）。完整对话地址 <code>{endpoint}</code>，模型列表 <code>{modelsEndpoint}</code>。</p>
        <div className="config-callout">
          <strong>CC Switch 怎么填</strong>：供应商选 Claude Code 时，Base URL / <code>ANTHROPIC_BASE_URL</code> 填 <code>{anthropicBase}</code>（<strong>不带 <code>/v1</code></strong>），Key 填 <code>sk-wb-...</code>，模型名填网关别名；只有选 OpenAI 兼容供应商时才填 <code>{openaiBase}</code>。多带一个 <code>/v1</code> 会变成 <code>/v1/v1/messages</code>，被网关当成 chat 请求解析 Anthropic 格式，行为错乱且不好排查。
        </div>
        <div className="config-callout warn">
          <strong>别填用户中心域名</strong>：<code>https://www.aiporto.net</code> 是官网 / 用户中心，只反代 <code>/api/</code>，<code>/v1/*</code> 会返回网页 HTML 而不是 JSON，看起来像「地址不通」。API 一律用上面的网关地址 <code>{base}</code>。
        </div>
        <div className="config-callout warn">
          <strong>CC Switch 走「模型映射 / 本地路由」时，上游格式别选 OpenAI Responses API</strong>：网关只提供 <code>{messagesPath}</code>（Anthropic Messages）与 <code>{endpoint}</code>（OpenAI Chat Completions），<strong>没有 <code>/v1/responses</code></strong>。选 Responses 会把请求打到不存在的端点，或被 <code>/v1/*</code> 通配接住按 chat 格式误解析，现象很怪且不好排查。上游格式请选 <code>Anthropic Messages</code>（最贴合网关，路由只做模型映射、不做协议转换）或 <code>OpenAI Chat Completions</code>；请求地址仍是 <code>{anthropicBase}</code>，模型映射里「实际请求模型」至少要填一个<Link to="/models">可用模型</Link>别名，留空会把 <code>claude-*</code> 原名透传导致 <code>no route for model</code>。模型映射模式需保持 CC Switch 运行、接入条显示「路由服务 运行中」，且切换供应商后要<strong>完全退出并重启 Claude Desktop</strong>（它不热重载配置）。改完字段仍连不上时，<strong>在供应商卡片上重新点一次「切换」</strong>再重启 Desktop——这能修好「profile 指向的地址与当前供应商不一致」「本地路由 token 尚未生成」「启用了模型映射但没有有效路由」三类本地配置不一致；左侧「用量统计」可直接看到路由请求的失败状态。Claude Desktop 与 Claude Code 是两个独立入口，配置不互通。
        </div>
        <div className="config-callout">
          <strong>还是连不上？三步定位</strong>
          <div style={{ marginTop: 6 }}>① 在 Claude Code 里执行 <code>/status</code>，看它<strong>实际</strong>用的 Base URL 和认证来源。若显示的还是旧地址或 <code>api.anthropic.com</code>，说明 CC Switch 的配置根本没生效：检查是否点了对供应商「启用」、CLI 是否重开、有没有 shell 里 <code>export</code> 的旧变量覆盖。<code>settings.json</code> 的 <code>env</code> 优先于 shell 变量，但两者都要核对。</div>
          <div style={{ marginTop: 6 }}>② 绕过 CC Switch，直接用下面的命令打一发最小请求（把 Key 与模型名换成自己的），验证地址、Key、模型名三件事：</div>
        </div>
        <CodeBlock title="自检：直接请求网关 /v1/messages" code={probeCode} />
        <div className="config-callout warn">
          <strong>③ 按返回判断</strong>：<code>401 unauthorized / authentication_error</code> = Key 没带对（CC Switch 里 <code>ANTHROPIC_AUTH_TOKEN</code> 与 <code>ANTHROPIC_API_KEY</code> 二选一，网关两种头都收）；<code>404 no route for model</code> = 模型名还是 <code>claude-*</code> 官方名，换成<Link to="/models">可用模型</Link>里的别名；<code>400 InvalidSubscription</code> = 地址和 Key 都已正确、请求已经到上游，是运营方套餐到期需续费，续费前改任何客户端配置都不会好；返回 <code>{'{"id":"msg_..."}'}</code> 与 <code>content</code> 说明网关完全正常，问题只在 CC Switch 的填写。
        </div>
      </div>

      <div className="doc-tabs">
        <button className={tab === 'quickstart' ? 'active' : ''} onClick={() => setTab('quickstart')}>快速开始</button>
        <button className={tab === 'clients' ? 'active' : ''} onClick={() => setTab('clients')}>客户端配置</button>
        <button className={tab === 'faq' ? 'active' : ''} onClick={() => setTab('faq')}>常见问题</button>
      </div>

      {tab === 'quickstart' && (
        <>
          <div className="card">
            <h2>① 拿 API Key</h2>
            <p>注册登录后进入 <Link to="/keys">API Key 页</Link> 领取（或轮换）你的 Key，明文只显示一次，请立即保存。一个账户只有<strong>一把 Key</strong>，升级、降级套餐都沿用同一把，不需要按订单分别领取；订单只是购买记录。Key 形如 <code>sk-wb-xxxxxxxx</code>。</p>
            <p className="muted">还没有套餐？先到 <Link to="/plans">套餐</Link> 购买；支付成功后系统会自动开通一把 Key。</p>
          </div>

          <div className="card">
            <h2>② 复制三项配置</h2>
            <p>和 DeepSeek 官方一样，只需 Base URL、Key、模型名三项，其余代码不用改：</p>
            <table className="kv-table">
              <tbody>
                <tr><th>API Base URL</th><td><code>{openaiBase}</code></td></tr>
                <tr><th>API Key</th><td><code>sk-wb-你的APIKey</code></td></tr>
                <tr><th>模型名（Model）</th><td>到 <Link to="/workbench">模型配置</Link> 一键复制；通常就是 <code>deepseek-chat</code> 这类官方名</td></tr>
              </tbody>
            </table>
            <p className="muted" style={{ marginTop: 10 }}>鉴权：<code>Authorization: Bearer sk-wb-你的APIKey</code>。完整对话地址 <code>{endpoint}</code>，模型列表 <code>{modelsEndpoint}</code>。支持 <code>stream: true</code> 流式输出。</p>
          </div>

          <div className="card">
            <h2>③ 发第一个请求</h2>
            <CodeBlock title="curl 示例" code={curlCode} />
            <p className="muted">把 <code>model</code> 换成上一步复制的模型名即可。若返回 <code>no route for model</code>，说明模型名未配置或上游通道未就绪，联系运营方。</p>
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
                <tr><th>API Base URL</th><td><code>{openaiBase}</code></td></tr>
                <tr><th>API Key</th><td><code>sk-wb-你的APIKey</code></td></tr>
                <tr><th>模型名（Model）</th><td>到 <Link to="/models">可用模型</Link> 复制；运营方一般直接用 <code>deepseek-chat</code> 这类官方名，填法与 DeepSeek 官方完全一致</td></tr>
              </tbody>
            </table>
            <p className="muted" style={{ marginTop: 10 }}>如果工具只接受完整的对话地址，填 <code>{endpoint}</code>；程序也可调用 <code>GET /v1/models</code> 自动拉取模型名。</p>
            <CodeBlock title="Python（OpenAI SDK）" code={pythonCode} />
            <CodeBlock title="Node.js（OpenAI SDK）" code={jsCode} />
          </div>

          <div className="card">
            <h2>Claude Code（Anthropic 原生，直连网关）</h2>
            <p>网关已支持 <code>POST /v1/messages</code>，Claude Code 可以把 <code>ANTHROPIC_BASE_URL</code> 直接指向网关，用你的 <code>sk-wb-</code> Key。<strong>不再需要 CC Switch 之类的本地协议转换代理</strong>，流量同样计入套餐限流、路由与用量。</p>
            <p>在 <code>~/.claude/settings.json</code> 的 <code>env</code> 块里填：</p>
            <CodeBlock title="~/.claude/settings.json" code={`{
  "env": {
    "ANTHROPIC_BASE_URL": "${anthropicBase}",
    "ANTHROPIC_AUTH_TOKEN": "sk-wb-你的APIKey",
    "ANTHROPIC_MODEL": "你的模型名",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "你的模型名",
    "ANTHROPIC_DEFAULT_SONNET_MODEL": "你的模型名",
    "ANTHROPIC_DEFAULT_OPUS_MODEL": "你的模型名",
    "CLAUDE_CODE_SUBAGENT_MODEL": "你的模型名",
    "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"
  }
}`} />
            <p className="muted" style={{ marginTop: 10 }}>
              模型名填 <Link to="/models">可用模型</Link> 里显示的名字（如 <code>deepseek-flash</code>、<code>ark-code-latest</code>），<strong>不要填 <code>claude-sonnet-5</code></strong>——那不是你账号里的模型，会报「模型不存在或没权限」。CC Switch 里也把供应商地址填 <code>{anthropicBase}</code>、模型填同一个名字即可。
              运营方若把某条通道配成「Anthropic 原生」上游（如方舟订阅套餐），网关纯透传、零协议转换；上游是 OpenAI 兼容（如 DeepSeek）时，网关自动完成请求/响应/SSE 流式与工具调用的双向转换。另提供 <code>POST /v1/messages/count_tokens</code>。
            </p>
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
            <p>检查 Key 是否填写正确、是否带了 <code>Bearer </code> 前缀，以及套餐是否过期。Key 明文只显示一次；遗失可到 <Link to="/keys">API Key 页</Link> 验证登录密码后自助轮换，旧 Key 会立即停用。</p>
            <h3>提示 no route for model？</h3>
            <p>说明 <code>model</code> 填的模型名未配置。到 <Link to="/models">可用模型</Link> 查看可调用的模型名，或联系运营方添加路由。</p>
            <h3>返回 404，提示 UnsupportedModel / agent plan feature？</h3>
            <p>这<strong>不是</strong>你的 API Key、额度或模型名填错，也不是网络问题；是运营方把这个模型的上游通道配成了火山方舟订阅套餐端点，但通道里的「真实模型」填了套餐不支持的名称。你这边无需改任何设置，把报错原文（含 <code>UnsupportedModel</code>）和请求时间反馈给运营方核查通道配置即可。</p>
            <h3>选了 auto，提示「模型没有生图功能」或用 auto 生图只返回文字？</h3>
            <p>这<strong>不是</strong>网关故障。<code>auto</code> 在 <code>/v1/chat/completions</code> 上是<strong>对话智能路由</strong>虚拟别名：只从对话 / 文本模型里按请求所需模态挑一个，在 <code>GET /v1/models</code> 里标的能力是「对话与文本生成」，所以客户端按 <code>capability</code> 判断时会提示它没有生图功能；硬发生图 prompt 也只会得到某个文本模型的文字回答（甚至让你保存一份 SVG 源码），不会返回 png/jpg。两种正确用法：① <strong>把 <code>model</code> 换成具体生图 / 生视频别名</strong>（到 <Link to="/models">可用模型</Link> 看「网关端点」列），地址仍不用改；② 客户端支持原生端点时，把 <code>model=auto</code> 打到 <code>/v1/images/generations</code> 或 <code>/v1/contents/generations/tasks</code>，网关会按该能力的优先级自动挑一个具体别名，选中结果见响应头 <code>X-Aiporto-Capability-Model</code> 与 <code>X-Aiporto-Auto-Model</code>，视频后续轮询请带上该别名。</p>
            <h3>提示 credits_per_call is not configured for this capability route？</h3>
            <p>这<strong>不是</strong>上游故障、也不是系统不稳定：该生图 / 生视频路由的「按次点数」还没由运营方配置，网关在把请求发给上游之前就明确拒绝，不会免费放行、也不会扣点数。你这边无需改任何设置，把报错原文与请求时间反馈给运营方，让其在后台「模型路由」给这条路由填上按次点数即可（最多 5 秒生效）。</p>
            <h3>提示 InvalidSubscription / does not have a valid AgentPlan subscription？</h3>
            <p>这是<strong>运营方上游订阅套餐</strong>的状态问题，不是你的 Key、额度、地址或模型名填错：火山方舟官方错误码 <code>InvalidSubscription</code> 表示 Agent Plan / Coding Plan 套餐未订阅或已过期，请求已经被上游在校验订阅时拒绝，网关只是原样透传。你这边无需改任何设置，也不会扣点数；把报错原文（含账号 ID）与请求时间反馈给运营方，由其到厂商控制台核对套餐到期时间并续费即可，恢复后再调用。</p>
            <h3>之前用 <code>https://www.aiporto.net/v1</code> 能通，现在不通了？</h3>
            <p>那是<strong>用户中心站点</strong>的域名，不是 API 网关：它只反代 <code>/api/</code>，<code>/v1/*</code> 会返回本站首页 HTML（HTTP 200）而不是 JSON，客户端因此解析失败、看起来像「不通」。<strong>网关地址请用本页顶部「配置速查」里的地址</strong>：OpenAI 兼容客户端填 <code>{openaiBase}</code>，Claude Code / CC Switch 的 Claude Code 供应商填 <code>{anthropicBase}</code>（<strong>不带 <code>/v1</code></strong>，Claude Code 会自己拼 <code>{messagesPath}</code>），Key 填 <code>sk-wb-...</code>，模型名填<Link to="/models">可用模型</Link>里的别名。</p>
            <h3>提示额度不足 / 429？</h3>
            <p>本月点数、当日点数或 RPM/并发已达上限。四个维度额度都是<strong>账户级</strong>的，所有 Key 共用一份，换 Key 不会增加额度。到 <Link to="/quota">额度用量</Link> 查看实时用量与 429 原因，或到 <Link to="/plans">套餐</Link> 升级。</p>
            <h3>支持流式输出吗？</h3>
            <p>支持。请求体加 <code>"stream": true</code>，全链路 SSE 不缓冲，首字响应更快。</p>
            <h3>提示 502 upstream unavailable？</h3>
            <p>通常<strong>不是</strong>你的 Key 或模型名填错了，而是网关暂时没拿到上游的有效响应（上游不可达、长时间挂起或密钥失效）。网关已自动把非流式请求转成上游流式、再聚合回标准 JSON，所以你<strong>不需要</strong>为了避开超时而改 <code>"stream": true</code>，按上面三步（Base URL + API Key + Model）正常调用即可。若持续 502，请把报错里的模型名与请求时间反馈给运营方核查通道；若返回的是 401，则多为上游密钥失效，需运营方更换。</p>
            <h3>费用怎么计算？</h3>
            <p>按「点数」计费：点数 =（输入 + 输出 token）× 模型倍率，基准模型 1 token = 10 点，标准换算 1 元 = 100 万点。更贵的模型按倍率多扣点，四个维度额度按账户共用、用满即止；具体倍率由运营方在后台「套餐与价格」配置。</p>
          </div>
        </div>
      )}
    </div>
  )
}
