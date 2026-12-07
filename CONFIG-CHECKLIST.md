# 配置清单（需要你填写，模板里没有真实值）

按下面顺序填。**任何一项都不要照抄示例值**；示例只是说明格式。

## 1. 项目根目录的 `.env`

从 `.env.example` 复制：`cp .env.example .env`，然后 `chmod 600 .env`，再用文本编辑器打开。

| 配置项 | 谁提供 | 怎么获得 / 填写说明 | 不填会怎样 |
| --- | --- | --- | --- |
| `POSTGRES_DB` | 你定 | 生产 Compose 用的数据库名 | compose 启动失败 |
| `POSTGRES_USER` | 你定 | 数据库用户 | 同上 |
| `POSTGRES_PASSWORD` | 你定 | 数据库密码 | 同上 |
| `DATABASE_URL` | 本地运行时才需要 | 格式 `postgres://用户:密码@地址:端口/库名?sslmode=disable`。**容器里由 Compose 自动改写为服务名**，不用你填容器版连接串 | 本地启动网关失败 |
| `REDIS_ADDR` | 你自己的 Redis | 本地默认 `127.0.0.1:6379`；容器里由 Compose 覆盖 | 用默认值即可 |
| `REDIS_PASSWORD` | 你自己的 Redis | 没设密码就留空 | 留空即可 |
| `API_KEY_PEPPER_B64` | 你生成 | 执行 `openssl rand -base64 32`，整段贴进来。**必须离线备份**，丢失会让全部客户 key 失效 | 网关启动失败 |
| `UPSTREAM_MASTER_KEY_B64` | 你生成 | 再执行一次 `openssl rand -base64 32`。**必须离线备份**，丢失会让全部上游 key 无法解密 | 网关启动失败 |
| `ADMIN_USER` | 你定 | 运营后台登录账号 | 后台接口返回 503 |
| `ADMIN_PASSWORD` | 你定 | 后台登录第一步密码 | 同上 |
| `ADMIN_TOTP_SECRET` | 你生成 | 执行 `openssl rand -base64 20 \| tr -d '\n' \| base32 \| tr -d '='`；把输出填进来，同时录入验证器 App。留空则后台拒绝所有业务请求 | 后台无法完成第二步登录 |
| `ALERT_LOW_BALANCE_THRESHOLD` | 你定 | 余额告警阈值，与充值金额同单位。不填默认 100 | 用默认值 |
| `UPSTREAM_HEADER_TIMEOUT` | 一般不用改 | 等待上游响应头的时长，代码默认 `120s`。网关已自动把非流式请求桥接成上游流式并聚合回 JSON，reasoning 模型不会再因此超时 | **重点检查**：`.env` 里残留 `15s` 旧值会「覆盖」代码默认值，导致非流式 502。删除该行或改成 `120s`，再 `docker compose up -d --force-recreate` |
| `METERING_BATCH_SIZE` / `METERING_FLUSH_INTERVAL` | 一般不用改 | 用量落库批量大小与最大等待 | 用默认值 |
| `PRICING_FALLBACK_MULTIPLIER` | 一般不用改 | **漏配价格模型的兜底倍率下限**，默认 `80`（≈ 生产价格 P95；旧口径 8、更早 20 会让漏配模型一次预扣 8 万点）。生效值 = max(该值, 价格表当前最大倍率)：价格表未导入时生效 80，导入后自动抬到全表最贵（当前约 170），防亏不变；必须是有限正数（≤1000），改后重启网关生效 | 用默认值 80，漏配价格也不会免费 / 成本记 0；真正的防线是 `apply-pricing.sh --verify` ① 清零漏配 |
| `PRICING_BASE_COST_PER_1M` | 一般不用改 | 每点成本上界（元/百万点），默认 `0.8`（售价 1 元/百万点 × 80%）；同时是旧单倍率 `W/0.8` 的固定基准，兜底成本快照 = 生效倍率 × 该值 | 用默认值 0.8 |
| `PRICING_CUSTOMER_COEFFICIENT` | 一般不用改 | **对外定价系数 k**，默认 `0.9`：客户价 = 官方按量原价 × k，输入 / 输出倍率分别按 `k × 单价` 生成。只在后台「建议倍率」与 `apply-pricing.sh` 回填时生效，网关扣点读 `model_pricing` 实际两列。改值后必须重启网关并重新跑 `bash scripts/apply-pricing.sh --apply --pricing-only` 回填，否则建议值与实际扣点漂移 | 用默认值 0.9（比官方按量价便宜 10%） |

> `.env` 的值不要加引号，不要在行尾写 `#` 注释，否则程序会按原样读取。

## 2. 种子命令的额外变量（不属于 .env）

| 变量 | 谁提供 | 说明 |
| --- | --- | --- |
| `SEED_UPSTREAM_KEY_PLAIN` | 上游模型厂商 | 厂商控制台里创建的真实 API key。只在执行 `cmd/seed` 时通过环境变量传入，用完从 shell 里 unset。**不要在代码、文档或聊天里粘贴真实值** |

## 3. 数据库迁移（已有数据库时必须手动执行）

全新安装（`docker compose up -d` 且数据卷为空）时三个 SQL 会自动执行，可跳过本节。

已经跑过上一轮 MVP、数据卷里有数据时，执行三个迁移（`003` 新增 `audit_logs`、TOTP 防重放表，并补上 `api_keys.revoked_at`）：

```bash
for f in 001_mvp.sql 002_console.sql 003_audit_2fa.sql; do
  psql "$DATABASE_URL" -f "migrations/$f"
done
```

容器版命令见 `DEPLOYMENT.md` 第 6 节。看到所有语句执行完、没有 ERROR 即可；这些脚本只新增表/列/索引，不改动已有数据。

后续版本用 `bash scripts/update.sh` 自动补跑迁移。其中 `006_credits.sql` 加点数倍率/额度，`007_upgrade_merge.sql` 给 `orders` 加 `order_kind` 与 `upgrade_meta`（升级补差价快照），`008_billing_period.sql` 给 `subscriptions` 加 `period_start`（计费周期锚点），`009_downgrade.sql` 给 `subscriptions` 加 `pending_plan_id` / `pending_effective_at` 并把 `order_kind` 放宽到 `purchase` / `upgrade` / `downgrade`，`010_split_multiplier.sql` 给 `model_pricing` 加 `input_multiplier` / `output_multiplier`、给 `usage_logs` 加两个倍率快照并重建 `v_usage_cost` / `v_tenant_balance`——**007 / 008 / 009 / 010 都只做幂等 DDL，不含业务数据、不回填存量**（回填 `period_start` 会把存量用户当月已用点数清零；010 两列保持 NULL 才能让网关先按旧口径运行，回填由显式脚本完成）；存量「多套餐 / 多把 Key」合并必须显式跑 `bash scripts/fix-upgrade-merge.sh`，不要写进迁移。

## 4. 需要你录入的业务数据（没有预置假数据）

| 数据 | 在哪里填 | 说明 |
| --- | --- | --- |
| 套餐 + 模型价格/倍率（推荐一次完成） | 服务器执行 `bash scripts/apply-pricing.sh` | 先不带参数预演，再 `--apply`：按 `PRICING-CONFIG.csv` 一次幂等写入 63 行生产价格 + 三档套餐（¥50 / ¥300 / ¥1,000），并**按官方按量原价 × k（默认 0.9）生成输入 / 输出倍率**、保留旧单倍率作兜底；自动跑验收自检。`--verify` 可只读复核（⑥ 倍率下限：只拦调低、允许按量通道手工调高；⑦ 按量通道中仍会亏本的待办清单，调够倍率后自动消失；⑧ 未回填行数）。默认跳过 8 行方舟测算与 `qwen-deep-research`，已有 active 订阅时拒绝原地改月费。**前提：`010_split_multiplier.sql` 已执行**，脚本会断言三列存在。详见 `PRICING-SETUP.md` §0.1 / §4 方式三 |
| 套餐 | 运营后台 →「套餐与价格」 | 先建套餐，创建租户时填它的 code。「每月/每日 token 额度」字段的语义是**点数额度**；网关按「已用 + 本次请求预扣 > 上限」拦截，不是等额度用尽才 429，剩余不够一次请求时也会拒 |
| 模型价格 + 点数倍率 | 运营后台 →「套餐与价格」 | 模型名必须与 `usage_logs.model_resolved` 完全一致；**漏配不会免费也不会亏本**，会按兜底倍率（默认 80 起，导入价格表后自动抬到三类倍率最大值）扣点，但客户点数消耗很快，务必按 `PRICING-CONFIG.csv` 补齐。客户价填 `input_multiplier` / `output_multiplier`（= 官方按量单价 × k，必须成对），旧单倍率按 W/0.8 保留作兜底；「一键采用全部建议倍率」按同一口径（6 位小数）折算。也可用页面下方「模型路由 · 参考价提取」的**一键提取各模型价格**补齐漏配（只写未配置的模型，已配置不覆盖）。**页面会标出落在按量端点的路由并提示手工调倍率，系统不自动改价**。详见 `PRICING-SETUP.md` §0.1 / §4 方式一 |
| 租户 + API key | 运营后台 →「租户与 key」→ 创建租户 | 明文只显示一次，立刻复制保存；`cw-` 控制台令牌仅用于运营侧遗留 `/console` |
| 额度 | 运营后台 →「套餐与价格」/「租户与 key」→ 设置额度 | 四个维度（月点数 / 当日点数 / RPM / 并发）**全部账户级**，真源是当前生效套餐 `plans`；`api_keys` 上的三列只是开通快照、不参与鉴权，改套餐即生效，同一账户所有 Key 共用一份额度 |
| 充值 | 运营后台 →「账本流水」→ 手动充值 | 按真实收款填写，流水号用于防重复 |
| 上游 provider 与 key | `cmd/seed` 或自行录入 | 明文只作为环境变量传入，库里只存密文 |
| 通道 Base URL / 真实模型名 | 运营后台 →「简易设置」 | 按量计费端点与订阅套餐端点**不能混用模型名**：套餐端点（`/api/plan/v3` / `/api/coding/v3`）只接受套餐清单内的名称，「真实模型」留空会被拒绝保存；把 `deepseek-flash` 这类按量别名填进去会得到 404 `UnsupportedModel` / `does not support the agent plan feature`。改了真实模型名后必须在「套餐与价格」按新名字补倍率并跑 `bash scripts/apply-pricing.sh --verify` ①（漏配走兜底倍率、用户点数暴涨）。官方明确订阅套餐文本生成模型不可用于对外 API 调用，生产建议用按量端点；详见 `SERVER-INSTALL.md` 排障表 |
| 存量「多套餐 / 多把 Key」合并 | 服务器执行 `bash scripts/fix-upgrade-merge.sh` | 新口径上线后**显式执行一次**：默认只读预演（列出将被停用的 Key），`--apply` 单事务把订阅只升不降至已付最高档、**只保留最早一把 active Key**、停用其余、清空混着废 Key 的未领取明文；`--verify` 验收。不改订单金额/状态、不退款、不动 Redis 用量、不回填 `period_start`。被清掉明文的用户到 `/keys` 轮换即可。详见 `PRICING-SETUP.md` §9 |
| 存量「遗留套餐」对齐 | 服务器执行 `bash scripts/fix-legacy-plans.sh` | 后台重建过 `plans` 表才需要。老订阅指向 `price_per_month=0` 的旧套餐会导致「升级补差价抵扣恒为 ¥0」、额度仍是旧口径 50 万点（配合兜底倍率约 170 任何请求都 429）。先只读预演看「建议档」，再 `bash scripts/fix-legacy-plans.sh --to <code> --apply`（目标档涉及用户权益，脚本不擅自决定），`--verify` 验收。不改订单、不退款、不回填 `period_start`、不动 Redis。迁移后按真实模型名补倍率并复查 `apply-pricing.sh --verify` ①。详见 `PRICING-SETUP.md` §10 |

## 5. 浏览器里需要填的（不写入代码）

| 位置 | 填什么 |
| --- | --- |
| `/admin` 页面顶部 | 第一步填 `ADMIN_USER` / `ADMIN_PASSWORD`，第二步填验证器里的 6 位动态码。会话只放 sessionStorage，关闭标签页失效 |
| `admin` 域 `/console` 页面顶部 | 运营方内部核对用的 `cw-` 控制台令牌；注册用户从 `www` 用户中心登录，不需要这个令牌 |

不要在公用电脑上保存这些值。

## 6. 上游地址

`cmd/seed` 的 `-provider-base-url` 填厂商的 origin（只到域名，不带 `/v1`），因为客户端请求路径会原样拼接。具体地址以厂商官方文档为准，本清单不提供示例域名。
