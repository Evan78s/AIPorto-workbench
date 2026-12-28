# Aiporto 智港｜套餐与模型价格配置手册

> **版本**：v4（点数口径 1 元 = 100 万点；新增 §0.1 输入 / 输出分开计费与客户价系数 k）　**日期**：2026-12-07　**适用代码**：含 `migrations/010_split_multiplier.sql` 的版本及之后
> **价格核对日期**：2026-12-03
> **配套文件**：`PRICING-CONFIG.csv`（80 行配置清单）、`PRICING-STRATEGY.md`（完整定价推导与风险分析）

这是一份**照着填就能用**的执行手册，不再重复价格推导。先建套餐，再配模型价格，最后核对路由并验收。

> **最快路径**（服务器项目根目录）：`bash scripts/apply-pricing.sh` 预演 → `bash scripts/apply-pricing.sh --apply` 一次写入 78 行价格倍率 + 三档套餐 → 自动跑验收自检。详见 §4 方式三。下文 §2/§3 的后台手工填写、§4 方式一/二/四为备选或分步操作。

---

## 0. 一页结论

### 三档套餐

| 建议 code | 名称 | 月点数 | 日点数（月÷20，自动） | RPM | 并发 | 月费 |
|---|---|---:|---:|---:|---:|---:|
| `starter` | 入门版 | 50,000,000 | 2,500,000 | 30 | 2 | **¥50** |
| `standard` | 标准版 | 300,000,000 | 15,000,000 | 60 | 4 | **¥300** |
| `pro` | 专业版 | 1,000,000,000 | 50,000,000 | 120 | 8 | **¥1,000** |

> **日点数不再手填**：等于月点数 ÷ 20（后台只读展示、后端派生、存量由 `migrations/015_daily_limit_derived.sql` 对齐）。单日最多消耗月额度的 5%，20 天用完月额度是设计上限。

> 点数是内部计量单位，用户没有直观概念，前端已把限额换算成「≈ N 次典型对话」（每次约 20,000 点、约 ¥0.02）。三档月额度对应约 2,500 / 15,000 / 50,000 次对话，数值按统一 **1 元 = 100 万点**推导；额度与倍率同步 ×10，客户实际可用量与花费不变，档位与月费同比例，并非虚高。

### 模型价格（v7 分开计费）

- 价格表填**上游按量成本原价**，单位**元 / 百万 token**；利润来自套餐售价与通道价差。
- **客户价 = 官方按量原价 × k**，`k` 默认 `0.9`（`.env` 的 `PRICING_CUSTOMER_COEFFICIENT`）。
  输入 / 输出各一个倍率：`m_in = k × 输入单价`、`m_out = k × 输出单价`，
  扣点 = `输入 token × m_in + 输出 token × m_out`。
  例：deepseek-flash 官方 2 / 8 → `1.800000 / 7.200000`。
- 旧单倍率 `credit_multiplier = max(1.25 × 输入单价, 输出单价) ÷ 0.8` **保留**，
  只在新两列任一为 NULL 时兜底，也是回滚开关；迁移不回填、删除价格也不受影响。
- 价格表按**真实模型名**匹配，不是客户看到的 alias。
- 未配价格的模型不会免费：自动按 `max(80, 三类倍率最大值)` 扣点，并按 `倍率 × 0.8 元/百万 token` 记成本。

---

## 0.1 v7 分开计费：上线顺序与按量通道提醒

**为什么改**：旧口径把输入 token 也按「最贵的输出价」扣点，Agent 场景输入占 80%–90%，
客户实际被多收约 3 倍，表现为「¥150 套餐用得飞快」。分开计费后客户价直接对齐官方按量原价 × k。

**毛利结构（k=0.9）**：

| 上游通道 | 实际成本 | 客户价 | 毛利 |
|---|---|---|---|
| Agent / Coding Plan 订阅套餐（AFP 折算） | 约为官方按量价的 3%–8% | 官方价 × 0.9 | **约 93%** |
| 按量计费端点（`/api/v3`、厂商官方） | 官方按量价 × 1（缓存创建时输入 ×1.25） | 官方价 × 0.9 | **约 −10%，会亏** |

所以**系统只提示、不自动改价**：

- 后台「套餐与价格 → 模型路由 · 参考价提取」对存在按量端点的启用路由显示红色提醒，
  并列出 `channel_kind = payg / mixed`；`GET /admin/pricing/route-models` 返回 `channel_warning`。
- `bash scripts/apply-pricing.sh --verify` 的 **⑦** 列出「按量通道中倍率仍低于不亏下限」的模型（应为空的待办清单）；
  **⑥** 检查两列成对、为正、且**不低于** `原价 × k`（只拦调低，调高是合法手工价）；**⑧** 显示仍为旧口径（NULL）的行数。
- 运营需手工把该模型的输入 / 输出倍率调到 ≥ 官方单价（建议输入 ×1.25 覆盖缓存创建、输出 ×1），
  或把这些流量改走订阅套餐通道。调高后 ⑥ 与 ⑦ 都不会再报该模型，无需再手工判读「预期告警」；
  ⑦ 只列「还会亏本」的，不重复骚扰已处理过的模型。

**灰度顺序（务必按此顺序）**：

1. `bash scripts/update.sh` 会执行 `migrations/010_split_multiplier.sql`：
   `model_pricing` 加 `input_multiplier` / `output_multiplier`（可空）、`usage_logs` 加两个倍率快照、重建两个视图。
   **只加列、不回填，行为与 v6 完全一致**。
2. 部署新版网关二进制 / 前端，此时两列仍为 NULL，网关继续走旧单倍率。
3. 执行 `bash scripts/apply-pricing.sh --apply --pricing-only` 回填两列（同时保留旧单倍率），
   等 `ROUTE_CACHE_TTL`（默认 5s）后新口径生效。脚本会断言三列都存在，迁移没跑会直接报错回滚。

**回滚**：`UPDATE model_pricing SET input_multiplier = NULL, output_multiplier = NULL;`
等 5 秒后自动恢复旧口径，无需回滚代码。历史账单不受影响（`credits` 与倍率快照在写库时固化）。

> 合规提醒：官方明确 Agent/Coding Plan 的文本生成模型不可用于对外 API 调用，且有
> 5 小时 / 周 / 月 AFP 共享限额。订阅套餐只宜作为成本优化通道，不要写进 SLA；
> 每个模型应保留一条按量通道用于故障转移。

---

## 1. 配置前检查

1. 服务器已执行过 `migrations/006_credits.sql` 与 `migrations/010_split_multiplier.sql`（`scripts/update.sh` 会自动补跑）。
2. 后台地址：`https://admin.aiporto.net/admin/plans`。
3. 上游 Base URL 固定为**中国内地 / 华北 2（北京）**，不要用国际或美国节点。
4. 网关 `.env` 建议显式写入以下三项（不写也会使用相同默认值）：

   ```dotenv
   PRICING_FALLBACK_MULTIPLIER=80
   PRICING_BASE_COST_PER_1M=0.8
   PRICING_CUSTOMER_COEFFICIENT=0.9
   ```

   改 `.env` 后需重启网关；`PRICING_CUSTOMER_COEFFICIENT` 改了必须重新跑
   `bash scripts/apply-pricing.sh --apply --pricing-only` 回填倍率，否则后台建议值与实际扣点会漂移。
   `scripts/update.sh` 重建容器时会自动读取。

5. 整理好准备上架的路由：一个真实模型名尽量只绑定一个上游，避免同名跨厂商价差。

---

## 2. 套餐配置

### 2.1 一键配置（推荐）

在服务器项目根目录执行 `bash scripts/apply-pricing.sh --apply`（先不带参数预演），会按上表一次 upsert 三档套餐并顺带导入价格；默认带存量订阅保护，详见 §4 方式三。若只需调套餐、不碰价格，用 `--plans-only`。

### 2.2 后台操作（备选 / 分步）

1. 登录运营后台，进入 **套餐与价格**。
2. 在 **新增可售套餐** 表单中，按上面的三档表逐项填写。
3. 每填一档点一次 **新增套餐**。
4. 已存在的套餐用列表里的 **编辑** 修改，不要重复新建同一个 code。

### 2.3 字段对照

| 后台字段 | 数据库字段 | 填写说明 |
|---|---|---|
| 套餐 code | `code` | 唯一编号，建议 `starter` / `standard` / `pro`；只能用英文小写、数字和连字符 |
| 套餐名称 | `name` | 用户在购买页看到的名称 |
| 每月点数额度 | `monthly_token_limit` | 列名保留 `token`，语义已是**点数**；必须 > 0 |
| RPM | `rpm_limit` | 每分钟请求数上限 |
| 并发数 | `concurrency_limit` | 同时进行的请求上限，流式请求也占用 |
| 每日点数额度 | `daily_token_limit` | **只读派生** = 月点数 ÷ 20，无需填写；防止一天耗尽月额度 |
| 月费（元） | `price_per_month` | 必须 > 0 才会显示在购买页；币种默认 CNY |

### 2.4 注意事项

- **额度填 0 等于不限制**，这是 Lua 的设计，不是“额度为 0”。新套餐务必填正数。
- 日点数用尽：次日 0 点（UTC）恢复；月点数用尽：当前计费周期结束时恢复。存量套餐按自然月（次月 1 号 UTC）；新购 / 升级套餐从支付时刻起算整月、按日历月推进，周期结束自动重置（见 §9.1）。项目按 **UTC** 计算周期。
- 用尽后网关返回 `429`，不会放行，也不会额外扣钱。
- 套餐 `code` 是订阅关联键，**已有人在用的套餐不要改 code**。
- 如果已经有存量订阅，涨价建议新建套餐 code，老用户到期后再迁移，不要原地改价。

---

## 3. 模型价格配置

### 3.1 六条填写规则

1. **填成本原价，不要先加价**：溢价体现在套餐售价；价格表加价会让成本账单失真。
2. **单位是元 / 百万 token**：不是每千 token。
3. **取最坏情况**：阶梯计价取网关允许的最高档；峰谷取忙时 / 高峰；缓存取未命中价；思考模式取含思维链的输出贵列。
4. **模型名填真实模型名**：必须与 `routing_rules.model`（`usage_logs.model_resolved`）完全一致。例：alias 是 `gpt-4o`、真实模型是 `qwen3.8-max`，价格表要填 `qwen3.8-max`。
5. **倍率按公式填**：`max(1.25 × 输入单价, 输出单价) ÷ 0.8`，保留 4～6 位小数。`1.25` 用于覆盖显式缓存创建按输入价 125% 计费的情况。
6. **方舟 Medium 行仅作测算**：不要导入生产，详见 §3.3。

### 3.2 生产优先核心模型表

以下是建议优先上架的 19 个模型。价格单位：元 / 百万 token。

| 真实模型名 | 输入价 | 输出价 | 点数倍率 | 取价依据 |
|---|---:|---:|---:|---|
| `deepseek-flash` | 2.00 | 8.00 | ***10.0000*** | 官方高峰/缓存未命中 |
| `deepseek-v4-pro` | 12.00 | 27.00 | ***33.7500*** | 官方高峰 9/27 与百炼 12/24 就高 |
| `qwen4-max` | 10.00 | 30.00 | ***37.5000*** | 0<Token≤1M 原价 |
| `qwen3.8-max` | 12.00 | 36.00 | ***45.0000*** | 0<Token≤1M 原价 |
| `qwen3.7-plus` | 6.00 | 24.00 | ***30.0000*** | 256K<Token≤1M 最高档/原价 |
| `qwen3.6-plus` | 8.00 | 48.00 | ***60.0000*** | 256K<Token≤1M 最高档 |
| `qwen-plus` | 4.80 | 64.00 | ***80.0000*** | 256K<Token≤1M 最高档/思考模式输出 |
| `qwen3.8-flash` | 0.80 | 2.70 | ***3.3750*** | 0<Token≤1M 原价 |
| `qwen3.7-flash` | 1.20 | 4.80 | ***6.0000*** | 256K<Token≤1M 最高档 |
| `qwen-flash` | 1.20 | 12.00 | ***15.0000*** | 256K<Token≤1M 最高档 |
| `qwen-long` | 0.50 | 2.00 | ***2.5000*** | 无阶梯 |
| `qwen3-coder-flash` | 5.00 | 25.00 | ***31.2500*** | 256K<Token≤1M 最高档 |
| `deepseek-v4.1-flash` | 2.00 | 8.00 | ***10.0000*** | 百炼忙时；与方舟同名，取百炼价 |
| `deepseek-v4-pro-0813` | 9.00 | 27.00 | ***33.7500*** | 百炼忙时 |
| `kimi-k3.1-pro` | 13.00 | 68.00 | ***85.0000*** | 百炼；与方舟同名，取百炼价 |
| `kimi-k2.7-code` | 6.50 | 27.00 | ***33.7500*** | 百炼 |
| `glm-5.3` | 8.00 | 28.00 | ***35.0000*** | 百炼；与方舟同名，取百炼价 |
| `glm-5.2` | 8.00 | 28.00 | ***35.0000*** | 百炼 |
| `MiniMax-M2.5` | 2.10 | 8.40 | ***10.5000*** | 百炼 |

### 3.3 方舟 Medium 仅测算行（不要导入生产）

方舟 Agent Plan 官方明确文本生成模型不可用于 API 调用，且有共享限流。以下 8 行只用于内部测算，**不是生产配置**。
它们是把订阅套餐按 AFP 抵扣折算出来的内部单价，**不是方舟按量计费（`/api/v3`）的官方报价**——后者见官方模型价格页
https://docs.volcengine.com/docs/ark/model-pricing?lang=zh （后台「套餐与价格 → 上游官方价格参考」也内置了按量价速查表）。
两者可差 48–128 倍，例如 `doubao-seed-2.0-mini` 订阅折算 0.05/0.05，按量最高档为 0.80/8.00（建议倍率 10.000000）。
若生产通道改用方舟按量版，必须按官方按量价重新配置价格行，不要沿用下表折算价，也不要用「一键提取」导入订阅测算行：

| 真实模型名 | 输入价 | 输出价 | 点数倍率 |
|---|---:|---:|---:|
| `doubao-seed-2.0-mini` | 0.05 | 0.05 | 0.0781 |
| `doubao-seed-2.1-lite` | 0.10 | 0.10 | 0.1563 |
| `deepseek-v4-flash` | 0.10 | 0.10 | 0.1563 |
| `deepseek-v4.1-flash-economy` | 0.20 | 0.20 | 0.3125 |
| `doubao-seed-2.1-pro` | 0.50 | 0.50 | 0.7813 |
| `doubao-seed-evolving` | 0.50 | 0.50 | 0.7813 |
| `glm-5.4` | 0.72 | 0.72 | 1.1250 |
| `kimi-k2.8-preview` | 0.96 | 0.96 | 1.5000 |

### 3.4 全量 CSV 与排除项

`PRICING-CONFIG.csv` 共 **80 行**，列含义：

| 列 | 用途 |
|---|---|
| `model` | 后台「真实模型名」 |
| `input_price_per_1m` | 输入单价 |
| `output_price_per_1m` | 输出单价 |
| `credit_multiplier` | **旧口径单倍率**（W/0.8），v7 起只作兜底 / 回滚开关 |
| `credit_multiplier_plan_a` | 备选方案 A，不使用 |

> v7 的 `input_multiplier` / `output_multiplier` **不在 CSV 里**：由脚本与后台按
> `官方按量原价 × PRICING_CUSTOMER_COEFFICIENT`（默认 0.9）实时生成，避免给 CSV 加列破坏
> `scripts/gen-pricing-catalog.py` 与 `credits_test.go` 的表头契约。
| `currency` | 币种，CNY |
| `group` | 来源分组；含「仅测算」的行默认跳过 |
| `price_basis` | 取价依据，便于复核 |

默认批量导入会跳过：

- 1 行方舟 AFP 仅测算模型（官方按量页无报价）；
- `qwen-deep-research`（54 / 163，倍率 203.75，单价过高，建议不上架）。

因此默认导入 **78 行生产价格**。价格行只用于计费，**不会自动创建路由**；没在路由里放行的模型，客户仍然调不通。

### 3.5 同名模型冲突（必须按就高值）

| 模型名 | 方舟 Medium | 百炼 / 官方 | 本方案采用 |
|---|---|---|---|
| `deepseek-v4.1-flash` | 0.15 / 0.15 | 百炼 2 / 8 | **2 / 8** |
| `kimi-k3.1-pro` | 0.70 / 0.70 | 百炼 13 / 68 | **13 / 68** |
| `glm-5.3` | 0.90 / 0.90 | 百炼 8 / 28 | **8 / 28** |
| `deepseek-v4-pro` | 1.10 / 1.10 | 官方 9 / 27、百炼 12 / 24 | **12 / 27** |

原则：**一个真实模型名只绑一个上游**；如果必须多上游，按最贵上游的输入、输出分别取最大值。

---

## 4. 四种配置方式

> 只想一步到位 → **方式三**；只想先看差异 → 不带参数预演；已有自动化脚本走后台 API → 方式四。
> 方式一/二是分步手工操作，适合已配好价格、只需重算倍率或个别微调的场景。

### 方式一：后台手工填写（适合少量模型）

1. 进入 **套餐与价格 → 模型价格与点数倍率**。每个填写格上方都有字段名称、含义与示例（真实模型名 / 输入单价 / 输出单价 / 点数倍率 / 币种），照着填即可。
2. 填真实模型名、输入价、输出价、点数倍率、币种 `CNY`。
3. 点 **保存价格**。
4. 倍率可以留空，后端会自动按兜底倍率保存；但建议按公式填，避免误用兜底倍率。

价格表单下方的 **「模型路由 · 参考价提取」** 可以省掉手抄模型名和查价：

- 列表来自 `GET /admin/pricing/route-models`，按「模型路由」里已配置的**真实模型名**去重（同模型多别名 / 多厂商合并显示），并标出该模型是否已在 `model_pricing` 保存价格；**未配置的行后会追加一条提示**，说明当前按兜底倍率扣点、应尽快补齐。
- 「上游原价」来自编译进 Go 后端的**内置参考库**：`PRICING-CONFIG.csv` 的 80 行由 `scripts/gen-pricing-catalog.py` 生成到 `internal/consoleapi/pricing_catalog_gen.go`。Docker 镜像只打包二进制、运行时读不到 CSV，厂商 `/models` 接口也只返回模型名、**不返回价格**，所以无法实时抓取。改 CSV 后必须重新生成，否则 `TestPricingCatalogMatchesCSV` 会失败。
- 「上浮 20% 参考价」**仅供展示，不参与倍率计算**：`m = W/0.8` 本身已含 20% 毛利率（成本上界 0.8、售价 1 元/百万点），再乘 1.2 会双重加价，让客户点数平白多消耗 20%。「建议倍率」列始终按上游原价用 `W/0.8` 算出，与「一键采用全部建议倍率」同口径、同 6 位精度。
- 每行可 **一键填入**（把模型名 + 参考原价 + 建议倍率填进上方表单，核对后再保存）或 **保存价格**（直接按参考价写入）；**一键提取各模型价格** 调 `POST /admin/pricing/bulk`，单事务只为「尚未配置」的路由模型写入，已配置的价格不覆盖，方舟 Medium 仅测算与 `qwen-deep-research` 跳过，返回保存 / 跳过统计。
- 参考库没有的模型（例如订阅制的 `ark-code-latest`）会显示「参考库无记录」，建议倍率退回兜底，需在上方表单手工填写上游原价；**不要为图省事统一填同一个倍率**，见 `PRICING-STRATEGY.md` §5.1。

### 方式二：先填价格，再一键采用建议倍率（分步操作）

1. 先录入所有模型的**输入价和输出价**，倍率可先留空。
2. 点 **一键采用全部建议倍率**。
3. 系统按 `max(1.25 × 输入价, 输出价) ÷ 0.8` 重算，结果与 CSV 的 `credit_multiplier` 列一致。

> v3 起已修复旧算法，可以安全一键采用。旧版「按全表最便宜 3:1 混合价折算」的算法已移除。

### 方式三：一键脚本（推荐，一次完成价格 + 三档套餐）

仓库自带 `scripts/apply-pricing.sh`，直接读 `PRICING-CONFIG.csv`（单一数据源）生成幂等 SQL，**一次写入 78 行生产价格倍率 + 三档套餐（含月费 ¥50 / ¥300 / ¥1,000）**，并跑 §5.2 的验收自检。默认只读预演、不连数据库：

```bash
cd /www/docker/aiporto

# 1. 预演：打印将执行的 SQL 与行数，不写库
bash scripts/apply-pricing.sh

# 2. 只核对现状（只读自检，不改数据）
bash scripts/apply-pricing.sh --verify

# 3. 正式写入（单事务，失败整体回滚；写完自动跑验收自检）
bash scripts/apply-pricing.sh --apply
```

要点：

- **幂等**：全部用 `ON CONFLICT (model) / (code) DO UPDATE`，重复执行结果一致。会覆盖同名价格行与三档套餐当前值，这是「按 CSV 配置」的预期行为；运营后续若要调价，请改 CSV 后再跑，或在后台改（不要重复跑脚本把它覆盖回去）。
- **不进 `migrations/`**：`scripts/update.sh` 每次升级都会重跑全部迁移，价格与月费是运营可调整的业务数据，放进迁移会在升级时被反复覆盖。本脚本只在显式调用时执行。
- **前置检查**：脚本断言 `credit_multiplier` / `input_multiplier` / `output_multiplier` 三列都存在（即 `006_credits.sql` 与 `010_split_multiplier.sql` 已执行），缺失立即报错回滚。导入时按 `官方按量原价 × PRICING_CUSTOMER_COEFFICIENT`（默认 0.9）生成两个客户价倍率，旧单倍率仍按 CSV 的 W/0.8 保留作兜底。
- **存量订阅保护**：若 `starter/standard/pro` 已有 `active` 订阅，默认拒绝原地改月费（避免静默涨价），按 §2.4 另建套餐 code 或显式 `--force`。
- **可拆分**：`--pricing-only` 只导价格、`--plans-only` 只调套餐；`INCLUDE_ARK_MEDIUM=1` 才导入 1 行方舟 AFP 测算数据（生产不建议）；`SKIP_MODELS=模型A,模型B` 可额外跳过（默认已跳过 `qwen-deep-research`）。
- 令牌无关的直连方式：脚本通过 `docker compose exec postgres psql` 写库，只需 `.env` 里的 `POSTGRES_USER` / `POSTGRES_DB`，**不需要登录后台**。

### 方式四：经后台 API 导入（备选，需 2FA 会话令牌）

无法直连数据库时才用。注意后台业务接口**只接受 `Authorization: Bearer <2FA 会话令牌>`，不接受 Cookie**：会话令牌放在浏览器 `sessionStorage` 的 `wb_admin_session`（8 小时有效，见 `frontend/src/api.js`），不是 Cookie。登录后台完成双因素验证后，在开发者工具 **Application → Session Storage** 复制该值，或复制任意 `/api/admin/...` 请求头里的 `Authorization` 值。

```bash
cd /www/docker/aiporto
export ADMIN_BASE="https://admin.aiporto.net"
export ADMIN_TOKEN='这里粘贴 2FA 会话令牌（不含 Bearer 前缀）'
python3 - <<'PY'
import csv, json, os, urllib.error, urllib.request

BASE = os.environ["ADMIN_BASE"].rstrip("/")
TOKEN = os.environ["ADMIN_TOKEN"]
DRY_RUN = os.environ.get("DRY_RUN") == "1"
INCLUDE_ARK = os.environ.get("INCLUDE_ARK_MEDIUM") == "1"
# 默认排除超高价模型；SKIP_MODELS 为「额外」跳过（追加而非覆盖）。
SKIP = {"qwen-deep-research"} | {x.strip() for x in os.environ.get("SKIP_MODELS", "").split(",") if x.strip()}

def put(path, body):
    req = urllib.request.Request(BASE + path, data=json.dumps(body).encode(),
        method="PUT", headers={"Content-Type": "application/json",
                                "Authorization": "Bearer " + TOKEN})
    with urllib.request.urlopen(req, timeout=20) as resp:
        return resp.status

K = float(os.environ.get("PRICING_CUSTOMER_COEFFICIENT", "0.9"))

ok = skipped = failed = 0
with open("PRICING-CONFIG.csv", encoding="utf-8-sig", newline="") as f:
    for row in csv.DictReader(f):
        model = row["model"].strip()
        if not model or model in SKIP or (not INCLUDE_ARK and "仅测算" in row.get("group", "")):
            skipped += 1; continue
        inp = float(row["input_price_per_1m"])
        outp = float(row["output_price_per_1m"])
        body = {"model": model,
                "input_price_per_1m": inp,
                "output_price_per_1m": outp,
                "credit_multiplier": float(row["credit_multiplier"]),
                "input_multiplier": round(inp * K, 6),
                "output_multiplier": round(outp * K, 6),
                "currency": row.get("currency") or "CNY"}
        if DRY_RUN:
            print("DRY ", model, body["input_multiplier"], body["output_multiplier"]); ok += 1; continue
        try:
            put("/api/admin/pricing", body); print("OK  ", model); ok += 1
        except urllib.error.HTTPError as e:
            print("FAIL", model, e.code, e.read().decode("utf-8", "ignore")[:200]); failed += 1
            if e.code in (401, 403): raise SystemExit("2FA 会话失效，请重新登录并更新 ADMIN_TOKEN")
print(f"完成：成功 {ok}，跳过 {skipped}，失败 {failed}")
raise SystemExit(1 if failed else 0)
PY
```

预演先跑 `DRY_RUN=1`。此方式只导价格，**三档套餐仍需在后台按 §2 手工创建 / 编辑**（`POST /api/admin/plans`，字段见 §2.3）；如需一次完成请用方式三。

---

## 5. 路由核对与自检 SQL

### 5.1 匹配原则

- 价格表按 `routing_rules.model`（真实模型名）关联，不是 alias。
- 客户请求 alias → 路由解析出真实模型 → 用真实模型匹配价格与倍率。
- 未在路由里放行的模型返回 404，客户乱填模型名调不通。
- 路由已放行但价格表漏配：走兜底倍率，不免费，但扣点很贵。

### 5.2 事前自检

**① 列出未配价格的启用路由（应尽量为空）**

```sql
SELECT r.model_alias, r.model AS real_model, p.code AS provider,
       CASE WHEN mp.model IS NULL THEN '未配价格（走兜底）' ELSE 'OK' END AS status
FROM routing_rules r
JOIN upstream_providers p ON p.id = r.provider_id
LEFT JOIN model_pricing mp ON mp.model = r.model
WHERE r.enabled = true
ORDER BY (mp.model IS NULL) DESC, r.model_alias;
```

**② 检查非法价格 / 倍率（应为空）**

```sql
SELECT model, input_price_per_1m, output_price_per_1m, credit_multiplier
FROM model_pricing
WHERE credit_multiplier <= 0
   OR input_price_per_1m < 0
   OR output_price_per_1m < 0
ORDER BY model;
```

**③ 检查套餐额度（月/日点数必须 > 0）**

```sql
SELECT code, name, monthly_token_limit, daily_token_limit, price_per_month
FROM plans
WHERE monthly_token_limit <= 0 OR daily_token_limit <= 0
ORDER BY code;
```

**④ 查看默认口径的兜底值（以后台实际显示为准）**

```sql
SELECT GREATEST(80, COALESCE(MAX(credit_multiplier), 0)) AS effective_fallback_multiplier,
       GREATEST(80, COALESCE(MAX(credit_multiplier), 0)) * 0.8 AS fallback_price_per_1m
FROM model_pricing;
```

### 5.3 生效时间

- 模型价格 / 倍率：路由缓存 `ROUTE_CACHE_TTL`，默认 **5 秒**。
- 套餐额度：鉴权缓存 `AUTH_CACHE_TTL`，默认 **60 秒**。
- `.env` 兜底参数：进程启动时读取，必须**重启网关**。

---

## 6. 配置后验收

### 6.1 灰度请求

用测试 Key 分别发送：

1. 短问答；
2. 长上下文请求；
3. 思考模式请求。

然后查最近用量：

```sql
SELECT model_resolved, prompt_tokens, completion_tokens, credits,
       credit_multiplier_snapshot, input_price_snapshot,
       output_price_snapshot, status_code
FROM usage_logs
WHERE created_at > now() - interval '10 minutes'
ORDER BY created_at DESC
LIMIT 20;
```

核对：

- 分开计费（`input_multiplier_snapshot` / `output_multiplier_snapshot` 非空）：
  `credits = prompt_tokens × input_multiplier_snapshot + completion_tokens × output_multiplier_snapshot`（向上取整）；
  旧口径（两快照为 NULL）：`credits = (prompt_tokens + completion_tokens) × credit_multiplier_snapshot`；
- 各快照与价格表当前值一致；
- 不同模型扣点速度符合倍率；
- 请求失败不计量、不扣点（或按既有失败规则回滚）。

### 6.2 额度硬闸

把测试租户日点数临时调到很小，发请求直到返回：

```text
429 quota exceeded: daily_credits
```

确认不会放行；恢复额度后等鉴权缓存过期再测。月点数同理。

---

## 7. 兜底与调价纪律

### 7.1 兜底规则

- 未配价格 / 倍率 ≤ 0：按 `max(80, 全表最大倍率)` 扣点。生效值分三种状态：价格表未导入（空表）= 80；已导入 = 全表最贵倍率（当前 170）；个别模型漏配 = 上述生效值，由 `--verify` ① 发现。防亏靠 `GREATEST` 自动抬升，不靠下限本身高。
- 成本快照：`生效倍率 × 0.8 元/百万 token`。
- 后台「套餐与价格」会显示当前生效兜底值。
- 兜底偏贵：价格表为空时按 80 倍计，500 万点约只够 6.25 万 token；导入价格表后若生效值自动抬到约 170 倍，只够约 2.94 万 token。漏配模型应尽快补价格。

### 7.2 调价纪律

- **改价格**：只影响新调用；历史账单使用调用时快照，不会重算。
- **改倍率**：会立刻改变新请求的扣点速度，必须提前公告。
- **改套餐**：已订阅用户谨慎；涨价建议新套餐 code。
- **上游涨价 / 换上游**：先更新价格，再重算倍率，必要时调整套餐售价。
- 倍率原则上只增不减；确需下调，先用测试租户观察 7 天。

---

## 8. 最终验收清单

- [ ] 服务器版本 ≥ `2bcc047`，`migrations/006_credits.sql` 已执行
- [ ] `bash scripts/apply-pricing.sh`（预演）显示 78 行价格 + 3 档套餐
- [ ] `bash scripts/apply-pricing.sh --apply` 执行成功，事务未回滚
- [ ] `bash scripts/apply-pricing.sh --verify` 自检中「未配价格的启用路由」「非法价格/倍率」「额度 ≤ 0」「存量 Key 日点数」均为空
- [ ] 三档套餐已创建，月/日点数均 > 0
- [ ] 套餐月费为 ¥50 / ¥300 / ¥1,000
- [ ] 所有启用路由的真实模型都有价格行
- [ ] 方舟 Medium 8 行测算数据未导入生产
- [ ] `qwen-deep-research` 未上架
- [ ] 同名模型冲突已按就高值处理
- [ ] 后台显示兜底倍率（默认 80；导入价格表后自动抬到全表最大倍率，当前约 170）
- [ ] 后台「建议倍率」与 `PRICING-CONFIG.csv` 的 `credit_multiplier` 逐行一致（6 位小数）
- [ ] 测试 Key 的 `usage_logs` 点数与快照正确
- [ ] 额度用尽返回 429，周期重置后恢复
- [ ] 用户端「额度用量」的**当前扣点倍率**接近该模型应有倍率（基准 `deepseek-flash` 约 10）；若显示 80 或更高，说明该模型真实名没匹配上价格行、走了兜底，用 `--verify` ① 定位
- [ ] 用测试 Key 发一次典型 Agent 请求成功；日额度剩余大于一次预扣（当前扣点倍率 × 4096 + 输入 token 估算）时不会误报 `daily_credits`
- [ ] `migrations/007_upgrade_merge.sql` 已执行（`orders.order_kind` / `upgrade_meta` 列存在）
- [ ] `migrations/008_billing_period.sql` 已执行（`subscriptions.period_start` 列存在；存量订阅应为 `NULL`，未被回填）
- [ ] `migrations/009_downgrade.sql` 已执行（`subscriptions.pending_plan_id` / `pending_effective_at` 列存在；`orders.order_kind_check` 含 `downgrade`）
- [ ] `bash scripts/fix-upgrade-merge.sh --verify` 的 ①/② 为空，③ 只剩单 Key 租户正常待领取的明文
- [ ] `bash scripts/apply-pricing.sh --verify` 第 ⑤ 项「存量套餐 / 多 Key 待合并」为空
- [ ] 测试账号升级：报价为「新套餐全价 − 旧套餐剩余价值抵扣」且下单后金额不再随用量变化、支付后沿用原 Key、订单详情显示「已合并」、`/quota` 支付后月用量清零并显示新的「周期重置」时间
- [ ] 测试账号降级：报价 `order_kind=downgrade`、金额 ¥0.00、不走支付渠道且落单即 `paid`；当前周期额度不变、`pending_plan_id` 已写入，周期结束自动切低档
- [ ] 单 Key 口径：`/keys` 能领取 / 轮换，再创建第二把 Key 返回 409；`/quota` 四个维度都是账户级且不再有逐 Key 额度表；主导航只有 5 个入口，`/my-plan` 重定向到 `/quota`

> **常见误判：进度条 91% 却返回 `429 daily_credits`。** 网关放行条件是「已用 + 本次请求预扣 ≤ 上限」，不是「已用 < 上限」；预扣按（输入 token 估算 + 最多 4096 输出 token）× 模型倍率计算。旧口径工单的典型症状是「今日 4,527 tokens 却扣了 90,540 点，正好 20 倍」——那是价格表未导入、走了当时的 20 倍兜底。现行口径（`1 元 = 100 万点`、默认兜底 `80`）下：价格表为空时按 80 倍，同一场景约扣 `4,527 × 80 = 362,160` 点；价格表已导入但真实模型名没匹配时按 `GREATEST(80, 全表最大倍率)`，最大倍率约 170 时约扣 `769,590` 点。专业版日额度为 50,000,000 点（月点数 ÷ 20 自动派生），进度条与 429 判定仍以「已用 + 预扣」为准。处理顺序：① 按 §4 方式三导入价格表，并用 `--verify` ① 确认「未配价格的启用路由」为空；② 按 §0 改月点数即可，日额度由后端自动派生（专业版 50,000,000），无需手填；`api_keys.daily_token_limit` 只是开通快照、**不参与鉴权**，四个维度额度由 `plans` 实时下发，改套餐即生效；③ 让用户等零点重置或升级套餐（**换 Key 不会增加额度**：四个维度都是账户级共用一份）。用户端额度页现在会按今日实际扣点倍率估算预扣，把「剩余不足一次请求」标红并给出这条诊断。注意：**兜底倍率显示 80 或 170 左右都可能是正常值**（= `max(80, 全表最大倍率)`），它高不代表漏配；要看「当前扣点倍率」和 `--verify` ①。

---

## 9. 唯一套餐、升降级与存量合并（migrations/007、008、009 起）

### 9.1 业务口径与公式

一个账户（租户）只有一条 active 订阅、一把 active API Key；订单只是购买记录，Key 统一在用户端 `/keys` 页领取 / 轮换。已有订阅时换档只有两条路：高于当前档走 `order_kind='upgrade'`，低于当前档走 `order_kind='downgrade'`，都合并到同一条订阅、沿用同一把 Key。四个维度额度全部账户级，由 `auth.go` 实时 JOIN `subscriptions → plans` 读取，Redis 计数器按 `tenantID` 分区（`gw:cr:day2:*` / `gw:rpm2:*` / `gw:conc2:*`）。

| 项 | 首次购买 | 升级补差价 | 降级 |
| --- | --- | --- | --- |
| 实收 | 全额月费 | 新套餐全价 − 旧套餐剩余价值抵扣 | **¥0.00**，不走支付渠道 |
| API Key | 新发一把 | **沿用原 Key**，不发新凭据 | **沿用原 Key**，不发新凭据 |
| 计费周期 | 从支付时刻起算整月 | 从支付时刻**重新**起算整月 | **不重开**，当前周期继续用原套餐 |
| 月点数 | 支付后给完整新档额度 | 支付后**清零**、立即给完整新档额度 | **不清零**，周期结束自动切低档 |
| 生效时刻 | 支付成功即生效 | 支付成功即生效 | 当前周期结束（`pending_effective_at`）自动生效 |
| 跨级 | — | 允许（starter → pro 一次到位） | 允许 |

下单时把结果固化进 `orders.upgrade_meta`，支付回调按这份快照执行（不重新读用量，避免「下单 → 支付」之间继续消耗导致金额漂移）：

```
r         = (L_old − U) / L_old            旧套餐本周期剩余比例，U = 已用点数
residual  = roundMoney(P_old × r)          旧套餐剩余价值抵扣（按分舍入）
amountDue = roundMoney(P_new − residual)   实付补差价
```

例：¥49 套餐已用 68.9%（剩 31.1%），`residual = 49 × 0.311 = 15.239 → ¥15.24`，升到 ¥150 档实付 `150 − 15.24 = ¥134.76`。`roundMoney` 用 `math.Round(v*100+1e-9)/100`，与支付回调 `normalizeAmount` 的 `%.2f` 同口径，避免 `amount mismatch`。

**新公式天然防套利，不需要护栏**：`r → 1`（刚开通就升级）时实付等于档差；`r → 0`（旧套餐快用满）时抵扣趋近 0、实付趋近新套餐全价。旧版的 `minUpgradeRatio=0.1` 下限、`eff=max(r, 0.1)`、`guardOffset` 折算量注入，以及 `/api/user/limits` 的 `upgrade_guard` 字段**全部移除**。

**支付起算完整周期**：`migrations/008_billing_period.sql` 给 `subscriptions` 加 `period_start TIMESTAMPTZ`，新购 / 升级在 `grantOrder` 开通时写入 `period_start=now()`。`internal/quota/period.go` 的 `CreditPeriod(tenantID, periodStart, now)` 是硬闸、额度页、升级报价三处共用的周期派生函数：

- `period_start IS NULL`（存量订阅）→ 沿用自然月 `gw:cr:month:<tenantID>:<YYYYMM>`，次月 1 号自动换 key 归零，**行为零变化**；
- 非 NULL → `gw:cr:cycle:<tenantID>:<当前周期起点Unix>`，按日历月推进、月末 clamp（1/31 → 2/28 → 3/31，始终以原始锚点为基准不累积漂移），周期结束自动换 key，用量自然归零，无需 `DEL` 旧计数器。

因此升级成功后**不再注入任何折算量**：换 key 即清零。升级副作用只做两件事——`DEL gw:auth:v4:<key_hash>` 清鉴权缓存（v3 缓存里存的是按 Key 的快照额度，换前缀可避免旧缓存把额度读成旧值）、`SETNX gw:upgrade:applied:<orderNo>` 幂等。

降级（`migrations/009_downgrade.sql`）新增 `subscriptions.pending_plan_id` / `pending_effective_at` 并放宽 `orders.order_kind_check` 到 `purchase / upgrade / downgrade`。`internal/billing/planexpr.go` 的 `EffectivePlanIDExpr` 是「当前生效套餐」的唯一判定：`pending_plan_id` 非空且 `now() >= pending_effective_at` 时用低档，否则用 `s.plan_id`；网关鉴权、用户端 `myPlan` / `limits` / `upgradeQuotes` / `createKey` / `rotateKey` 共用这一表达式。降级不写 `billing_ledger` 的 0 元流水，不清零任何用量。

同档 / 币种不一致由 `GET /api/user/upgrade/quotes` 标为 `unavailable` 并给出原因；后台 `AdminReissueCredentials` 对升级 / 降级单都返回 409，避免误发新 Key 破坏「沿用原 Key」。

### 9.2 存量单 Key 合并脚本

`007` / `008` / `009` **只做幂等 DDL**（`orders.order_kind` / `upgrade_meta`、`subscriptions.period_start`、`pending_plan_id` / `pending_effective_at` 与 `order_kind_check` 放宽），不写业务数据 —— `update.sh` 每次重跑全部迁移，业务修复不能放进去；**008 尤其不能回填 `period_start`**（会把存量用户当月已用点数清零）。上线前若已有用户「重复购买、手里多把 Key、额度各自为政、订阅还停在旧档」，显式执行：

```bash
# 1. 只读预演：打印将受影响的租户、将被停用的 Key 前缀 + 将执行的 SQL，不写库
bash scripts/fix-upgrade-merge.sh

# 2. 正式写入：单事务，失败整体回滚；默认合并成一把 Key
bash scripts/fix-upgrade-merge.sh --apply

# 3. 验收自检（只读，修复后 ①/② 应为空）
bash scripts/fix-upgrade-merge.sh --verify

# 过渡期先不停用多余 Key（仅对齐订阅），确认用户迁移后再补跑 --apply
bash scripts/fix-upgrade-merge.sh --apply --keep-extra-keys
```

脚本做四件事，全部幂等、单事务：

1. 以「该租户所有 `paid` 订单里月费最高、其次月点数最高的套餐」为目标档，**只升不降**地对齐 `subscriptions.plan_id`；**已有降级预约（`pending_plan_id` 非空）的租户跳过**，不覆盖用户主动降级。
2. 默认把「非最早的 active Key」置为 `revoked`，只保留最早那把原 Key —— 用户「沿用之前设置好的 key」。被停用的 Key 会立刻 401，务必先看预演报告 ②。
3. 对「合并前有多把 active Key」的租户清空未领取的 `pending_credentials`：多份一次性明文里必然混着已停用 Key 的明文，留着会让用户在 `/keys` 领到废 Key。清空后用户在该页验证密码轮换即可拿到一把有效新 Key；只有一把 Key 的租户不动，仍可正常领取。
4. **不再同步 `api_keys` 的 `rpm_limit` / `concurrency_limit` / `daily_token_limit`** —— 新口径下三列只是开通快照、不参与鉴权，四个维度额度由 `plans` 实时下发。

脚本**不触碰 `subscriptions.period_start`**：存量订阅保持 `NULL` → 继续按自然月计费，只有新购 / 升级单才会写入支付锚点（见 §9.1）。鉴权缓存前缀已升到 `gw:auth:v4:`，旧 v3 缓存不会命中，停用 Key 后无需手工清缓存。

红线：**不改 orders 金额与状态**（不退款、不补收款、不把历史全额订单伪装成补差价单，存量订单保持 `order_kind='purchase'`）、不轮换 / 不重发 Key 明文、不动遗留 `console_tokens` 表、不动 Redis 用量计数器、**不回填 `period_start`**。

`bash scripts/apply-pricing.sh --verify` 的第 ⑤ 项会检查「订阅档位低于已付最高档 / 多把 active Key」是否还有残留；第 ④ 项「存量 Key 日点数」只作历史快照提示，不再影响鉴权。

### 9.3 上线顺序

1. `bash scripts/update.sh`（`migrate-all.sh` 用 `migrations/*.sql` glob，会自动带上 `007` / `008` / `009`）。
2. `bash scripts/fix-upgrade-merge.sh`（预演看「将被停用的 Key」清单）→ `--apply` → `--verify`。
3. `bash scripts/apply-pricing.sh`（预演）→ `--apply` → `--verify`，重点看 ① 未配价格的启用路由、⑤ 存量套餐 / 多 Key 残留。
4. 测试账号回归：
   - 升级：报价「新套餐全价 − 旧套餐剩余价值抵扣」、下单后金额不随用量变化、支付后 Key 不变、订单详情显示「已合并」、`/quota` 月用量清零且「周期重置」为支付时刻 + 1 个日历月。
   - 降级：报价 `order_kind=downgrade` / ¥0.00、不跳支付渠道、落单即 `paid`；当前周期额度不变、`pending_plan_id` 已写入，周期结束自动切低档。
   - 单 Key：`/keys` 能领取 / 轮换，创建第二把 Key 返回 409；`/quota` 四维度账户级、无逐 Key 额度表；导航 5 个主入口，`/my-plan` 重定向到 `/quota`。
   - 账户级额度：同一账户所有 Key 共用一份日 / RPM / 并发额度，换 Key 不会放大额度。

---

## 10. 存量遗留套餐对齐与账单口径修复（2026-12-06 工单）

### 10.1 两个典型症状与根因

| 症状 | 根因 |
| --- | --- |
| `/plans` 升级补差价「没计算」：所有档都显示补差价 = 新套餐全价、抵扣 ¥0 | 运营重建 `plans` 表后，存量 `subscriptions.plan_id` 仍指向旧套餐行（如 `pro-monthly`：`price_per_month=0`、月点数 500000、日 20000，全是旧口径）。`residual = P_old × r = 0`，实付恒等于新套餐全价。用户真实付过的月费在 `orders.amount`（¥49 / ¥99），不在旧套餐行上 |
| `/usage`「额度与用量」显示 72.2% 没用完，「本月账单总览」却显示已用 100% | 额度面板读 Redis 硬闸计数器 `gw:cr:month:<tenant>:<YYYYMM>`（361,096 点），账单总览读 `usage_logs` 按 DB `date_trunc('month', now())` 的自然月累计（544,366 点）——分子来自两套数据源；且账单的套餐额度查询用 `s.plan_id`、无 `status='active'` / `LIMIT 1`，可能取到另一档额度 |

### 10.2 代码侧已修（部署即生效，无需人工执行）

- `currentCycleCredits` 成为「当前计费周期已用点数」的唯一入口，`/limits`、`/usage`、`/my-plan`、升级补差价四处共用：周期统一由 `quota.CreditPeriod` 派生，Redis 优先，降级到 `usage_logs` 时严格限定 `[周期起点, 周期终点)`。
- `userUsageOverviewSQL` 不再用 `date_trunc`，周期边界由 Go 传入 `$2/$3/$4`；`credits` 不与 `model_pricing` JOIN，避免同名价格行把点数放大。
- 账单与 `myPlan` 的套餐额度改用 `billing.EffectivePlanIDExpr` + `status='active'` + `LIMIT 1`，与额度面板读同一行。
- 旧套餐 `price_per_month <= 0` 时，`legacyPlanPaidPrice` 用最近一笔 `paid` 订单实收金额还原旧套餐月费，报价返回 `price_source` / `price_note`；取不到返回 `warning`。
- `/plans` 报价接口失败会显式报错并提供「重新加载报价」，不再静默按原价展示。

### 10.3 数据侧仍需运维执行（脚本）

代码只能让数字算对，**存量订阅挂在旧套餐上这件事本身没变**：月点数 50 万、日 2 万（旧口径），配合未配价格模型的兜底倍率（约 170），一次请求预扣约 69 万点 → 任何请求都发不出去。必须把老订阅对齐到现行套餐：

```bash
# 1. 只读预演：看 ① 遗留套餐、② 受影响的 active 订阅与「建议档」、③ 现行套餐
bash scripts/fix-legacy-plans.sh

# 2. 按报告选定目标档（涉及用户权益，脚本不擅自决定），单事务写入
bash scripts/fix-legacy-plans.sh --to starter --apply

# 3. 验收（① 应为空）
bash scripts/fix-legacy-plans.sh --verify
```

`--to` 在 `--apply` 时必填，可选 `starter` / `plus` / `standard` / `pro`。报告按「最近一笔已支付订单金额」给出建议：≤¥50 → starter，≤¥150 → plus，≤¥300 → standard，否则 pro。脚本跳过已有降级预约的订阅，**不改 `orders`、不退款、不回填 `period_start`、不动 Redis 用量**。

⚠️ 迁移后立刻做两件事，否则用户仍会被拦：

1. 到「套餐与价格」按**真实模型名**补齐倍率并跑 `bash scripts/apply-pricing.sh --verify` ① 确认「未配价格的启用路由」为空。`routing.go` 按 `r.model` 关联价格行，漏配会走兜底倍率（导入价格表后约 170，基准 10 的 17 倍）。
2. 等 `AUTH_CACHE_TTL`（默认 60 秒）让 `gw:auth:v4:*` 缓存读到新额度，或让用户重新登录。

### 10.4 回归用例（线上实测数值）

| 项 | 修复前 | 修复后 |
| --- | --- | --- |
| 旧套餐月费 | 0（`pro-monthly`） | ¥49（最近 paid 订单实收） |
| 本周期已用点数 | 额度 361,096 / 账单 544,366 | 两处同为 361,096 |
| 额度进度 | 额度 72.2% / 账单 100% | 两处同为 72.2% |
| 升 starter ¥50 实付 | ¥50（抵扣 ¥0） | ¥36.39（抵扣 ¥13.61，剩余 27.78%） |

对应单测：`TestComputeUpgradeWithLegacyPlanPaidPrice`、`TestUsageAndLimitsShareSameUsedCredits`、`TestUserUsageOverviewUsesSharedCycleBounds`。

---

**理论依据与完整价格来源**见 `PRICING-STRATEGY.md`。本手册中的价格基于 2026-12-03 官网核对结果；上游调价后应按同一口径重新计算。
