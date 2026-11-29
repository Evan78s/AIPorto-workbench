import { useState } from 'react'
import { Link } from 'react-router-dom'
import { saveSession, userAPI } from '../api'

export default function Login({ onSuccess }) {
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(e) {
    e.preventDefault()
    setError(''); setBusy(true)
    try {
      const res = await userAPI.login(email, password)
      saveSession(res.session_token)
      onSuccess(res.session_token)
    } catch (err) { setError(err.message) } finally { setBusy(false) }
  }

  return (
    <div className="auth-wrap">
      <form onSubmit={submit} className="card auth-card form">
        <div className="auth-logo">
          <svg width="52" height="52" viewBox="0 0 64 64" role="img" aria-label="Aiporto 帆船标志">
            <rect width="64" height="64" rx="14" fill="#0C447C" />
            <path d="M32 10 L15 43 L32 43 Z" fill="#FAC775" />
            <path d="M32 10 L49 43 L32 43 Z" fill="#85B7EB" />
            <path d="M32 10 L32 46" fill="none" stroke="#FFFFFF" strokeWidth="2.5" />
            <path d="M23 32 L41 32" fill="none" stroke="#0C447C" strokeWidth="2.5" />
            <path d="M12 47 Q32 56 52 47 L48 53 Q32 60 16 53 Z" fill="#FFFFFF" />
            <path d="M8 58 Q16 54 24 58 T40 58 T56 58" fill="none" stroke="#85B7EB" strokeWidth="2.5" strokeLinecap="round" />
          </svg>
        </div>
        <h1>登录 Aiporto</h1>
        <p className="muted">使用注册邮箱与密码登录用户中心。</p>
        <label>邮箱</label>
        <input type="email" placeholder="you@example.com" value={email} onChange={(e) => setEmail(e.target.value)} required />
        <label>密码</label>
        <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        <button disabled={busy}>{busy ? '登录中…' : '登录'}</button>
        <p className="muted">还没有账号？<Link to="/register">免费注册</Link></p>
        {error && <p className="error" role="alert">{error}</p>}
      </form>
    </div>
  )
}
