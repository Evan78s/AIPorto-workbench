import { useEffect, useState } from 'react'
import { Link, useLocation, useParams } from 'react-router-dom'
import { userAPI } from '../api'
import { QRCodeSVG } from 'qrcode.react'

const STATUS = { pending: '待支付', paid: '已支付', cancelled: '已取消', failed: '失败', refunded: '已退款' }
const num = (n) => Number(n || 0).toLocaleString('zh-CN')
const money = (n) => '¥' + Number(n || 0).toFixed(2)
const pct = (r) => (Number(r || 0) * 100).toFixed(1) + '%'

export default function OrderDetail() {
  const { no } = useParams()
  const location = useLocation()
  const fresh = location.state?.fresh
  // 下单响应不含 status / created_at：先补一个 pending 默认值，避免跳转到本页那一瞬间
  // 二维码 / 转账信息因状态缺失而不显示；随后立即用订单详情接口覆盖为完整字段。
  const [order, setOrder] = useState(fresh ? { ...fresh, status: 'pending' } : null)
  const [error, setError] = useState('')
  const [credentials, setCredentials] = useState(null)

  function refresh() {
    userAPI.order(no).then(setOrder).catch((e) => setError(e.message))
  }
  useEffect(() => { refresh() }, [no])

  async function take() {
    setError('')
    try {
      const res = await userAPI.takeCredentials(no)
      setCredentials(res)
      refresh()
    } catch (err) { setError(err.message) }
  }

  async function cancel() {
    if (!window.confirm('确认取消这笔订单？')) return
    try {
      await userAPI.cancelOrder(no)
      refresh()
    } catch (err) { setError(err.message) }
  }

  if (!order) return <div className="card">{error || '加载中…'}</div>

  // pay_payload 是后端存的下单响应 JSON，刷新页面后仍可重看二维码/转账信息。
  let pay = {}
  if (!fresh && order.pay_payload) {
    try { pay = JSON.parse(order.pay_payload) } catch { pay = {} }
  } else if (fresh) {
    pay = fresh
  }
  const qrCode = order.qr_code || pay.qr_code
  const bankInfo = order.bank_info || pay.bank_info
  // 升级单没有新凭据：credentials_status=merged 或 order_kind=upgrade 都按合并展示。
  const isUpgrade = order.order_kind === 'upgrade' || order.credentials_status === 'merged'
  const up = order.upgrade || null
  const monthlyAvailable = up ? Math.round(Number(up.to_monthly || 0) * Number(up.effective_ratio || 0)) : 0
  const minRatioApplied = up && Number(up.effective_ratio) > Number(up.remaining_ratio) + 0.0001

  return (
    <div>
      <h1>订单详情</h1>
      <p><Link to="/orders">← 返回订单列表</Link></p>
      {error && <p className="error" role="alert">{error}</p>}

      <div className="card">
        <div className="kv"><span>订单号</span><code>{order.order_no}</code></div>
        <div className="kv"><span>订单类型</span><span>{isUpgrade ? '升级补差价（合并到原套餐）' : '首次购买'}</span></div>
        <div className="kv"><span>套餐</span><strong>{order.plan}</strong></div>
        <div className="kv"><span>金额</span><strong>¥{Number(order.amount).toFixed(2)} {order.currency}</strong></div>
        <div className="kv"><span>状态</span><span className={`badge ${order.status === 'paid' ? 'ok' : ''}`}>{STATUS[order.status] || order.status}</span></div>
        <div className="kv"><span>支付方式</span><span>{order.channel}</span></div>
        <div className="kv"><span>下单时间</span><span>{order.created_at}</span></div>
        {order.paid_at && <div className="kv"><span>支付时间</span><span>{order.paid_at}</span></div>}
      </div>

      {order.status === 'pending' && isUpgrade && (
        <div className="card notice">
          <p className="muted" style={{ margin: 0 }}>
            这是一笔<strong>升级补差价</strong>订单：支付成功后直接合并到当前套餐，<strong>沿用原 API Key</strong>，不会另发新 Key，也不需要领取新凭据。原有应用配置无需改动。
          </p>
        </div>
      )}

      {order.status === 'pending' && order.channel === 'wechat' && qrCode && (
        <div className="card">
          <h2>微信扫码支付</h2>
          <div className="qr"><QRCodeSVG value={qrCode} size={220} /></div>
          <p className="muted">请用微信扫描二维码完成支付。支付完成后点击下方「刷新状态」。</p>
          <button className="secondary" onClick={refresh}>刷新状态</button>
        </div>
      )}

      {order.status === 'pending' && order.channel === 'manual' && (
        <div className="card notice">
          <h2>对公转账</h2>
          <pre>{bankInfo || '请联系运营方获取收款账户，并在转账备注中填写订单号。'}</pre>
          <p className="muted">到账后由运营方在后台确认，订单状态会自动更新。</p>
          <button className="secondary" onClick={refresh}>刷新状态</button>
        </div>
      )}

      {order.status === 'pending' && order.channel === 'manual' && (
        <div className="card"><button className="secondary danger" onClick={cancel}>取消订单</button></div>
      )}

      {order.status === 'paid' && (isUpgrade ? (
        <div className="card">
          <h2>升级已合并 · 沿用原 API Key</h2>
          <p className="muted">
            这笔订单是<strong>升级补差价</strong>，支付成功后直接合并到原套餐：<strong>沿用原来的 API Key</strong>，没有生成新 Key，也无需领取新凭据。原有应用配置不用改，额度已按新套餐抬高。
          </p>
          {up && (
            <div className="upgrade-detail" style={{ marginTop: 14 }}>
              <h3>{up.from_plan_name} → {up.to_plan_name}</h3>
              <div className="kv"><span>套餐档差（全额）</span><span>{money(up.full_price_diff)}</span></div>
              <div className="kv"><span>本月已用 / 剩余比例</span><span>{num(up.used_credits)} 点 · 剩余 {pct(up.remaining_ratio)}</span></div>
              <div className="kv"><span>本次计费比例</span><span>{pct(up.effective_ratio)}</span></div>
              <div className="kv"><span>实付补差价</span><strong>{money(up.amount_due || order.amount)}</strong></div>
              <div className="kv"><span>升级后本月可用</span><span>{num(monthlyAvailable)} 点</span></div>
              <div className="kv"><span>次月 1 号起完整额度</span><span>{num(up.to_monthly)} 点</span></div>
              <div className="kv"><span>当月折算量（计入已用）</span><span>{num(up.guard_offset)} 点</span></div>
            </div>
          )}
          {minRatioApplied && (
            <div className="upgrade-min-ratio">
              本月剩余额度不足 10%，按最低 10% 比例计费；多付的部分已同步折算为更多本月可用额度，进度条不会比升级前更满。次月 1 号起恢复完整新套餐额度。
            </div>
          )}
          <p className="muted" style={{ fontSize: 12, marginTop: 12 }}>
            本月「已用点数」里含升级折算量（不是多扣点数），额度面板会单独标出真实消耗；次月 1 号计数器归零，自动恢复完整{up?.to_plan_name ? '「' + up.to_plan_name + '」' : '新'}套餐额度，无需任何操作。
          </p>
          <Link to="/my-plan" className="btn secondary">查看我的套餐与额度 →</Link>
        </div>
      ) : (
        <div className="card">
          <h2>你的 API Key</h2>
          {credentials && (
            <div className="credentials">
              <div className="kv"><span>API Key</span><code>{credentials.api_key_plaintext}</code></div>
              <p className="muted">{credentials.note}</p>
              <p className="muted">用量、费用与账单请直接在「用量账单」页查看，使用当前邮箱登录即可。</p>
            </div>
          )}
          {!credentials && order.credentials_status === 'available' && (
            <>
              <p className="muted">点击下方按钮领取。明文只显示这一次，请立即保存到安全的地方。</p>
              <button onClick={take}>领取密钥</button>
            </>
          )}
          {!credentials && order.credentials_status === 'taken' && (
            <p className="muted">API Key 已被领取过，明文无法再次查看。若遗失，可前往「我的套餐」验证密码后自助轮换；旧 Key 会立即停用。</p>
          )}
          {!credentials && order.credentials_status === 'missing' && (
            <p className="error">凭据尚未生成，请联系运营方在后台为此订单补发密钥。</p>
          )}
          {!credentials && (order.credentials_status === undefined || order.credentials_status === '') && (
            <>
              <p className="muted">点击下方按钮领取。明文只显示这一次，请立即保存到安全的地方。</p>
              <button onClick={take}>领取密钥</button>
            </>
          )}
        </div>
      ))}
    </div>
  )
}
