# Aiporto Workbench

**品牌：Aiporto｜智港　·　万模入港，统一调度**

多租户大模型 API 网关。包含数据面网关、运营后台、客户控制台与生产部署编排。

> **要安装到阿里云服务器？** 直接看 **[ALIYUN-DEPLOY.md](ALIYUN-DEPLOY.md)** —— 按阿里云控制台的实际操作写的，含最容易漏的「安全组放行端口」，一条命令装完全套。
>
> **其他服务器 / 想了解全部方式？** 看 **[INSTALL.md](INSTALL.md)** —— 三种安装方式，以及装完必做的四件事。
> - **方式一（推荐）**：工作区根目录的 `aiporto-install.sh`，传一个文件、跑一条命令，全程不用 GitHub
> - 方式二：终端 `git clone` + 一键脚本
> - 方式三：宝塔网页上传 ZIP
> - 纯命令行细节 → `SERVER-INSTALL.md`；宝塔网页细节 → `BAOTA-INSTALL.md` / `宝塔面板安装手册.docx`
>
> 装好之后**运行不依赖 GitHub**：镜像本地编译、数据在本地 Docker 卷。GitHub 只用于更新代码。
> 想重新生成离线安装包：在项目目录跑 `bash scripts/build-offline.sh`。
>
> 发布到 GitHub 与日常更新看 `GITHUB-UPDATE.md`，部署细节看 `DEPLOYMENT.md`，设计看上级目录的 `Aiporto-Workbench-Design.md`。

## 本项目实现什么

**网关数据面**
1. 客户 key 鉴权：只接受 `sk-wb-` 前缀，数据库中只存 HMAC-SHA256 摘要，比对摘要不比对明文。
2. 额度校验：Redis Lua 原子预扣，请求结束后按真实用量校正；RPM、并发数、单日 token 三重限制，超限返回 429 + `Retry-After`。
3. 上游路由：按模型别名映射 provider 与真实模型；同一模型多个上游 key 做加权轮询；失败最多重试一次，已产生部分输出的流式请求禁止重试。
4. 流式透传：SSE 全链路不缓冲，逐块 Flush；优先读上游 `usage` 字段，缺失时本地估算 prompt/completion tokens。
5. 用量落库：`usage_logs` 异步批量写入，入队非阻塞，不增加请求延迟。
6. 每 key 限流：见第 2 项。

**运营后台 `/admin`**：租户与 key、**简易设置（CC Switch 风格单页通道配置）**、厂商管理与模型路由（高级设置，仍保留）、套餐与价格、用量看板、账本与手动充值、三类异常告警；密码 + TOTP 双因素登录，所有写操作进 `audit_logs`。
> 推荐用「简易设置」页配置上游：一条通道 = 模型别名 + Base URL + API Key + 真实模型，同一别名点「切换」即可一键更换生效通道。原有「厂商管理」「模型路由」两页继续保留，数据互通。API Key 经 AES-256-GCM 加密入库，页面只显示掩码、无法再次查看明文——无需再用 seed 命令写入上游 key。seed 命令仍可用于快速初始化演示数据。
**双协议入口**：除 OpenAI 兼容的 `/v1/chat/completions` 与 `/v1/models`，网关还原生提供 `/v1/messages`，Claude Code 可直接把 `ANTHROPIC_BASE_URL` 指向网关、用同一把客户 Key，无需本地协议转换代理；上游为 Anthropic 原生时纯透传，上游为 OpenAI 兼容时自动双向转换（含 SSE 流式与工具调用）。见 `UI-README.md`。
**运营侧遗留控制台 `/console`**：挂在 `admin.aiporto.net`，使用 `cw-` 令牌查看单租户用量与账单，仅供运营方内部使用，不作为注册用户的入口。
**用户端 `www.aiporto.net`（B 方案）**：邮箱注册与验证、密码登录、套餐浏览、支付宝/微信/对公转账下单、支付回调自动开通套餐与 API Key。**一个账户只有一个生效套餐、一把 API Key**：升级按「新套餐全价 − 旧套餐剩余价值抵扣」补差价、降级 0 元下周期生效，两者都沿用原 Key；订单只是购买记录，Key 统一在「API Key」页领取 / 轮换。登录后主导航 5 个入口：模型配置、套餐、额度用量、API Key、用量账单；订单、可用模型、接入指南、个人资料收进用户菜单。四个维度额度（月点数 / 当日点数 / RPM / 并发）全部账户级，所有 Key 共用一份。完整手册见 `USER-PORTAL.md`。
**生产配套**：Docker Compose 全套编排、健康检查、日志轮转、备份/恢复/演练脚本、Prometheus 指标与告警、200 并发 SSE 压测工具、20 条上线验收清单。

明确不做：多区域部署。（用户自助注册与支付渠道已实现，见 `USER-PORTAL.md`、`PAYMENT-SETUP.md`、`SMTP-SETUP.md`。）

## 计费：点数制（多厂商不同价如何不串账）

套餐卖的是**点数**，不是原始 token。每次调用：

```
扣点 = (输入 token + 输出 token) × 该真实模型的点数倍率
```

- 倍率在后台「套餐与价格 → 模型价格」按**真实模型名**配置，公式为 `m = max(1.25 × 输入单价, 输出单价) ÷ PRICING_BASE_COST_PER_1M`（默认基准 0.8）。页面「建议倍率」按同一口径算出，可安全一键采用；完整配置表见 `PRICING-CONFIG.csv` 与 `PRICING-STRATEGY.md`。
- **未配价格兜底（防亏）**：路由已放行但价格表没有该真实模型名时（含倍率填 0），网关自动按 `max(80, 全表最大倍率)` 倍扣点、按 `倍率 × 0.8` 元/百万 token 记成本，**不会免费、也不会把成本记 0**。可用 `.env` 的 `PRICING_FALLBACK_MULTIPLIER` / `PRICING_BASE_COST_PER_1M` 调整，改后重启生效。新口径下兜底倍率为 80（旧口径为 8；更早的 20 会让漏配模型一次预扣 8 万点）；健康态下兜底根本不触发，仍应尽快补齐价格。
- **月度点数是硬闸**：网关在 Redis 里按租户 + 计费周期原子预扣/校正，用尽直接返回 `429 quota exceeded: monthly_credits`，周期结束自动重置（存量套餐次月 1 号、新购 / 升级套餐从支付日起算整月，见 `migrations/008_billing_period.sql`）；每日点数同理（按 key + 日期）。RPM、并发仍是原有三项限流。
- **价格快照**：`usage_logs` 写入调用当时的倍率与输入/输出单价，`v_usage_cost` 优先用快照算费用；之后改价或改倍率都**不会重算历史账单**。
- 余额 = 充值/退款/调整 − 已计量费用，只用于展示与告警，不拦调用；真正拦调用的是点数硬闸。

因此 DeepSeek、火山方舟、阿里等单价差几倍的模型共用一个套餐也不会跑飞：贵模型扣点快，用满即止，亏损侧有上限。

**推荐定价与全量倍率表**：见 `PRICING-STRATEGY.md`（v4，含 DeepSeek / 火山方舟 / 阿里云百炼共 72 行价格）与可直接导入的 `PRICING-CONFIG.csv`。核心口径：

| 项 | 值 |
| --- | --- |
| 每点成本上界 | 0.8 元 / 百万点 |
| 每点售价 | 1 元 / 百万点（毛利率 20%） |
| 三档套餐 | ¥50 / ¥300 / ¥1,000（5,000 万 / 3 亿 / 10 亿点） |
| 基准模型 `deepseek-flash` | 输入 2.00 / 输出 8.00 / 倍率 10.0000 |
| 未配价格兜底 | 80 倍起，导入价格表后自动抬到全表最大倍率（当前约 170） |

> 旧的「3:1 混合价 + ¥19.9 / ¥119 / ¥399」方案在 Agent 高输出占比下会亏本，已废弃，不要照旧文档填。

**升级注意**：`plans.monthly_token_limit` / `api_keys.daily_token_limit` 列名沿用不变（兼容已售套餐与订阅），但语义已变为「点数」。旧套餐数值不变，升级前的用量按 1 倍计入点数。升级脚本会把已计量用量补齐到新的 Redis 点数计数（只初始化缺失键，不覆盖现有计数），因此月中升级也不会重新放开当月额度。升级后请到后台核对一次额度与月费，并按 `PRICING-CONFIG.csv` 给每个真实模型补一行价格 + 倍率（没配价格的模型会自动走兜底倍率，不亏本但扣点很贵）。

## 目录结构

```
aiporto/
├── cmd/
│   ├── gateway/main.go          # 数据面服务入口
│   └── seed/main.go             # 一次性种子：租户/key/上游/路由（明文 key 只打印一次）
├── internal/
│   ├── config/config.go         # 环境变量与 .env 读取
│   ├── store/store.go           # Postgres 连接池 + Redis 客户端
│   ├── util/util.go             # UUID、HMAC、AES-GCM、token 估算
│   ├── auth/auth.go             # 客户 key 鉴权（Redis 缓存 + DB 回源）
│   ├── quota/quota.go           # Redis Lua 原子预扣 / 校正
│   ├── routing/routing.go       # 模型路由、加权轮询、密钥解密
│   ├── metering/metering.go     # 非阻塞队列 + CopyFrom 批量落库
│   ├── proxy/proxy.go           # 转发、SSE 透传、重试、token 统计
│   └── server/server.go         # chi 路由、健康检查
│   ├── consoleapi/              # 管理后台 + 控制台 API、双因素、审计
│   ├── userapi/                 # B 方案：注册/登录/订单/支付回调/自动开通
│   ├── mailer/                  # SMTP 验证码邮件（标准库）
│   ├── payment/                 # 支付宝 RSA2 / 微信 v3 / 对公转账
│   └── metrics/                 # /metrics 监控指标
├── frontend/                    # React 后台 + 控制台（Vite）
├── frontend-user/               # React 用户端网站（Vite，独立端口 8082）
├── migrations/                  # 001 网关 / 002 控制台 / 003 审计+双因素 / 004 用户端
├── monitoring/                  # Prometheus 抓取与告警规则
├── scripts/                     # update.sh 一键升级、snapshot.sh 全量快照、migrate.sh 一键迁移、备份/恢复/压测
├── docker-compose.yaml          # 本地开发：Postgres + Redis
├── docker-compose.prod.yaml     # 生产：全套六个服务
├── .env.example                 # 配置项模板（无真实值）
├── SERVER-INSTALL.md            # ★ 服务器安装手册（新手走这份）
├── DEPLOYMENT.md                # 生产部署细节
├── UI-README.md                 # 两个界面的路由与接口清单
├── USER-PORTAL.md               # ★ 用户端部署与购买流程（B 方案）
├── PAYMENT-SETUP.md             # 支付宝/微信申请与密钥配置
├── SMTP-SETUP.md                # 邮件验证码配置
├── CONFIG-CHECKLIST.md          # 需要你填写的配置清单
├── MIGRATION.md                 # ★ 换服务器迁移 / 全量快照与恢复
├── SECURITY.md / BACKUP-RESTORE.md / MONITORING.md / LOADTEST.md / ACCEPTANCE.md
└── TESTING.md                   # 网关 8 个必测场景
```

## 本地开发启动

下面是"本机已装 Go 和 Docker"时的开发流程。**服务器部署不要用这一节**，走 `SERVER-INSTALL.md`。

```bash
cd aiporto

# 1. 启动依赖（Postgres 16 + Redis 7；迁移 SQL 会在 Postgres 首次启动时自动执行）
docker compose up -d

# 2. 准备配置：复制模板并填入自己的值
cp .env.example .env
# 至少需要填：DATABASE_URL、REDIS_ADDR、API_KEY_PEPPER_B64、UPSTREAM_MASTER_KEY_B64
# 两个 32 字节密钥可用：openssl rand -base64 32

# 3. 拉取依赖并生成 go.sum
go mod tidy

# 4. 初始化演示数据（上游 key 明文通过环境变量传入）
export SEED_UPSTREAM_KEY_PLAIN='替换为上游厂商给你的 key'
go run ./cmd/seed \
  -tenant-id t_demo \
  -tenant-name "Demo" \
  -provider-code deepseek \
  -provider-base-url https://api.deepseek.com \
  -model-alias demo-model \
  -model deepseek-chat \
  -rpm 60 -concurrency 4 -daily-tokens 1000000 -weight 1
# 终端会打印 CUSTOMER_KEY_PLAINTEXT=sk-wb-...，只此一次，请立即保存

# 5. 启动网关（必须在项目根目录执行，程序会读取当前目录的 .env）
go run ./cmd/gateway

# 6. 验证
curl -s http://127.0.0.1:8080/healthz
curl -s http://127.0.0.1:8080/readyz
```

## .env 配置项说明

所有值均为占位符，模板中不包含真实凭据。

| 配置项 | 是否必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `GATEWAY_LISTEN_ADDR` | 否 | `:8080` | 网关监听地址 |
| `DATABASE_URL` | **是** | 无 | PostgreSQL 连接串，`postgres://用户:密码@主机:端口/库名?sslmode=disable` |
| `REDIS_ADDR` | 否 | `127.0.0.1:6379` | Redis 地址 |
| `REDIS_PASSWORD` | 否 | 空 | Redis 密码 |
| `REDIS_DB` | 否 | `0` | Redis 库号 |
| `API_KEY_PEPPER_B64` | **是** | 无 | 客户 key HMAC 用的 pepper，32 字节 base64。轮换会导致全部客户 key 失效 |
| `UPSTREAM_MASTER_KEY_B64` | **是** | 无 | 上游 key AES-256-GCM 主密钥，32 字节 base64。轮换需重新写入全部上游 key |
| `UPSTREAM_TIMEOUT` | 否 | `10m` | 预留项；当前代码不设整体超时以免切断 SSE，由响应头超时与 request context 控制 |
| `UPSTREAM_HEADER_TIMEOUT` | 否 | `120s` | 等待上游响应头的超时。网关已自动把非流式请求桥接成上游流式并聚合回标准 JSON，推理型模型不会再因此 502；`.env` 里残留 `15s` 旧值会覆盖代码默认值，需删除/改值后 `up -d --force-recreate` |
| `METERING_BATCH_SIZE` | 否 | `200` | 批量落库行数阈值 |
| `METERING_FLUSH_INTERVAL` | 否 | `1s` | 批量落库最大等待时间 |
| `AUTH_CACHE_TTL` | 否 | `60s` | 鉴权结果在 Redis 的缓存时间 |
| `ROUTE_CACHE_TTL` | 否 | `5s` | 路由表在进程内的缓存时间 |
| `LOG_LEVEL` | 否 | `info` | 预留项 |

种子命令还会读取一个**不属于 .env** 的变量：`SEED_UPSTREAM_KEY_PLAIN`，仅在初始化时用于加密写入，命令结束后无需保留。

## 调用示例

```bash
curl -N -X POST http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-wb-替换为种子命令打印的key" \
  -H "Content-Type: application/json" \
  -d '{"model":"demo-model","stream":true,"max_tokens":128,"messages":[{"role":"user","content":"你好"}]}'
```

`model` 传的是 `routing_rules.model_alias`；网关会改写成 `model` 真实名再转发。`provider-base-url` 填 origin，不要带 `/v1`，因为客户端路径会原样拼接。

## 关键实现说明

- **鉴权**：`sk-wb-` 前缀 + HMAC-SHA256(pepper, 明文)。Redis 缓存 `gw:auth:<hash>`，未命中才查 `api_keys`。日志与错误响应中从不出现 key 明文。
- **额度**：三个 Lua 脚本动作在一个原子脚本里完成。并发用 ZSET（request_id 为 member，1 小时自动清理），因此进程崩溃也不会永久占用并发额度。预扣量 = 输入 token 估算 + `max_tokens`（上限 4096），流结束后 `Settle` 用真实用量校正。
- **重试**：只在上游返回 5xx 且尚未向客户端写出任何字节时重试一次；SSE 一旦写出第一块就锁定当前上游。
- **SSE**：响应头立即回写，每次 Write 后调用 Flush；禁用 gzip 与 Transport 缓冲。上游 `usage` 缺失时用 `choices[].delta.content` 文本估算。
- **落库**：`Reporter.Enqueue` 用非阻塞 channel，队列满则丢弃并计数；后台 worker 用 `pgx.CopyFrom` 批量写，服务退出时 drain。
- **限制**：token 估算为启发式（字符数/2），生产环境应替换为对应模型的 tokenizer；`cost_amount` 恒为 0，计费不在 MVP 范围。

## 自测

见 `TESTING.md`，包含 8 个必须验证的场景与预期结果。
