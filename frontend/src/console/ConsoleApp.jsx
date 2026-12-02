import { useEffect, useState } from 'react'
import { NavLink, Navigate, Outlet, Route, Routes } from 'react-router-dom'
import {
  clearConsoleToken,
  loadAdminSession,
  loadConsoleToken,
  saveConsoleToken,
} from '../api'
import Overview from './Overview'
import Usage from './Usage'
import Keys from './Keys'
import Billing from './Billing'
import Snippets from './Snippets'

function TokenBar({ configured, onConfigured }) {
  const [token, setToken] = useState('')

  function save() {
    saveConsoleToken(token)
    onConfigured(true)
    location.reload()
  }

  function clear() {
    clearConsoleToken()
    onConfigured(false)
    location.reload()
  }

  return (
    <div className="topbar">
      <strong>客户控制台</strong>
      <span className="muted">只能看到本租户数据；令牌由运营方签发</span>
      <span className="spacer" />
      <input
        placeholder="粘贴控制台令牌 cw-..."
        value={token}
        onChange={(e) => setToken(e.target.value)}
        style={{ minWidth: 280 }}
      />
      <button onClick={save} disabled={!token.trim()}>保存</button>
      <button className="secondary" onClick={clear}>清除</button>
      <span className="badge">
        {configured ? '已填写（待验证）' : '未填写'}
      </span>
    </div>
  )
}

function ConsoleGate({ invalid }) {
  return (
    <div className="card" style={{ marginTop: 24 }}>
      <h1>{invalid ? '控制台令牌无效' : '这里是运营侧遗留页面'}</h1>
      <p className="muted">
        本页 <code>/console</code> 挂在 <code>admin</code> 运营域，需要粘贴 <code>cw-</code> 令牌才能按租户查看数据，<strong>不是注册用户中心</strong>。
      </p>
      <p className="muted">
        注册用户请前往 <a href="https://www.aiporto.net">www.aiporto.net</a> 用邮箱登录，在「模型配置 / 用量账单」查看 API Key、用量与账单，无需任何令牌。
      </p>
      <p className="muted">
        运营方请直接点下方按钮（或访问 <code>https://admin.aiporto.net/admin</code>）完成账号密码 + 验证器登录，进入管理后台。
      </p>
      <NavLink
        to="/admin"
        style={{ display: 'inline-block', marginTop: 4, padding: '10px 16px', background: '#0C447C', color: '#fff', borderRadius: 8, textDecoration: 'none' }}
      >
        前往运营后台登录 →
      </NavLink>
      {invalid && (
        <p className="muted" style={{ marginTop: 14 }}>上一次令牌已被服务器拒绝并自动清除；若确实要使用本页，请重新粘贴完整的 cw- 令牌。</p>
      )}
      <p className="muted" style={{ marginTop: 14 }}>未验证前不展示用量、费用和账单，避免把占位数字误认为真实统计。</p>
    </div>
  )
}

function Shell() {
  const [configured, setConfigured] = useState(Boolean(loadConsoleToken()))
  const [invalid, setInvalid] = useState(false)
  const hasAdminSession = Boolean(loadAdminSession())

  useEffect(() => {
    const onExpired = () => {
      setConfigured(false)
      setInvalid(true)
    }
    window.addEventListener('console-session-expired', onExpired)
    return () => window.removeEventListener('console-session-expired', onExpired)
  }, [])

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">Aiporto<small>智港 · 客户控制台</small><em className="slogan">万模入港，统一调度</em></div>
        <nav className="nav">
          <NavLink to="/console/overview">总览</NavLink>
          <NavLink to="/console/usage">用量曲线</NavLink>
          <NavLink to="/console/keys">API key</NavLink>
          <NavLink to="/console/billing">充值与账单</NavLink>
          <NavLink to="/console/snippets">调用示例</NavLink>
        </nav>
        {/* 本页挂在 admin 运营域，访问者不是注册客户，必须始终保留进后台的入口。
            之前按「客户侧隐藏管理入口」加的登录态判断会把运营方自己锁在外面。 */}
        <div className="switch">
          <NavLink to="/admin">{hasAdminSession ? '返回运营后台 →' : '运营后台登录 →'}</NavLink>
        </div>
      </aside>
      <main className="main">
        <TokenBar configured={configured} onConfigured={(value) => { setConfigured(value); setInvalid(false) }} />
        {configured ? <Outlet /> : <ConsoleGate invalid={invalid} />}
      </main>
    </div>
  )
}

export default function ConsoleApp() {
  return (
    <Routes>
      <Route element={<Shell />}>
        <Route index element={<Navigate to="overview" replace />} />
        <Route path="overview" element={<Overview />} />
        <Route path="usage" element={<Usage />} />
        <Route path="keys" element={<Keys />} />
        <Route path="billing" element={<Billing />} />
        <Route path="snippets" element={<Snippets />} />
      </Route>
    </Routes>
  )
}
