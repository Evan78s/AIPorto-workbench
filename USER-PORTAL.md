# Aiporto 用户端（注册 / 登录 / 购买）

> 品牌：Aiporto｜智港 · 万模入港，统一调度
>
> 本文档面向**运营方**：如何部署用户站点、配置支付与邮件、以及用户完整购买流程。

## 一、这套系统解决了什么

原系统只有运营后台和控制台，客户要靠运营方手动签发 key。用户端补上了自助闭环：

```
用户注册 → 邮箱验证 → 登录 → 选套餐 → 支付 → 自动开通 API Key → 用户调用网关 / 在用户中心查看用量账单
```

- 用户站点独立域名：`www.aiporto.net`（Docker 容器 `user-ui`，宿主机 8082 端口）
- 网关域名：`gw.aiporto.net`（继续用原来的反代，API 与支付回调都在这里）
- 运营后台：`admin.aiporto.net`（不变）

## 二、升级部署（已有服务器）

### 1. 拉取新代码并重建

```bash
cd /www/docker/aiporto
git pull
# 用户端容器首次需要构建
docker compose -f docker-compose.prod.yaml up -d --build --force-recreate gateway user-ui admin-ui
```

> 注意：数据库迁移 `004_user_portal.sql` **不会**自动在已有库执行（Compose 的 initdb 只在首次初始化空库时跑）。必须按下一步手动补跑。

### 2. 补跑数据库迁移

```bash
cd /www/docker/aiporto
bash scripts/migrate-user-portal.sh
```

看到 `users / email_tokens / user_sessions / orders / payments / refunds` 六张表即成功。该脚本可重复执行。

### 3. 配置 .env

在 `.env` 至少补充（完整说明见 `.env.example`）：

```ini
USER_PORTAL_URL=https://www.aiporto.net
PUBLIC_BASE_URL=https://gw.aiporto.net

# 邮件必填，否则注册接口返回 503
SMTP_HOST=smtp.your-provider.com
SMTP_PORT=587
SMTP_USER=your-account
SMTP_PASS=your-password
SMTP_FROM=Aiporto 智港 <no-reply@aiporto.net>
SMTP_TLS=starttls

# 支付按需启用，均未启用则只显示对公转账
ALIPAY_ENABLED=false
WECHAT_ENABLED=false
```

改完 `.env` **必须**重建容器才会生效：

```bash
docker compose -f docker-compose.prod.yaml up -d --force-recreate gateway user-ui
```

> `docker compose restart` 不会重新读取 `.env`，务必用 `up -d --force-recreate`。

### 4. 宝塔新增用户站点

1. 宝塔 → 网站 → 添加站点，域名填 `www.aiporto.net`，目录随意（纯反代）。
2. 站点设置 → 反向代理 → 添加反代：
   - 目标 URL：`http://127.0.0.1:8082`
   - 发送域名：`$host`
3. 配置文件里加上 `proxy_buffering off;`（与 admin 站点一致）。
4. 申请 Let's Encrypt SSL，强制 HTTPS。

**网关站点（`gw.aiporto.net`）还需新增支付回调的反代**——它走的是 `/api/user/pay/...`，已被现有 `/api/` 反代覆盖，无需额外配置。但要确保：
- 回调地址是公网可访问的 HTTPS（`PUBLIC_BASE_URL` 填 `https://gw.aiporto.net`）；
- 支付宝/微信商户平台里登记的回调地址与 `.env` 中的 `ALIPAY_NOTIFY_URL` / `WECHAT_NOTIFY_URL` 完全一致。

## 三、用户完整流程（自助）

1. 打开 `https://www.aiporto.net`，点「免费注册」，填邮箱和密码。
2. 收到验证码邮件，回填 6 位验证码 + 再次输入密码，注册成功。
3. 浏览器保持登录态（令牌只存 sessionStorage，关闭标签页需重新登录）。登录后默认进入「模型配置」页，可先查看已接入的可用模型。
4. 如还没有套餐，从「模型配置」页点「去选择套餐」，选支付宝 / 微信 / 对公转账，确认支付。
5. 支付完成后：
   - 支付宝：跳转回用户站点的订单页；
   - 微信：订单页显示二维码，扫码后点「刷新状态」；
   - 对公转账：页面显示收款信息，线下打款后等待运营方在后台确认。
6. 订单状态变为「已支付」后，点「领取密钥」，一次性拿到 `sk-wb-...`（调用网关的 API Key）。
   
   **明文只显示这一次**，请立即保存。服务端只存 Key 摘要，无法找回旧明文；如遗失，可在「模型配置」验证登录密码后自助创建或轮换新 Key，旧 Key 会立即失效。用户中心的用量、费用与账单直接使用当前邮箱登录态，不再向用户签发或展示 `cw-` 控制台令牌。

### 套餐升级合并（补差价，沿用原 Key）

已有生效套餐的用户在「选择套餐」页再选更高档，系统会自动识别为**升级**，而不是再开一份新套餐：

- **沿用原 API Key**：支付成功后只改订阅档位并同步该租户所有 active Key 的 RPM / 并发 / 日额度，**不发新 Key、不发新控制台令牌、不写待领取凭据**。订单详情页显示「升级已合并 · 沿用原 API Key」，不再出现「领取密钥」；运营后台对升级单执行「补发密钥」会返回 409，请让用户在「我的套餐」自助轮换 Key。
- **按「新套餐全价 − 旧套餐剩余价值抵扣」补差价**：先算旧套餐本计费周期的剩余比例 `r = (旧档月点数 − 已用点数) / 旧档月点数`，剩余价值 `= 旧档月费 × r`（按分舍入），实付 `= 新档月费 − 剩余价值`。例如 ¥49 套餐剩 31.1%，剩余价值 ¥15.24，升到 ¥150 档实付 `150 − 15.24 = ¥134.76`。报价由 `GET /api/user/upgrade/quotes` 一次性给出，页面显示新套餐全价、抵扣金额、剩余比例、实付补差价与升级后完整额度；同档 / 降级 / 币种不一致标为「不可升级」并显示原因。允许跨级（入门版一次升到专业版）。
- **金额在下单时锁定**：`orders.upgrade_meta` 保存下单时的旧/新套餐、已用点数、剩余比例、剩余价值抵扣与实付金额，支付回调按这份快照执行，不受「下单 → 支付」之间继续消耗点数影响；回调重试靠 Redis `SETNX` 幂等标记，不会重复开通。
- **支付起算完整计费周期**：支付成功时 `subscriptions.period_start` 置为支付时刻，月用量计数器按新周期换 key 归零，**立即获得完整新套餐额度**；之后按日历月推进（月末锚点自动 clamp，如 1/31 → 2/28 → 3/31），周期结束自动重置。`/quota` 面板的「周期重置」显示的就是这个时间。存量套餐（升级合并上线前购买）仍是自然月、次月 1 号重置，不受影响。
- **天然防套利**：旧套餐快用满时 `r → 0`，抵扣趋近 0、实付趋近新套餐全价；刚开通就升级 `r = 1`，实付就是档差。因此不再需要 10% 最低计费比例，也不再往月计数器注入「升级折算量」，`/quota` 不再单独拆分折算量。

历史存量（升级合并上线前重复购买、手里多把 Key 的用户）由运维显式执行 `bash scripts/fix-upgrade-merge.sh` 幂等对齐，详见 `PRICING-SETUP.md` §9。

### 用户中心（本次新增）

登录后的顶栏右上角显示用户头像与昵称，点击展开菜单：

- **模型配置**（`/workbench`，登录后默认落地页）：一页完成接入——选模型名、复制 base URL / curl / Agent 配置、查看每把 Key 的本月用量、创建或轮换 Key、查看套餐额度。旧「我的套餐」「可用模型」页仍保留，便于查看历史数据。
- **额度用量**（`/quota`）：一次看全四个维度的限额与实时用量——**本月点数**（租户级）、**单日点数**（每把 Key 独立）、**每分钟请求（RPM）**、**并发数**；另含每把 Key 的独立额度明细、日/月重置时间（服务器时区 + 北京时间对照）、以及「当前为什么返回 429」的明确诊断。数据直接读取网关限流计数器 `gw:cr:* / gw:rpm:* / gw:conc:*`，**已用点数与 429 判定同源**，每 30 秒自动刷新；Redis 不可用时自动降级为已入账用量并标明口径差异。单日点数按每把 Key 独立计算与重置，多把 Key 的额度不会互相叠加——这正是「日额度用完了却看不到」的原因，现在会直接显示是哪几把 Key 已用尽、还有多久重置。
  面板还会按「今日已入账点数 ÷ token」反算**当前扣点倍率**（同时显示兜底倍率）与**单次请求预扣点数**：网关放行条件是「已用 + 本次预扣 ≤ 上限」，预扣按（输入 token 估算 + 最多 4096 输出 token）× 倍率计算，因此进度条没到 100% 也可能返回 `429 daily_credits`。这种情况会单独出诊断条并标出「剩余不足一次请求」的 Key；若当前扣点倍率明显高于基准值 10（例如 80 或更高），说明有模型按真实上游模型名没匹配上价格行、走了兜底倍率，可用 `bash scripts/apply-pricing.sh --verify` 查看「未配价格的启用路由」（见 `PRICING-SETUP.md` §8）。
- **用量账单**（`/usage`）：顶部内嵌额度摘要；下方按已入账用量给出本月费用、余额、按天点数趋势、按模型统计（含 token 与点数）、充值记录，并导出 CSV；无需 `cw-` 控制台令牌。账单是已入账口径，与上方实时额度面板可能略有差异（含处理中请求的预扣）。
- **个人资料**（`/profile`）：修改昵称、修改密码。改密码需校验旧密码，成功后所有会话失效，需重新登录。邮箱是登录标识，不可修改。
- **我的套餐**（`/my-plan`）：查看套餐名称、编码、月费与已开通的 API Key 前缀，并内嵌完整额度面板；验证当前密码后可自助轮换 API Key（旧 Key 立即停用，新明文只显示一次）。
- **可用模型**（`/models`）：列出运营方在后台接入、且当前账号可调用的全部模型。每个别名可一键复制，并显示对应的真实模型与厂商；同一别名挂多家厂商时网关会自动分配。这是「后台接入 → 用户可选」链条的关键页面。
- **接入指南**（`/docs`，无需登录也可看）：完整的 API 对接说明，base URL 由后端 `PUBLIC_BASE_URL` 自动下发，包含 curl / Python / Node.js 示例、Agent 通用配置（同 DeepSeek 官方三项）、SSE 流式示例和常见问题。

### 模型列表：后台接入 → 用户可选

运营方在后台「简易设置 / 厂商管理 + 模型路由」里接入的厂商与模型，会自动出现在用户端 `/models` 和网关 `GET /v1/models` 里，用户无需运营方逐个告知别名。

- **用户端页面**：`GET /api/user/models`（需登录会话），返回 `{models:[{alias, model, provider, priority}]}`。
- **网关标准接口**：`GET /v1/models`（需客户 Key `sk-wb-`），返回 OpenAI 兼容的 `{"object":"list","data":[{"id":模型名,...}]}`，可被 OpenAI SDK / Cursor / OpenClaw 等 **OpenAI 兼容**客户端用来拉取可选模型。Claude Code 不走这个接口。

两处使用**完全相同的过滤口径**：路由启用、厂商 active、至少一把活跃密钥、且路由为全局或该租户专属——保证用户「看得到的」一定「调得通」。对话请求里 `model` 填模型名（网关内部叫别名），网关改写成真实模型名转发；同一模型名有多家厂商时按优先级/权重自动分配，并支持故障转移。

### 客户端接入：与 DeepSeek 官方一致

网关对外就是 OpenAI 兼容 API，客户端只需三项，和 DeepSeek 官方接入的填法完全同构：

| 配置项 | Aiporto 网关 | DeepSeek 官方 |
| --- | --- | --- |
| Base URL | `https://gw.aiporto.net/v1`（由 `PUBLIC_BASE_URL` 下发） | `https://api.deepseek.com` |
| API Key | `sk-wb-...` | `sk-...` |
| Model | 运营方配置的模型名，建议直接用 `deepseek-chat` 等厂商官方名 | `deepseek-chat` / `deepseek-reasoner` |

系统允许**别名与厂商真实模型名完全相同**，运营方在「简易设置 / 模型路由」里把别名直接设成厂商官方模型名即可（后台有「别名同真实模型」一键同步），客户端代码就与 DeepSeek 官方教程一致，只换地址与 Key。任何支持自定义 OpenAI 端点的 Agent 软件（Cursor、Cline、OpenClaw、Continue、Cherry Studio 等）都按这三项配置；`GET /v1/models` 可用于自动拉取模型名。完整 curl / Python / Node.js 示例见用户端 `/docs`。

### Claude Code 直连网关（Anthropic 原生）

网关提供 `POST /v1/messages`（及 `POST /v1/messages/count_tokens`），Claude Code 只用 Anthropic Messages 协议也能直连，不必再经 CC Switch 之类的本地转换代理。在 `~/.claude/settings.json` 的 `env` 块填：

```json
{
  "env": {
    "ANTHROPIC_BASE_URL": "https://gw.aiporto.net",
    "ANTHROPIC_AUTH_TOKEN": "sk-wb-你的APIKey",
    "ANTHROPIC_MODEL": "你的模型名",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL": "你的模型名",
    "ANTHROPIC_DEFAULT_SONNET_MODEL": "你的模型名",
    "ANTHROPIC_DEFAULT_OPUS_MODEL": "你的模型名",
    "CLAUDE_CODE_SUBAGENT_MODEL": "你的模型名",
    "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"
  }
}
```

- `ANTHROPIC_BASE_URL` 填网关根地址，**不带 `/v1`**；用 `ANTHROPIC_API_KEY`（发 `x-api-key` 头）也支持。
- `ANTHROPIC_MODEL` 填「可用模型」页显示的名字（如 `deepseek-flash`、`ark-code-latest`），**不要填 `claude-sonnet-5`**——那不是你账号里的模型，会报 `may not exist or you may not have access`。
- 两种上游模式：运营方若把通道协议设成 `anthropic_messages`（方舟订阅套餐的 `/api/plan`、`/api/coding`，不带 `/v3`），网关**纯透传、零协议转换**，延迟最低；若上游是 OpenAI 兼容（DeepSeek 等），网关自动完成请求/响应/SSE 流式/工具调用的双向转换，Claude Code 也能用所有已接入模型。
- 两种模式都走同一套客户 Key 鉴权、限流、路由与计量，用量在「模型配置」页可见。
- 若上游是方舟订阅套餐，`/api/v3` 是按量计费端点，不会消耗订阅额度；原生协议请用不带 `/v3` 的地址。

### API Key 自助创建与轮换

用户端「模型配置」页同时提供「创建 Key」和「轮换 Key」，两者都要验证当前登录密码：

- **创建**：新增一把 Key，可给不同应用分开用（最多 20 把有效 Key），限额继承当前生效套餐。
- **轮换**：停用同一租户下所有 active Key 后签发新 Key；未领取的旧凭据也会被清空，避免领到已失效的 Key。

对应接口：

```bash
# 创建新 Key（name 可选）
curl -X POST -H "Authorization: Bearer <用户会话令牌>" \
  -H "Content-Type: application/json" \
  -d '{"password":"当前登录密码","name":"我的 Agent"}' \
  https://www.aiporto.net/api/user/keys

# 轮换：旧 Key 立即停用
curl -X POST -H "Authorization: Bearer <用户会话令牌>" \
  -H "Content-Type: application/json" \
  -d '{"password":"当前登录密码"}' \
  https://www.aiporto.net/api/user/keys/rotate
```

成功后返回新的 `api_key_plaintext`（只返回这一次），服务端只存 HMAC 摘要，无法找回旧明文。

> 昵称字段在 `migrations/005_user_profile.sql`，需执行迁移后才能保存昵称。未迁移时页面自动降级（昵称显示邮箱前缀），不影响登录和主流程。

## 四、运营方后台操作

运营后台（`/admin`）新增菜单数据接口（当前需通过 API 调用，后续可加前端页面）：

```bash
# 订单列表
curl -H "Authorization: Bearer <管理员会话令牌>" https://admin.aiporto.net/api/admin/user-orders

# 确认对公转账（把订单号换成用户的订单号）
curl -X POST -H "Authorization: Bearer <管理员会话令牌>" \
  https://admin.aiporto.net/api/admin/user-orders/AP20260101123456-ABC12345/confirm
```

确认后系统会自动开通套餐与 API Key，用户订单页状态自动更新；用量与账单通过用户中心登录态查看。订单列表会显示「首次购买 / 升级补差价」类型。对 `order_kind='upgrade'` 的升级单，确认对公转账走的是同一套「升级合并」逻辑（沿用原 Key、不发新凭据）；`user-orders/{id}/reissue` 补发密钥接口对升级单返回 409，请让用户在「我的套餐」自助轮换 Key。

## 五、安全说明

- 密码用 bcrypt 存储；会话令牌、API Key 及运营侧控制台令牌都只存 HMAC 摘要，明文只返回一次。用户中心接口从登录会话推导 `tenant_id`，不接受前端传入租户参数。
- 邮箱验证码只存 HMAC 摘要，5 分钟有效，最多 5 次尝试。
- 支付回调验签 + 金额比对 + 订单号幂等，重复回调不会重复开通；原始回调留痕在 `payments.raw_notify`。
- 领取密钥的接口用行锁，防止并发重复领取；领取后明文临时字段立即清空。
- 私钥（支付宝/微信）在 `.env` 里只以 base64(PEM) 形式存在，绝不写进代码或前端。
