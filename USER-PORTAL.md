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

看到 `users / email_tokens / user_sessions / orders / payments / refunds` 六张表即成功。该脚本可重复执行。网关侧迁移 `migrations/001`–`014` 由 `bash scripts/update.sh` 顺序执行，**迁移必须先于代码部署**；最新 `014_capability_endpoints.sql` 给 `routing_rules` 加能力类型、端点路径覆盖与按次点数三列（默认 chat、不回填，存量行为不变）。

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
6. 订单状态变为「已支付」后，到用户中心的 **「API Key」页**（`/keys`）领取，一次性拿到 `sk-wb-...`（调用网关的 API Key）。订单只是购买记录，**不在订单详情里领取 Key**。

   **明文只显示这一次**，请立即保存。服务端只存 Key 摘要，无法找回旧明文；如遗失，可在「API Key」页验证登录密码后自助轮换新 Key，旧 Key 会立即失效。一个账户只保留<strong>一把生效 Key</strong>，升级、降级套餐都沿用同一把，不需要重新领取。用户中心的用量、费用与账单直接使用当前邮箱登录态，不依赖任何运营侧遗留令牌。

### 唯一套餐 + 全局 API Key 页（升级 / 降级）

一个账户（租户）**只有一个生效套餐、一把生效 API Key**。订单只是购买记录，不代表多份并行套餐；套餐变更只有「升级」和「降级」两种方式，都合并到同一条 `subscriptions` 记录、沿用同一把 Key。四个维度额度（月点数、当日点数、RPM、并发）全部是**账户级**的：额度数值来自当前生效套餐 `plans`，Redis 计数器按 `tenantID` 分区，所有 Key 共用一份，不会叠加、也不会出现「不同 Key 额度不同」。`api_keys` 上的 `rpm_limit / concurrency_limit / daily_token_limit` 只是开通快照，**不再参与鉴权**。

- **全局 Key 页（`/keys`）**：统一领取一次性明文、查看当前 Key 摘要与用量、验证密码轮换。订单详情页只显示「前往 API Key 页」，不再提供「领取密钥」按钮。运营后台对 `upgrade` / `downgrade` 单执行「补发密钥」会返回 409（套餐变更不发新 Key）。
- **升级补差价**：已有套餐时选更高档识别为升级，沿用原 Key，按「新套餐全价 − 旧套餐剩余价值抵扣」补差价。先算剩余比例 `r = (旧档月点数 − 已用点数) / 旧档月点数`，剩余价值 `= 旧档月费 × r`（按分舍入），实付 `= 新档月费 − 剩余价值`。例如 ¥49 套餐剩 31.1%，剩余价值 ¥15.24，升到 ¥150 档实付 `150 − 15.24 = ¥134.76`。报价由 `GET /api/user/upgrade/quotes` 给出，允许跨级；同档或币种不一致标为「不可切换」。金额在下单时锁定进 `orders.upgrade_meta`，支付回调按快照执行，不受下单后继续消耗点数影响。
  **存量遗留套餐兜底**：若运营在后台重建过 `plans` 表，老订阅可能仍指向 `price_per_month=0` 的旧套餐行（如 `pro-monthly`，月点数还是旧口径 50 万）。这时直接用 0 元算会得到「抵扣 ¥0、实付=新套餐全价」，看起来就像补差价没计算。新版会用该用户**最近一笔已支付订单的实收金额**还原旧套餐月费（返回 `price_source=order` 与 `price_note`），例如实付 ¥49、剩余 27.78% → 抵扣 ¥13.61，升 ¥50 档实付 ¥36.39；连订单都查不到时返回 `warning` 明确告知，不再给出误导性全价。前端报价接口失败也会显式报错并提供「重新加载报价」，不再静默按原价展示。彻底解决仍需运维跑 `bash scripts/fix-legacy-plans.sh --to <code> --apply` 把老订阅迁到现行套餐（见 `PRICING-SETUP.md` §10）。
- **降级（下周期生效、不收钱）**：已有套餐时选更低档识别为 `order_kind='downgrade'`，金额 0、不走支付渠道，落单即 `paid` 并写入 `subscriptions.pending_plan_id` + `pending_effective_at`；当前计费周期继续按原套餐额度使用，**不退款、不补收、不重开周期、不清零已用点数**，周期结束由 `billing.EffectivePlanIDExpr` 自动切到低档。报价在 `GET /api/user/upgrade/quotes` 的 `downgrade` 字段里给出 `effective_at` 与说明。生效前再升级到更高档会覆盖这次预约。
- **支付起算完整计费周期**：新购 / 升级支付成功时 `subscriptions.period_start` 置为支付时刻，月用量计数器按新周期换 key 归零、立即获得完整新套餐额度；之后按日历月推进（月末锚点自动 clamp，如 1/31 → 2/28 → 3/31），周期结束自动重置。`/quota` 的「周期重置」显示的就是这个时间。存量订阅（`period_start=NULL`）仍按自然月、次月 1 号重置，**绝不回填**该列。
- **天然防套利**：旧套餐快用满时 `r → 0`，实付趋近新套餐全价；刚开通就升级 `r = 1`，实付就是档差。因此不需要 10% 最低计费比例，也不往月计数器注入「升级折算量」。

历史存量（升级合并上线前重复购买、手里多把 Key 且额度各自为政的用户）由运维显式执行 `bash scripts/fix-upgrade-merge.sh` 幂等合并：默认只保留最早一把 active Key、停用其余、清空混着废 Key 的一次性明文；被清掉明文的用户到 `/keys` 轮换即可。详见 `PRICING-SETUP.md` §9。

### 用户中心（主导航 5 个入口）

登录后顶栏固定 **5 个主入口**：模型配置 / 套餐 / 额度用量 / API Key / 用量账单。右上角头像菜单只放二级入口（个人资料、我的订单、可用模型、接入指南、退出登录）。原「我的套餐」`/my-plan` 已砍掉，旧书签自动跳转到 `/quota`；套餐信息在 `/plans`、`/quota`、`/workbench` 都能看到。这样「一个账户一个套餐、一把 Key」在页面上就是一条直线，不用在多个页面之间找 Key。

- **模型配置**（`/workbench`，登录后默认落地页）：选模型名、复制 base URL / curl / Agent 配置、查看套餐与用量。**不再**在这里创建或轮换 Key——Key 操作统一收敛到 `/keys` 页。
- **套餐**（`/plans`）：后台配置的各档套餐与大致对话次数换算；已有套餐时高档显示「升级补差价」及结算明细（新套餐全价、旧套餐剩余价值抵扣、当前周期已用点数、实付补差价），低档显示「降级 · 下周期生效」及 0 元确认，当前档标为不可切换。
- **额度用量**（`/quota`）：一次看全四个维度的限额与实时用量——**本月点数**、**账户当日点数**、**RPM**、**并发数**，四者全部账户级；另含日/月重置时间（服务器时区 + 北京时间对照）、「额度归属」说明以及「当前为什么返回 429」的明确诊断。数据直接读取网关限流计数器 `gw:cr:*`（月/日）、`gw:rpm2:*`、`gw:conc2:*`，**已用点数与 429 判定同源**，每 30 秒自动刷新；Redis 不可用时自动降级为已入账用量并标明口径差异。
  面板还会按「今日已入账点数 ÷ token」反算**当前扣点倍率**（同时显示兜底倍率）与**单次请求预扣点数**：网关放行条件是「已用 + 本次预扣 ≤ 上限」，预扣按（输入 token 估算 + 最多 4096 输出 token）× 倍率计算，因此进度条没到 100% 也可能返回 `429 daily_credits`，这种情况会单独出诊断条。若当前扣点倍率明显高于基准值 10（例如 80 或更高），说明有模型按真实上游模型名没匹配上价格行、走了兜底倍率，可用 `bash scripts/apply-pricing.sh --verify` 查看「未配价格的启用路由」（见 `PRICING-SETUP.md` §8）。**换 Key 不会增加额度**，因为所有 Key 共用一份账户额度。
- **API Key**（`/keys`）：全局 Key 页。查看当前 Key 摘要与用量、领取一次性明文、验证登录密码轮换。明文只在领取 / 创建 / 轮换时显示一次。
- **用量账单**（`/usage`）：顶部内嵌额度摘要；下方「本计费周期账单总览」给出周期起止、本月点数 / 剩余点数、本月费用、余额，以及按天点数趋势、按模型统计（含 token 与点数）、充值记录，并可导出 CSV。**总览的已用点数与上方额度面板完全同源**（同一计费周期、同一网关硬闸计数器 `currentCycleCredits`），所以两处进度条一致，不会再出现「额度显示没用完、账单总览却 100%」。周期边界由网关按 `quota.CreditPeriod` 派生（存量订阅自然月、新购/升级支付锚点周期），不再用数据库本地时间的自然月；费用与 token 仍是已入账账单口径，与实时点数可能略有差异。
- 二级入口（头像菜单）：**个人资料**（`/profile`，改昵称 / 改密码，改密码后所有会话失效）、**我的订单**（`/orders`，纯购买记录）、**可用模型**（`/models`，列出后台接入且当前账号可调用的全部模型，标注**功能性质**（文本 / 图片 / 视频等）、可一键复制别名、按类型筛选）、**接入指南**（`/docs`，无需登录也可看，含 curl / Python / Node.js 示例、Agent 通用配置、SSE 流式示例与常见问题）。

### 模型列表：后台接入 → 用户可选

运营方在后台「简易设置 / 厂商管理 + 模型路由」里接入的厂商与模型，会自动出现在用户端 `/models` 和网关 `GET /v1/models` 里，用户无需运营方逐个告知别名。**用户端只看到模型别名与统一品牌厂商名，不显示上游真实厂商编号。**品牌名统一维护在两处：`internal/branding.ProviderName`（Go 侧接口）与 `frontend-user/src/branding.js`（前端展示兜底），改品牌名只需改这两处。

- **用户端页面**：`GET /api/user/models`（需登录会话），返回 `{models:[{alias, model, provider, priority, kind, kind_label, kind_note, input_modalities, input_modality_labels, capability, capability_label, capability_note, endpoint, credits_per_call}], kinds:[...], modalities:[...]}`。**`provider` 已白标映射为 `Aiporto 智港`**：模型名做了 `alias` → 真实模型映射，厂商编号同样不向客户暴露，统一返回品牌别名；真实 `upstream_providers.code` 仅在运营后台 `/api/admin/*` 可见，供排障使用。
- **网关标准接口**：`GET /v1/models`（需客户 Key `sk-wb-`），返回 OpenAI 兼容的 `{"object":"list","data":[{"id":模型名,"owned_by":"Aiporto 智港","kind":"text","kind_label":"文本对话",...}]}`，可被 OpenAI SDK / Cursor / OpenClaw 等 **OpenAI 兼容**客户端用来拉取可选模型；附加的类型字段标准客户端会忽略。`owned_by` 与用户端 `provider` 取同一品牌常量（`internal/branding.ProviderName`）。Claude Code 不走这个接口。
- **功能性质**：由运营在后台「模型路由」按路由配置（`routing_rules.model_kind`，见 `migrations/011_model_kind.sql`），7 类代码与中文标签 / 能力说明的唯一真源在 `internal/modelkind`，后台选项与用户端展示共用同一份清单，前端不另写映射。**只影响展示、筛选与 auto 智能路由的目标选择，不参与鉴权与点数计费口径**；存量路由默认「文本对话」。`/models` 与 `/workbench` ②「可用模型」都显示类型徽标与能力说明；图片 / 视频等非对话类模型需运营先确认上游端点与网关协议兼容。

- **支持的输入模态**：由运营在后台「模型路由」逐模型多选（`routing_rules.input_modalities`，见 `migrations/012_input_modalities.sql`），4 类代码（文本 / 图片 / 音频 / 视频）与中文标签的唯一真源在 `internal/modality`。与「功能性质」正交：前者描述「吃得下哪些输入」，后者描述「主要干什么」；**两者都不参与鉴权与点数计费口径**，但输入模态决定 auto 智能路由能否选中该模型。存量路由默认「仅文本」，`/models` 与 `/workbench` ②「可用模型」都显示输入模态徽标。

- **能力类型与调用端点**：运营在「模型路由」按路由配置（`routing_rules.capability`，见 `migrations/014_capability_endpoints.sql`），唯一真源 `internal/capability`。列表每行带 `capability` / `capability_label` / `capability_note` / `endpoint`，说明网关内部切到哪个上游端点、以及客户端不用改 URL；非 chat 能力另带 `credits_per_call`。`chat` 走 `/v1/chat/completions` 按 token 倍率计费，`image_generation` 走 `/v1/images/generations`、`video_generation` 走 `/v1/contents/generations/tasks`（异步任务）按**次**扣固定点数，与 token 倍率无关。`/models` 的模型卡片会显示「网关端点」「客户端配置」与按次点数，前端不写死文案。生图 / 生视频路由不进 auto 候选池、不被定时拨测，见 `UI-README.md` §2.4、§2.4.1。

两处使用**完全相同的过滤口径**：路由启用、厂商 active、至少一把活跃密钥、且路由为全局或该租户专属——保证用户「看得到的」一定「调得通」。对话请求里 `model` 填模型名（网关内部叫别名），网关改写成真实模型名转发；同一模型名有多个上游通道时按优先级/权重自动分配，并支持故障转移。

**auto 智能路由（智能调度）**：列表里的 `auto` 是网关内置的虚拟别名，不是后台接入的一条路由。把 `model` 填成 `auto`，网关提取本次请求**所需的输入模态**（从 `messages[].content` 的块识别文本 / 图片 / 音频 / 视频），在**支持输入**能覆盖该集合的模型里，按**运营在后台选定的智能调度策略**打分选出最优的一个，**点数按实际切换到的模型计费**。可选 A「智能调度模型，基于「效果 + 速度」双维度智能匹配算力与模型组合」或 B「智能调度模型，基于「效果 + 费用」双维度智能匹配算力与模型组合」（默认 B）；效果与速度由网关**定时拨测实际通道**实测，不按模型名推断，运营无需逐条填分。实现落在 `internal/routing/auto.go` 与 `internal/routing/probe.go`，只改「交给 `Resolve` 的名字」，预扣 / 结算 / 用量日志链路零改动；账单的 `model_alias` 仍是 `auto`，`model_resolved` 是真实模型名，`X-Aiporto-Auto-Model` 响应头回显选中的别名。`kind_note` 会随当前策略给出对应说明，前端不写死文案。

- 这是**集合覆盖匹配**，不是按「类型」分组：这样才能区分「文本+图片」与「文本+图片+音频+视频」两档能力，也不会把带图请求送到只支持文本的便宜模型上。没有模型能覆盖所需模态时明确报错，不会静默降级。
- 对话端点只有 `/v1/chat/completions` 与 `/v1/messages`，目前只支持**文本**与**图片**输入：音频 / 视频输入需要上游端点与协议兼容，暂未开放（请求真的需要这类模态会返回 400 明确报错，不会静默回落）。生图 / 生视频在网关内部仍是另一套上游端点与按次计费（见上一条与 `UI-README.md` §2.4、§2.4.1），由模型名自动分派，不参与 auto，二者不要混淆。
- **后来新增模型会自动算入队列**：候选池完全数据驱动，运营在后台勾好新模型的「支持的输入模态」并在「套餐与价格」配好倍率，最迟一个路由缓存周期（`ROUTE_CACHE_TTL` 默认 5s）就会自动进入候选池、参与覆盖匹配，无需改代码或另建映射表；后台「模型路由」的 auto 状态卡片会把还没适配端点的模态标成「已入队 · 待端点适配」。补齐端点与协议后自动变为「已就绪」，届时把 `model` 填 `auto` 即可按新模型的实际倍率计费。
- 可用 `X-Aiporto-Kind` 请求头显式指定所需模态（如 `text,image`，兼容旧值 `vision`），网关不透传该头给上游。
- 故障转移切到更贵的模型时按实际命中模型扣点，因此 auto 是「尽量按策略选优」而非锁定某个模型。开关是 `.env` 的 `AUTO_ROUTE_ENABLED`（默认开启）；策略与定时拨测在后台「模型路由」页配置，保存后随路由缓存（默认 5s）生效，无需重启。该页候选池按当前策略排序并展示效果 / 速度 / 省钱 / 总分与拨测样本数。拨测请求不写用量日志、不扣客户点数、不进账本。详见 `UI-README.md` §2.3。

### 客户端接入：与 DeepSeek 官方一致

网关对外就是 OpenAI 兼容 API，客户端只需三项，和 DeepSeek 官方接入的填法完全同构：

| 配置项 | Aiporto 网关 | DeepSeek 官方 |
| --- | --- | --- |
| Base URL | `https://gw.aiporto.net/v1`（由 `PUBLIC_BASE_URL` 下发） | `https://api.deepseek.com` |
| API Key | `sk-wb-...` | `sk-...` |
| Model | 运营方配置的模型名，建议直接用 `deepseek-chat` 等厂商官方名 | `deepseek-chat` / `deepseek-reasoner` |

系统允许**别名与厂商真实模型名完全相同**，运营方在「简易设置 / 模型路由」里把别名直接设成厂商官方模型名即可（后台有「别名同真实模型」一键同步），客户端代码就与 DeepSeek 官方教程一致，只换地址与 Key。任何支持自定义 OpenAI 端点的 Agent 软件（Cursor、Cline、OpenClaw、Continue、Cherry Studio 等）都按这三项配置；`GET /v1/models` 可用于自动拉取模型名，其 `endpoint` / `capability` / `capability_note` 字段说明网关内部切到哪个上游端点、以及客户端无需改 URL。完整 curl / Python / Node.js 示例见用户端 `/docs`。

> **别把用户中心域名当网关域名**：`www.aiporto.net` 是用户站点（`user-ui`，只反代 `/api/` 到网关），`/v1/*` 会命中前端 SPA 的 `try_files` 兜底、返回 `index.html`（HTTP 200 `text/html`），客户端拿到 HTML 而不是 JSON，表现为「地址不通 / 解析失败」。网关域名是 **`gw.aiporto.net`**，不要给 `www` 站点补 `/v1` 反代来「修」这个现象。自检：`curl https://gw.aiporto.net/healthz` 应回 `ok`；`curl -H "Authorization: Bearer sk-wb-..." https://gw.aiporto.net/v1/models` 应回模型列表 JSON（无 Key 时 401 `unauthorized` 也说明域名正确）。

**CC Switch / Claude Code 的填法**：CC Switch 里选 Claude Code（Anthropic 协议）供应商时，Base URL 填 **`https://gw.aiporto.net`（不带 `/v1`）**——Claude Code 会自己拼 `/v1/messages`。Key 填 `sk-wb-...`，模型名填「可用模型」页显示的别名，不要填 `claude-*` 官方名。等价的手写配置见下方「Claude Code 直连网关」。

**CC Switch 的「上游格式」红线**：当接入方式为「模型映射」（Claude Desktop 用第三方模型必须选它，因 Claude Desktop 只认 `claude-sonnet-*` / `claude-opus-*` / `claude-haiku-*` 三档角色）时，CC Switch 会启动本地路由（`127.0.0.1:15721`）并按「上游格式」把请求转换后打到供应商。**绝不能选 `OpenAI Responses API`**——Aiporto 网关只有 `/v1/messages` 与 `/v1/chat/completions`，没有 `/v1/responses`，该路径会被 `/v1/*` 通配接住按 chat 格式误解析。应改选 `Anthropic Messages`（最贴合网关，路由只做模型映射）或 `OpenAI Chat Completions`；请求地址保持根地址 `https://gw.aiporto.net`，由路由自动拼路径。模型映射表至少填一行「实际请求模型」= 可用模型页的别名，留空会把 `claude-*` 原名透传导致 `404 no route for model`；`1M` 复选框不要勾。模型映射模式必须保持 CC Switch 运行、接入条显示「路由服务 运行中」，且切换后要完全退出重启 Claude Desktop。注意 Claude Desktop 与 Claude Code 在 CC Switch 里是两个独立入口，改其中一张卡不影响另一个。

**「改了地址还是连不上」的三步定位**：① 在 Claude Code 里跑 `/status`，看实际生效的 Base URL 与认证来源，若仍是旧地址或 `api.anthropic.com`，说明 CC Switch 的供应商没启用 / CLI 没重开 / 被 shell `export` 的旧变量覆盖；② 绕过 CC Switch 直接 `curl -sS -i -X POST https://gw.aiporto.net/v1/messages -H "Authorization: Bearer sk-wb-..." -H "anthropic-version: 2023-06-01" -H "content-type: application/json" -d '{"model":"别名","max_tokens":1,"messages":[{"role":"user","content":"."}]}'`（客户端 `/docs` 顶部速查卡片有可复制版本）；③ 按返回判断：401 = Key 没带对，404 `no route for model` = 模型名还是 `claude-*`，400 `InvalidSubscription` = 地址与 Key 都已正确、是运营方上游套餐到期需续费（续费前改任何客户端配置都不会好），返回 `{"id":"msg_..."}` 则说明网关正常、问题只在 CC Switch 填写。

**不是所有 agent 都不带 `/v1`**，取决于客户端说哪种协议、会自己拼哪一段路径（判断口诀：`你填的地址 + 客户端拼的路径` 必须正好等于网关的 `/v1/xxx`，不多不少）：

| 客户端类型 | 客户端会拼 | Base URL 填 | 最终请求 |
| --- | --- | --- | --- |
| Anthropic Messages 协议：Claude Code、CC Switch 的 Claude Code 供应商、Anthropic SDK 类 agent | `/v1/messages` | `https://gw.aiporto.net`（**不带**） | `POST /v1/messages` |
| OpenAI 兼容：Cursor、Cline、OpenClaw、Continue、Cherry Studio、OpenAI SDK / LangChain 等 | `/chat/completions`、`/models` | `https://gw.aiporto.net/v1`（**带**） | `POST /v1/chat/completions`、`GET /v1/models` |

网关只注册了 `/v1/*` 与少数精确路由，没有裸 `/chat/completions`：**OpenAI 兼容客户端漏掉 `/v1` 会真的 404**。反过来 Anthropic 客户端多带一个 `/v1` 会变成 `/v1/v1/messages`，被 `/v1/*` 通配接住走 chat 链路、按 OpenAI 格式解析 Anthropic 请求体（响应形状与上游路径都会错），不是干净的 404，排查时更绕。

**用户端可见性**：这两类地址不是只写在文档里。`GET /api/user/config` 是唯一真源，直接下发 `openai_base_url`（根 + `/v1`）与 `anthropic_base_url`（根，不带 `/v1`），前端不再自行拼 `/v1`；用户端 `/docs` 顶部「配置速查」卡片（tab 之外，始终可见）列出对照表、判断口诀、CC Switch 填法与「别填 www 域名」提示，`/workbench` ① 接入配置把两个地址分列且各自带复制按钮，并给两段可直接复制的配置块（OpenAI 兼容 `Agent 配置` 与 `ANTHROPIC_*`）。客户照着页面复制即可，不需要读运营文档。

**切到生图 / 生视频模型不用改地址**：Base URL 和 `POST /v1/chat/completions` 都保持上表那三项配置不变，只把 `model` 换成 `/models` 里标注「图片生成 / 视频生成」的别名。网关按模型名查出能力类型，在 token 预扣之前自动切到对应上游 URL（生图 `/images/generations`、生视频 `/contents/generations/tasks`），请求体里的 `messages` 会被补成 `prompt` / `content[]`（含图生图、图生视频的图片块），成功响应再包成对话格式：图片给 markdown 可直接渲染，视频任务给状态与任务 ID，原始响应完整放在 `aiporto_capability` 字段里。Claude Code 走 `/v1/messages` 时同理，响应包成 Anthropic `message` 形状。见 `UI-README.md` §2.4.1。

**视频任务轮询也在原地址上**：带 `X-Aiporto-Task-Id`（或 `?task_id=`）即查询任务，加 `X-Aiporto-Task-Action: delete` 取消，`action=list` 列任务；查询 / 列表 / 取消都不扣点。响应头 `X-Aiporto-Capability-Model` 回显实际选中的别名，用 `X-Aiporto-Model` 请求头或 `?model=` 带上它即可锁定同一条通道；`X-Aiporto-Capability` 回显切到的能力类型。

**也支持原生端点**（可选，不是必须改地址）：生图 `POST /v1/images/generations`，生视频 `POST /v1/contents/generations/tasks` 创建、轮询 `GET /v1/contents/generations/tasks/{id}`、`DELETE` 取消。`size` / `duration` / `resolution` 等原生参数可直接透传。创建成功按运营配置的**固定点数**扣一次，查询 / 列表 / 取消不扣点。官方套餐通道按 AFP 抵扣系数（图片按输入 / 输出图张数与像素档，视频按消耗 token × 分辨率 / 是否含视频输入的系数）计费，按量通道图片按元/张、视频按元/M token × `usage.completion_tokens`；两者都不是「按 token 倍率扣点」，因此与「套餐与价格」的 `model_pricing` 互不影响；详见 `UI-README.md` §2.4 与 `PRICING-STRATEGY.md` §10。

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

### API Key 全局页（领取 / 轮换 / 兜底创建）

所有 Key 操作统一在 `/keys` 页，「模型配置」页不再管理 Key：

| 动作 | 接口 | 说明 |
| --- | --- | --- |
| 列表 | `GET /api/user/keys` | Key 前缀、状态、本月用量、请求数、开通时间（无明文） |
| 查询待领取 | `GET /api/user/keys/claimable` | `{claimable, count}`，判断是否有一次性明文待领 |
| 领取 | `POST /api/user/keys/claim` | **不需要订单号**：从当前用户最新一笔 `paid` 且 `pending_credentials` 非空的订单取明文，取完立即清空 |
| 兜底创建 | `POST /api/user/keys` | 仅当账户一把 active Key 都没有时允许（后端上限 **1 把**），不再支持「最多 20 把」 |
| 轮换 | `POST /api/user/keys/rotate` | 停用同一租户下所有 active Key 后按当前生效套餐额度签发一把新 Key |

```bash
# 领取（无需订单号）
curl -X POST -H "Authorization: Bearer <用户会话令牌>" \
  https://www.aiporto.net/api/user/keys/claim

# 兜底创建（name 可选；已有 Key 会返回 409）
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

成功后返回 `api_key_plaintext`（只返回这一次），服务端只存 HMAC 摘要，无法找回旧明文。轮换会一并清空未领取的旧凭据，避免领到已失效的 Key；不影响套餐、额度与账单。兼容存量订单仍可走 `POST /api/user/orders/{no}/credentials`，但订单详情页已不再调用它。鉴权缓存前缀为 `gw:auth:v4:`，旧 v3 缓存不会命中，轮换后无需手工清缓存。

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

确认后系统会自动开通套餐与 API Key（仅首次购买发新 Key），用户订单页状态自动更新；用量与账单通过用户中心登录态查看。订单列表会显示「首次购买 / 升级补差价 / 降级 · 下周期生效」类型。对 `order_kind='upgrade'` 与 `'downgrade'` 的套餐变更单，确认对公转账走的是同一套「唯一套餐」逻辑（沿用原 Key、不发新凭据、降级 0 元）；`user-orders/{id}/reissue` 补发密钥接口对这两类单返回 409，请让用户在「API Key」页自助轮换 Key。

## 五、安全说明

- 密码用 bcrypt 存储；会话令牌、API Key 及运营侧控制台令牌都只存 HMAC 摘要，明文只返回一次。用户中心接口从登录会话推导 `tenant_id`，不接受前端传入租户参数。
- 邮箱验证码只存 HMAC 摘要，5 分钟有效，最多 5 次尝试。
- 支付回调验签 + 金额比对 + 订单号幂等，重复回调不会重复开通；原始回调留痕在 `payments.raw_notify`。
- 领取密钥的接口（全局 `POST /api/user/keys/claim`，以及兼容存量订单的按订单号领取）用行锁，防止并发重复领取；领取后明文临时字段立即清空。一个账户只保留一把 active Key，套餐变更不新增凭据。
- 私钥（支付宝/微信）在 `.env` 里只以 base64(PEM) 形式存在，绝不写进代码或前端。
