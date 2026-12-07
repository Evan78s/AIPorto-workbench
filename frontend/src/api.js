const ADMIN_SESSION_KEY = 'wb_admin_session'

// 管理后台会话只放 sessionStorage，关闭标签页即失效；不持久化账号密码。
export function saveAdminSession(token) {
  sessionStorage.setItem(ADMIN_SESSION_KEY, token.trim())
}

// 令牌形如 base64url("admin|user|exp").base64url(hmac)。签名由服务端校验，
// 这里只做本地过期判断，避免过期令牌让界面误判为"已登录"（数据接口仍会 401）。
function adminSessionValid(token) {
  try {
    const p = token.split('.')[0]
    let b64 = p.replace(/-/g, '+').replace(/_/g, '/')
    while (b64.length % 4) b64 += '='
    const f = atob(b64).split('|')
    return f.length === 3 && f[0] === 'admin' && Number(f[2]) > Math.floor(Date.now() / 1000)
  } catch (_) {
    return false
  }
}

export function loadAdminSession() {
  const token = sessionStorage.getItem(ADMIN_SESSION_KEY) || ''
  if (!token) return ''
  if (!adminSessionValid(token)) {
    sessionStorage.removeItem(ADMIN_SESSION_KEY)
    return ''
  }
  return token
}
export function clearAdminSession() {
  sessionStorage.removeItem(ADMIN_SESSION_KEY)
}

// 运营域只服务管理后台：所有请求统一携带双因素会话令牌，不再有租户令牌分支。
async function call(path, { method = 'GET', body } = {}) {
  const headers = { 'Content-Type': 'application/json' }
  const session = loadAdminSession()
  if (!session) throw new Error('请先完成双因素登录')
  headers.Authorization = 'Bearer ' + session
  const res = await fetch('/api' + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    // 后台会话过期/无效时清掉本地令牌并通知界面回到登录页
    if (res.status === 401) {
      clearAdminSession()
      window.dispatchEvent(new Event('admin-session-expired'))
    }
    let message = `请求失败 (${res.status})`
    try {
      const data = await res.json()
      if (data.error) message = data.error
    } catch (_) { /* 保留默认错误信息 */ }
    throw new Error(message)
  }
  return res.json()
}

// 登录接口不携带会话；分两步换取 8 小时会话令牌。
async function authCall(path, body) {
  const res = await fetch('/api/admin/auth/' + path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(data.error || `登录失败 (${res.status})`)
  return data
}

export const adminAuthAPI = {
  login: (username, password) => authCall('login', { username, password }),
  verify: (challenge_token, code) => authCall('verify', { challenge_token, code }),
}

export const adminAPI = {
  get: (p) => call(p),
  post: (p, body) => call(p, { method: 'POST', body }),
  put: (p, body) => call(p, { method: 'PUT', body }),
  delete: (p) => call(p, { method: 'DELETE' }),
}

export function formatNumber(n) {
  return new Intl.NumberFormat('zh-CN').format(Number(n || 0))
}
