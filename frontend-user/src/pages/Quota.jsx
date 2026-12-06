import { Link } from 'react-router-dom'
import QuotaPanel from '../components/QuotaPanel'

export default function Quota() {
  return (
    <div>
      <h1>额度与用量</h1>
      <p className="muted">
        一次看全四个维度的限额与实时用量：本月点数、单日点数、每分钟请求（RPM）、并发数。
        数据直接读取网关限流计数器（已用点数与 429 判定同源），每 30 秒自动刷新。
        网关放行条件是「已用 + 本次请求预扣 ≤ 上限」，所以进度条未满但剩余不足一次请求时也可能返回 429，面板会单独标出并诊断。
        「点数」是内部计量单位（基准模型 1 token = 10 点，更贵的模型按倍率多扣）；1 元 = 100 万点，一次典型对话约 20,000 点、折合约 ¥0.02。面板会把限额同时换算成大致对话次数，方便对照自己的实际用量。
        新购或升级套餐后，计费周期<strong>从支付时刻起算</strong>，按日历月推进：支付成功时月用量清零、立即获得完整新套餐额度，周期结束自动重置。存量套餐仍沿用自然月（次月 1 号重置）。面板里的「周期重置」显示的就是你这个租户当前周期的结束时间。
      </p>

      <QuotaPanel />

      <div className="card">
        <h2>相关页面</h2>
        <p className="muted" style={{ marginTop: 0 }}>
          额度用完不会自动扣费，也不会额外收费；想立刻增加用量可升级套餐，或改用仍有额度的 API Key。
        </p>
        <Link to="/usage" className="btn secondary">用量与账单 →</Link>
        <Link to="/my-plan" className="btn secondary" style={{ marginLeft: 10 }}>我的套餐 →</Link>
        <Link to="/plans" className="btn secondary" style={{ marginLeft: 10 }}>升级套餐 →</Link>
      </div>
    </div>
  )
}
