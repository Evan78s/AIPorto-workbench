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
      <h1>{invalid ? '控制台令牌无效' : '请先填写控制台令牌'}</h1>
      <p className="muted">
        {invalid
          ? '服务器拒绝了当前令牌，已自动清除。请重新粘贴完整的 cw- 令牌；令牌明文只显示一次，遗失时请联系运营方补发。'
          : '在页面顶部粘贴运营方签发的 cw- 令牌并保存。该令牌只用于查看本控制台，调用模型请使用 sk-wb- 开头的 API Key。'}
      </p>
      <p className="muted">未验证前不展示用量、费用和账单，避免把占位数字误认为真实统计。</p>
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
        {hasAdminSession && (
          <div className="switch"><NavLink to="/admin">切换到运营后台 →</NavLink></div>
        )}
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
