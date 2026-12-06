const SESSION_KEY = 'aiporto_user_session'

export function saveSession(token) {
  sessionStorage.setItem(SESSION_KEY, token.trim())
}

export function loadSession() {
  return sessionStorage.getItem(SESSION_KEY) || ''
}

export function clearSession() {
  sessionStorage.removeItem(SESSION_KEY)
}

async function call(path, { method = 'GET', body, auth = false } = {}) {
  const headers = {}
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (auth) {
    const token = loadSession()
    if (!token) throw new Error('请先登录')
    headers.Authorization = 'Bearer ' + token
  }
  let res
  try {
    res = await fetch('/api' + path, {
      method,
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    })
  } catch (e) {
    throw new Error('无法连接服务器，请检查网络或稍后重试')
  }
  let data = {}
  try { data = await res.json() } catch { /* 空响应体 */ }
  if (!res.ok) {
    if (res.status === 401 && auth) {
      clearSession()
      window.dispatchEvent(new Event('user-session-expired'))
    }
    throw new Error(data.error || `请求失败（${res.status}）`)
  }
  return data
}

async function downloadAuthorizedCSV(path, filename) {
  const token = loadSession()
  if (!token) throw new Error('请先登录')
  const res = await fetch('/api' + path, { headers: { Authorization: 'Bearer ' + token } })
  if (!res.ok) {
    if (res.status === 401) {
      clearSession()
      window.dispatchEvent(new Event('user-session-expired'))
    }
    let message = `下载失败（${res.status}）`
    try { const data = await res.json(); if (data.error) message = data.error } catch { /* 空响应体 */ }
    throw new Error(message)
  }
  const blob = await res.blob()
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

export const userAPI = {
  register: (email, password) => call('/user/register', { method: 'POST', body: { email, password } }),
  verify: (email, code, password) => call('/user/verify', { method: 'POST', body: { email, code, password } }),
  login: (email, password) => call('/user/login', { method: 'POST', body: { email, password } }),
  logout: () => call('/user/logout', { method: 'POST', auth: true }),
  me: () => call('/user/me', { auth: true }),
  updateProfile: (nickname) => call('/user/profile', { method: 'PATCH', auth: true, body: { nickname } }),
  changePassword: (oldPassword, newPassword) => call('/user/password', { method: 'POST', auth: true, body: { old_password: oldPassword, new_password: newPassword } }),
  myPlan: () => call('/user/my-plan', { auth: true }),
  upgradeQuotes: () => call('/user/upgrade/quotes', { auth: true }),
  limits: () => call('/user/limits', { auth: true }),
  usage: (days = 30) => call('/user/usage?days=' + encodeURIComponent(days), { auth: true }),
  downloadUsageCSV: (days = 30) => downloadAuthorizedCSV('/user/usage.csv?days=' + encodeURIComponent(days), 'aiporto-usage.csv'),
  models: () => call('/user/models', { auth: true }),
  keys: () => call('/user/keys', { auth: true }),
  // 全局「API Key」页：判断是否有待领取的一次性明文、直接领取（无需订单号）。
  keysClaimable: () => call('/user/keys/claimable', { auth: true }),
  claimKey: () => call('/user/keys/claim', { method: 'POST', auth: true }),
  createKey: (password, name) => call('/user/keys', { method: 'POST', auth: true, body: { password, name } }),
  rotateKey: (password) => call('/user/keys/rotate', { method: 'POST', auth: true, body: { password } }),
  config: () => call('/user/config'),
  plans: () => call('/user/plans'),
  channels: () => call('/user/pay/channels'),
  createOrder: (planId, channel) => call('/user/orders', { method: 'POST', auth: true, body: { plan_id: planId, channel } }),
  orders: () => call('/user/orders', { auth: true }),
  order: (no) => call('/user/orders/' + encodeURIComponent(no), { auth: true }),
  cancelOrder: (no) => call('/user/orders/' + encodeURIComponent(no) + '/cancel', { method: 'POST', auth: true }),
  takeCredentials: (no) => call('/user/orders/' + encodeURIComponent(no) + '/credentials', { method: 'POST', auth: true }),
}
