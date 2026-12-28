import { useFetch } from '../components/useFetch'
import { adminAPI } from '../api'

const fmt = (v, digits = 2) => Number(v || 0).toLocaleString('zh-CN', { maximumFractionDigits: digits })
const pct = (v) => `${fmt(v, 1)}%`

// 方舟「按量 / Agent Plan M / L」通道成本对比与后台配置指引。
// 数据全部来自后端 /admin/pricing/ark-guide（唯一真源 internal/capability/ark_pricing.go），
// 前端不另写一份价格或系数，避免官方调价后页面与后端建议倍率漂移。
export default function ArkPricingGuide() {
  const guide = useFetch(() => adminAPI.get('/admin/pricing/ark-guide'), [])
  const g = guide.data
  if (!g) return null
  const plans = g.plans || []
  const models = g.models || []

  return (
    <div className="card table-wrap">
      <h2>方舟通道成本对比与配置指引 <span className="badge">{g.updated} 复核</span></h2>
      <div className="notice">
        <strong>一句话结论：</strong>{g.headline}
      </div>
      <p className="muted">
        {g.formula} 系数 k = <strong>{fmt(g.customer_coefficient, 2)}</strong>（与下方「建议」列同源）。
        {g.source_note}
      </p>

      <h3>先按这五步配（照做就不会填错）</h3>
      <ol className="muted" style={{ lineHeight: 1.9, paddingLeft: 22 }}>
        {(g.config_steps || []).map((s, i) => <li key={i}>{s}</li>)}
      </ol>

      <h3>四档套餐：M 与 L 到底差在哪</h3>
      <p className="muted">
        四档「月费 ÷ 月 AFP」都是 <strong>{fmt(g.afp_yuan_per_unit, 3)} 元/AFP</strong>，
        所以 M 与 L 的<strong>单位成本完全相同</strong>；L 多花的 300 元买到的是 2.5 倍额度、2.5 倍三级限额、视频生成能力和更高 TPM 档位。
      </p>
      <table>
        <thead>
          <tr><th>档位</th><th>月费</th><th>月额度 AFP</th><th>周 / 5 小时限额</th><th>日额度</th><th>视频生成</th><th>建议项目</th><th>说明</th></tr>
        </thead>
        <tbody>
          {plans.map((p) => (
            <tr key={p.code} style={p.code === 'medium' || p.code === 'large' ? { background: 'rgba(37,99,235,.06)' } : undefined}>
              <td><strong>{p.name}</strong>{p.code === 'medium' || p.code === 'large' ? ' ★' : ''}</td>
              <td>¥{fmt(p.price_per_month, 0)}</td>
              <td>{fmt(p.monthly_afp, 0)}</td>
              <td>{fmt(p.weekly_afp, 0)} / {fmt(p.five_hour_afp, 0)}</td>
              <td>{fmt(p.daily_afp, 0)}</td>
              <td>{p.video_supported ? '支持' : <span className="muted">不支持</span>}</td>
              <td>{p.projects}</td>
              <td className="muted">{p.note}</td>
            </tr>
          ))}
        </tbody>
      </table>

      <h3>逐个模型：单位成本与毛利（元 / 百万 token）</h3>
      <p className="muted">
        「按量 8:2」= 0.8 × 输入单价 + 0.2 × 输出单价；「客户价」= k × 按量 8:2，就是后台该填的两列倍率的加权值。
        「成本占比」= 套餐成本 ÷ 按量成本，越低说明套餐通道越便宜。
      </p>
      <table>
        <thead>
          <tr>
            <th>模型</th><th>AFP 系数</th><th>套餐成本<br />（M / L 相同）</th>
            <th>按量原价 入 / 出</th><th>按量 8:2</th><th>客户价</th>
            <th>成本占比</th><th>套餐毛利</th><th>按量毛利</th>
          </tr>
        </thead>
        <tbody>
          {models.map((m) => (
            <tr key={m.model}>
              <td><code>{m.model}</code>{m.note && <div className="muted" style={{ fontSize: 11 }}>{m.note}</div>}</td>
              <td>{fmt(m.afp_coefficient, 2)}{m.original_coefficient > 0 && <span className="muted"> (原 {fmt(m.original_coefficient, 2)})</span>}</td>
              <td><strong>{fmt(m.subscription_cost_per_1m)}</strong></td>
              <td>{m.has_payg_price ? `${fmt(m.payg_input)} / ${fmt(m.payg_output)}` : <span className="muted">官方无报价</span>}</td>
              <td>{m.has_payg_price ? fmt(m.payg_blended_cost_per_1m) : '—'}</td>
              <td>{m.has_payg_price ? fmt(m.customer_price_per_1m) : <span className="muted">走兜底倍率</span>}</td>
              <td>{m.has_payg_price ? pct(m.cost_ratio_pct) : '—'}</td>
              <td>{m.has_payg_price ? <strong>{pct(m.subscription_margin_pct)}</strong> : '—'}</td>
              <td style={{ color: m.payg_margin_pct < 0 ? 'var(--danger)' : undefined }}>{m.has_payg_price ? pct(m.payg_margin_pct) : '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>

      <h3>同样的月费，套餐能换多少 token（百万 token / 月）</h3>
      <p className="muted">
        「按量可换」= 同月费 ÷ 按量 8:2 成本；「倍数」= 套餐可换 ÷ 按量可换。
        这就是套餐通道的价差来源，也是「为什么不能按套餐折算价填倍率」的直观答案。
      </p>
      <table>
        <thead>
          <tr><th>模型</th><th>M（¥200/月）套餐可换</th><th>同价按量可换</th><th>倍数</th><th>L（¥500/月）套餐可换</th><th>同价按量可换</th><th>倍数</th></tr>
        </thead>
        <tbody>
          {models.map((m) => (
            <tr key={m.model}>
              <td><code>{m.model}</code></td>
              <td><strong>{fmt(m.medium_monthly_tokens_m, 0)}</strong></td>
              <td>{m.has_payg_price ? fmt(m.payg_tokens_for_medium_fee_m) : '—'}</td>
              <td>{m.has_payg_price && m.payg_tokens_for_medium_fee_m > 0 ? `${fmt(m.medium_monthly_tokens_m / m.payg_tokens_for_medium_fee_m, 1)}×` : '—'}</td>
              <td><strong>{fmt(m.large_monthly_tokens_m, 0)}</strong></td>
              <td>{m.has_payg_price ? fmt(m.payg_tokens_for_large_fee_m) : '—'}</td>
              <td>{m.has_payg_price && m.payg_tokens_for_large_fee_m > 0 ? `${fmt(m.large_monthly_tokens_m / m.payg_tokens_for_large_fee_m, 1)}×` : '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>

      <h3>红线与风险</h3>
      <ul className="muted" style={{ lineHeight: 1.9, paddingLeft: 22 }}>
        {(g.warnings || []).map((w, i) => <li key={i}>{w}</li>)}
      </ul>
    </div>
  )
}
