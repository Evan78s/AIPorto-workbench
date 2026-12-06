import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { userAPI } from '../api'

const STATUS = { pending: '待支付', paid: '已支付', cancelled: '已取消', failed: '失败', refunded: '已退款' }

export default function Orders() {
  const [orders, setOrders] = useState([])
  const [error, setError] = useState('')
  useEffect(() => {
    userAPI.orders().then(setOrders).catch((e) => setError(e.message))
  }, [])

  return (
    <div>
      <h1>我的订单</h1>
      <p className="muted">
        这里只是<strong>购买记录</strong>：一个账户始终只有一个生效套餐，升级与降级都合并到同一份订阅、沿用同一把 <Link to="/keys">API Key</Link>，不会因下单而多出套餐或 Key。
      </p>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="card table-wrap">
        <table>
          <thead><tr><th>订单号</th><th>类型</th><th>套餐</th><th>金额</th><th>状态</th><th>支付方式</th><th>下单时间</th><th>操作</th></tr></thead>
          <tbody>
            {orders.map((o) => (
              <tr key={o.order_no}>
                <td><code>{o.order_no}</code></td>
                <td>{o.order_kind === 'upgrade'
                  ? <span className="badge ok">升级补差价</span>
                  : o.order_kind === 'downgrade'
                    ? <span className="badge">降级 · 下周期生效</span>
                    : <span className="badge">首次购买</span>}</td>
                <td>{o.plan}</td>
                <td>¥{Number(o.amount).toFixed(2)} {o.currency}</td>
                <td><span className={`badge ${o.status === 'paid' ? 'ok' : ''}`}>{STATUS[o.status] || o.status}</span></td>
                <td>{o.channel || (o.order_kind === 'downgrade' ? '无需支付' : '—')}</td>
                <td>{o.created_at}</td>
                <td><Link to={'/orders/' + encodeURIComponent(o.order_no)}>详情</Link></td>
              </tr>
            ))}
            {orders.length === 0 && <tr><td colSpan="8" className="empty">还没有订单，<Link to="/plans">去看看套餐</Link></td></tr>}
          </tbody>
        </table>
      </div>
    </div>
  )
}
