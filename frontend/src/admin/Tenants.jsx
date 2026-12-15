import { useState } from 'react'
import { adminAPI, formatNumber } from '../api'
import { useFetch } from '../components/useFetch'
import { Field, FieldAction } from '../components/Field'

const emptyForm = { name: '', plan_code: '', rpm_limit: 60, concurrency_limit: 4, daily_token_limit: 100000, monthly_token_limit: 1000000 }

export default function Tenants() {
  const { data, error, reload } = useFetch(() => adminAPI.get('/admin/tenants'), [])
  const [form, setForm] = useState(emptyForm)
  const [secret, setSecret] = useState(null)
  const [quotaFor, setQuotaFor] = useState('')
  const [quota, setQuota] = useState({ plan_id: '', monthly_token_limit: 1000000, rpm_limit: 60, concurrency_limit: 4, daily_token_limit: 100000 })
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')

  const field = (k) => (e) => setForm({ ...form, [k]: ['rpm_limit', 'concurrency_limit', 'daily_token_limit', 'monthly_token_limit'].includes(k) ? Number(e.target.value) : e.target.value })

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
        rpm_limit: 60, concurrency_limit: 4, daily_token_limit: 100000,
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

  return (
    <>
      <h1>租户与 key</h1>
      {error && <div className="error">{error}</div>}
      {msg && <div className="error">{msg}</div>}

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
            <input type="number" value={form.daily_token_limit} onChange={field('daily_token_limit')} />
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
              <input type="number" value={quota.daily_token_limit} onChange={(e) => setQuota({ ...quota, daily_token_limit: Number(e.target.value) })} />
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
                  <button className="secondary" onClick={() => { setQuotaFor(t.id); setQuota({ ...quota, monthly_token_limit: t.monthly_token_limit || 1000000 }) }}>设置额度</button>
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
