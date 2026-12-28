import { useState } from 'react'
import { adminAPI, formatNumber } from '../api'
import { useFetch } from '../components/useFetch'
import { Field, FieldAction } from '../components/Field'

const dailyOf = (monthly) => Math.max(1, Math.floor(Number(monthly || 0) / 20))
const emptyForm = { name: '', plan_code: '', rpm_limit: 60, concurrency_limit: 4, monthly_token_limit: 1000000 }

export default function Tenants() {
  const { data, error, reload } = useFetch(() => adminAPI.get('/admin/tenants'), [])
  const [form, setForm] = useState(emptyForm)
  const [secret, setSecret] = useState(null)
  const [quotaFor, setQuotaFor] = useState('')
  const [quota, setQuota] = useState({ plan_id: '', monthly_token_limit: 1000000, rpm_limit: 60, concurrency_limit: 4 })
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const [resetFor, setResetFor] = useState(null)
  const [resetInfo, setResetInfo] = useState(null)
  const [resetOk, setResetOk] = useState('')

  const field = (k) => (e) => setForm({ ...form, [k]: ['rpm_limit', 'concurrency_limit', 'monthly_token_limit'].includes(k) ? Number(e.target.value) : e.target.value })

  async function createTenant(e) {
    e.preventDefault()
    setBusy(true); setMsg('')
    try {
      const r = await adminAPI.post('/admin/tenants', form)
      setSecret(r)
      setForm(emptyForm)
      reload()
    } catch (err) { setMsg(err.message) } finally { setBusy(false) }
  }

  async function issueKey(id) {
    setBusy(true); setMsg('')
    try {
      const r = await adminAPI.post(`/admin/tenants/${id}/keys`, {
        rpm_limit: 60, concurrency_limit: 4,
      })
      setSecret(r)
    } catch (err) { setMsg(err.message) } finally { setBusy(false) }
  }

  async function saveQuota(e) {
    e.preventDefault()
    setBusy(true); setMsg('')
    try {
      await adminAPI.put(`/admin/tenants/${quotaFor}/quota`, quota)
      setQuotaFor(''); reload()
    } catch (err) { setMsg(err.message) } finally { setBusy(false) }
  }

  // 重置前先读当天日闸计数，把「要放行多少」摆给运营确认。
  async function openReset(t) {
    setBusy(true); setMsg(''); setResetOk(''); setResetFor(t); setResetInfo(null)
    try {
      setResetInfo(await adminAPI.get(`/admin/tenants/${t.id}/daily-usage`))
    } catch (err) { setMsg(err.message); setResetFor(null) } finally { setBusy(false) }
  }

  // 只放行当天可用限制（日闸），已用总量 / 账单不变。
  async function confirmReset() {
    setBusy(true); setMsg('')
    try {
      const r = await adminAPI.post(`/admin/tenants/${resetFor.id}/reset-daily-usage`, {})
      setResetOk(`${r.tenant_name || resetFor.name}：当天可用限制已放行，日闸 ${Number(r.before || 0).toLocaleString()} 点 → 0；已用总量不变。`)
      setResetFor(null); setResetInfo(null)
    } catch (err) { setMsg(err.message) } finally { setBusy(false) }
  }

  return (
    <>
      <h1>租户与 key</h1>
      {error && <div className="error">{error}</div>}
      {msg && <div className="error">{msg}</div>}
      {resetOk && <div className="ok-msg">{resetOk}</div>}

      {resetFor && (
        <div className="card">
          <h2>重置当天用量 · {resetFor.name}</h2>
          <p className="muted">只放行<strong>当天的可用限制</strong>（429 日闸），<strong>已用总量不变</strong>：月/周期累计、用量看板、账本流水都不动，不是删除消费记录。</p>
          {resetInfo ? (
            <>
              <div className="plan-form">
                <Field label="统计日期" hint="按网关容器时区划分，北京时间不一定在零点换日">
                  <input type="text" readOnly value={`${resetInfo.date || '-'}（${resetInfo.timezone || '-'}）`} />
                </Field>
                <Field label="当天日闸已用点数" hint="将被清零的值；用户端「今日已用」与 429 日闸读同一处">
                  <input type="text" readOnly value={`${Number(resetInfo.used_credits || 0).toLocaleString()} 点`} />
                </Field>
                <Field label="自动重置时刻" hint="不手工重置也会在此刻自动归零">
                  <input type="text" readOnly value={resetInfo.auto_reset_at || '-'} />
                </Field>
              </div>
              <div className="notice">{resetInfo.note}</div>
              <button className="danger" onClick={confirmReset} disabled={busy}>确认放行当天限制</button>{' '}
              <button className="secondary" onClick={() => { setResetFor(null); setResetInfo(null) }}>取消</button>
            </>
          ) : <p className="muted">正在读取当天用量…</p>}
        </div>
      )}

      {secret && (
        <div className="card">
          <h2>请立即保存明文（只显示这一次）</h2>
          {secret.api_key_plaintext && <><div className="muted">客户 API key</div><div className="secret">{secret.api_key_plaintext}</div></>}
          <p className="muted">API Key 只显示这一次，请交给对应租户在他们自己的服务里调用网关；注册用户也可在 www 用户中心「API Key」页自助轮换。</p>
          <button className="secondary" onClick={() => setSecret(null)}>我已保存</button>
        </div>
      )}

      <div className="card">
        <h2>创建租户并签发 key</h2>
        <form onSubmit={createTenant} className="plan-form">
          <Field label="租户名称" required hint="运营后台辨认租户用，创建后只显示一次 API Key">
            <input placeholder="租户名称" value={form.name} onChange={field('name')} required />
          </Field>
          <Field label="套餐 code" hint="留空会自动创建一个套餐；填已有 code 则复用该套餐额度">
            <input placeholder="留空自动创建" value={form.plan_code} onChange={field('plan_code')} />
          </Field>
          <Field label="RPM（每分钟请求数）" hint="同一租户每分钟最多发多少次请求，超了返回 429">
            <input type="number" value={form.rpm_limit} onChange={field('rpm_limit')} />
          </Field>
          <Field label="并发数" hint="同一租户同时进行的请求上限，流式对话会占用">
            <input type="number" value={form.concurrency_limit} onChange={field('concurrency_limit')} />
          </Field>
          <Field label="单日点数上限" hint="单日最大点数，防止一天把月额度耗光，每天零点重置">
            <input type="text" readOnly value={`${dailyOf(form.monthly_token_limit).toLocaleString()} 点（月点数 ÷ 20，自动）`} />
          </Field>
          <Field label="每月点数上限" hint="一个计费周期内累计可消耗的点数，用完后网关返回 429">
            <input type="number" value={form.monthly_token_limit} onChange={field('monthly_token_limit')} />
          </Field>
          <FieldAction><button disabled={busy}>创建</button></FieldAction>
        </form>
      </div>

      {quotaFor && (
        <div className="card">
          <h2>设置额度 · {quotaFor}</h2>
          <form onSubmit={saveQuota} className="plan-form">
            <Field label="套餐 id" hint="可留空；填了则把该租户切到指定套餐">
              <input placeholder="可留空" value={quota.plan_id} onChange={(e) => setQuota({ ...quota, plan_id: e.target.value })} />
            </Field>
            <Field label="每月点数上限" hint="一个计费周期内累计可消耗的点数">
              <input type="number" value={quota.monthly_token_limit} onChange={(e) => setQuota({ ...quota, monthly_token_limit: Number(e.target.value) })} />
            </Field>
            <Field label="RPM（每分钟请求数）" hint="同一租户每分钟最多发多少次请求">
              <input type="number" value={quota.rpm_limit} onChange={(e) => setQuota({ ...quota, rpm_limit: Number(e.target.value) })} />
            </Field>
            <Field label="并发数" hint="同一租户同时进行的请求上限">
              <input type="number" value={quota.concurrency_limit} onChange={(e) => setQuota({ ...quota, concurrency_limit: Number(e.target.value) })} />
            </Field>
            <Field label="单日点数上限" hint="单日最大点数，每天零点重置">
              <input type="text" readOnly value={`${dailyOf(quota.monthly_token_limit).toLocaleString()} 点（自动）`} />
            </Field>
            <FieldAction><button disabled={busy}>保存额度</button></FieldAction>
            <FieldAction><button type="button" className="secondary" onClick={() => setQuotaFor('')}>取消</button></FieldAction>
          </form>
        </div>
      )}

      <div className="card table-wrap">
        <h2>租户列表</h2>
        <table>
          <thead><tr><th>租户</th><th>套餐</th><th>余额</th><th>本月 token</th><th>本月费用</th><th>有效 key</th><th>操作</th></tr></thead>
          <tbody>
            {(data || []).map((t) => (
              <tr key={t.id}>
                <td>{t.name}<div className="muted" style={{ fontSize: 11 }}>{t.id}</div></td>
                <td>{t.plan}</td>
                <td>{formatNumber(t.balance)}</td>
                <td>{formatNumber(t.month_tokens)}</td>
                <td>{formatNumber(t.month_cost)}</td>
                <td>{t.active_keys}</td>
                <td>
                  <button className="secondary" onClick={() => issueKey(t.id)} disabled={busy}>签发 key</button>{' '}
                  <button className="secondary" onClick={() => { setQuotaFor(t.id); setQuota({ ...quota, monthly_token_limit: t.monthly_token_limit || 1000000 }) }}>设置额度</button>{' '}
                  <button className="secondary" onClick={() => openReset(t)} disabled={busy}>重置当天用量</button>
                </td>
              </tr>
            ))}
            {data && data.length === 0 && <tr><td colSpan="7" className="empty">还没有租户，请先在上方创建</td></tr>}
          </tbody>
        </table>
      </div>
    </>
  )
}
