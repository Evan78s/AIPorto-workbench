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

  function refresh() {
    userAPI.order(no).then(setOrder).catch((e) => setError(e.message))
  }
  useEffect(() => { refresh() }, [no])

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
  // 降级单的 credentials_status 也是 merged，必须先用 order_kind 判定，
  // 否则 0 元降级会被误显示成「升级补差价」。
  const kind = order.order_kind === 'downgrade' ? 'downgrade'
    : order.order_kind === 'upgrade' || order.credentials_status === 'merged' ? 'upgrade'
      : 'purchase'
  const isDowngrade = kind === 'downgrade'
  const isUpgrade = kind === 'upgrade'
  const up = order.upgrade || null
  const kindLabel = isDowngrade ? '降级预约（下周期生效）'
    : isUpgrade ? '升级补差价（合并到原套餐）' : '首次购买'

  return (
    <div>
      <h1>订单详情</h1>
      <p><Link to="/orders">← 返回订单列表</Link></p>
      {error && <p className="error" role="alert">{error}</p>}

      <div className="card">
        <div className="kv"><span>订单号</span><code>{order.order_no}</code></div>
        <div className="kv"><span>订单类型</span><span>{kindLabel}</span></div>
        <div className="kv"><span>套餐</span><strong>{order.plan}</strong></div>
        <div className="kv"><span>金额</span><strong>{money(order.amount)} {order.currency}</strong></div>
        <div className="kv"><span>状态</span><span className={`badge ${order.status === 'paid' ? 'ok' : ''}`}>{STATUS[order.status] || order.status}</span></div>
        <div className="kv"><span>支付方式</span><span>{order.channel || (isDowngrade ? '无需支付' : '—')}</span></div>
        <div className="kv"><span>下单时间</span><span>{order.created_at}</span></div>
        {order.paid_at && <div className="kv"><span>支付时间</span><span>{order.paid_at}</span></div>}
      </div>

      <div className="card notice">
        <p className="muted" style={{ margin: 0 }}>
          订单只是<strong>购买记录</strong>，不在这里领取 API Key。一个账户只有一个生效套餐、一把 Key；升级、降级都沿用原 Key。
          领取、查看与轮换请统一到 <Link to="/keys">API Key 页</Link>。
        </p>
      </div>

      {order.status === 'pending' && isUpgrade && (
        <div className="card notice">
          <p className="muted" style={{ margin: 0 }}>
            这是一笔<strong>升级补差价</strong>订单：支付成功后直接合并到当前套餐，<strong>沿用原 API Key</strong>，不会另发新 Key。原有应用配置无需改动。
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

      {order.status === 'paid' && isDowngrade && (
        <div className="card">
          <h2>降级已预约 · 无需支付</h2>
          <p className="muted">
            这是一笔 <strong>{money(order.amount)}</strong> 的降级记录：<strong>不收钱、不退款</strong>，当前计费周期继续按原套餐额度使用，周期结束自动切换到低档。
            <strong>沿用原来的 API Key</strong>，没有生成新 Key；已用点数、账单、计费周期都不清零、不重开。
          </p>
          <p className="muted" style={{ fontSize: 12 }}>
            如需在生效前调整，可到 <Link to="/plans">套餐</Link> 选更高档升级（会覆盖这次预约），或联系运营方撤销。
          </p>
          <Link to="/quota" className="btn secondary">查看额度与周期 →</Link>
        </div>
      )}

      {order.status === 'paid' && isUpgrade && (
        <div className="card">
          <h2>升级已合并 · 沿用原 API Key</h2>
          <p className="muted">
            这笔订单是<strong>升级补差价</strong>，支付成功后直接合并到原套餐：<strong>沿用原来的 API Key</strong>，没有生成新 Key，也无需领取新凭据。原有应用配置不用改；从支付时刻起算一个完整计费周期，月用量清零并立即获得完整新套餐额度。
          </p>
          {up && (
            <div className="upgrade-detail" style={{ marginTop: 14 }}>
              <h3>{up.from_plan_name} → {up.to_plan_name}</h3>
              <div className="kv"><span>新套餐全价</span><span>{money(up.full_price || up.to_price)}/月</span></div>
              <div className="kv"><span>旧套餐剩余价值抵扣</span><span>− {money(up.residual_credit)}（当时剩余 {pct(up.remaining_ratio)}）</span></div>
              <div className="kv"><span>下单时已用点数</span><span>{num(up.used_credits)} 点</span></div>
              <div className="kv"><span>实付补差价</span><strong>{money(up.amount_due || order.amount)}</strong></div>
              <div className="kv"><span>升级后完整额度</span><span>{num(up.to_monthly)} 点 / 周期</span></div>
            </div>
          )}
          <p className="muted" style={{ fontSize: 12, marginTop: 12 }}>
            新周期从本单支付时刻起算，按日历月推进；周期结束时月点数自动重置为新套餐完整额度，无需任何操作。{up?.note}
          </p>
          <Link to="/quota" className="btn secondary">查看额度与周期 →</Link>
          <Link to="/keys" className="btn secondary" style={{ marginLeft: 10 }}>API Key →</Link>
        </div>
      )}

      {order.status === 'paid' && !isDowngrade && !isUpgrade && (
        <div className="card">
          <h2>API Key 请到「API Key」页领取</h2>
          {order.credentials_status === 'taken' ? (
            <p className="muted">
              这份一次性明文已被领取过，服务端只保存 Key 摘要，<strong>无法再次查看</strong>。若遗失，请到 <Link to="/keys">API Key 页</Link> 验证登录密码后轮换；旧 Key 会立即停用。
            </p>
          ) : order.credentials_status === 'missing' ? (
            <p className="error">凭据尚未生成，请联系运营方在后台为此订单补发密钥。</p>
          ) : (
            <p className="muted">
              购买成功后系统已开通一把 API Key，明文只显示一次。请到 <Link to="/keys">API Key 页</Link> 领取并立即保存；升级、降级都沿用同一把 Key，不会再发新凭据。
            </p>
          )}
          <Link to="/keys" className="btn">前往 API Key 页 →</Link>
        </div>
      )}
    </div>
  )
}
