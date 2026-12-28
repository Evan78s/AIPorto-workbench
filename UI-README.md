# 运营后台（React）

**先读 `CONFIG-CHECKLIST.md` 把配置填完，再回来执行下面的步骤。生产部署请优先看 `DEPLOYMENT.md`（一条 Compose 命令起全套服务）。**

## 1. 整体结构

```
浏览器  ──(nginx 或 Vite 的 /api 代理)──>  Go 网关 :8080  ──>  PostgreSQL + Redis
   /              根路径自动跳转到 /admin（运营域默认进后台登录页）
   /admin          运营后台 API /api/admin/**     （必须双因素：密码 + TOTP）
   /v1/**          模型调用（原有网关逻辑）
```

没有引入任何新的付费云服务。前端依赖只有 React / Vite / react-router，后端是 Go + PostgreSQL + Redis，全部跑在你自己的服务器上。

**域名归属**：`admin.aiporto.net` 是纯运营域，只服务运营方；注册用户一律使用 `www.aiporto.net`（`frontend-user`，邮箱登录 + 模型配置 / 用量账单）。早期挂在运营域、需要 `cw-` 令牌的遗留客户控制台已整体下线，根路径与所有未知路径都直达 `/admin` 登录页，不再有任何需要令牌却拿不到数据的死页。

## 2. 路由设计

### 前端页面路由

| 路径 | 页面 | 说明 |
| --- | --- | --- |
| `/admin/tenants` | 租户与 key | 列表、创建租户并签发 key、签发额外 key、设置额度、**租户列表每行操作列的「重置当天用量」**（先读当天日闸点数与统计日期再确认，成功后回显 X 点 → 0；口径见下方「重置当天用量」） |
| `/admin/channels` | 简易设置（新增） | CC Switch 风格单页：名称/别名/Base URL/API Key/真实模型；同一别名点「切换」一键生效，支持拉取模型。已有的厂商/密钥/路由会自动显示为通道 |
| `/admin/providers` | 厂商管理 | 新增/停用厂商、加密写入厂商 key（只显示掩码）、查看该厂商 key 列表。协议见下方「厂商地址与协议」（高级设置，保留） |
| `/admin/routes` | 模型路由 | 新增/编辑/启停/删除路由；全局路由与租户专属路由，别名→真实模型；**并可配置模型功能性质**（文本对话 / 图片理解 / 图片生成 / 视频生成 / 语音 / 向量嵌入 / 其他，选项由 `/api/admin/model-kinds` 下发）与**支持的输入模态**（文本 / 图片 / 音频 / 视频多选，选项由 `/api/admin/modalities` 下发），前者展示到用户端「可用模型」，后者决定 auto 智能路由的覆盖匹配；还可配置**能力类型**（chat / 图片生成 / 视频生成，选项由 `/api/admin/capabilities` 下发）、端点路径覆盖与按次点数，见 §2.4；另有 **auto 智能路由卡片**：可选 A「效果 + 速度」/ B「效果 + 费用」智能调度策略、配置定时拨测，并展示按当前策略打分排好的候选池，见 §2.3（高级设置，保留） |
| `/admin/usage` | 用量看板 | 按天/按租户/按模型聚合，含 token、点数与费用，按天有曲线 |
| `/admin/ledger` | 账本流水 | 手动充值、流水列表 |
| `/admin/alerts` | 异常告警 | 余额低、单日用量 3 倍突增、上游 429 激增 |
| `/admin/plans` | 套餐与价格 | 新增可售套餐（点数额度，带字段说明；**每日点数额度 = 月点数 ÷ 20 自动派生，只读**）、套餐列表、模型价格 + **输入 / 输出双客户价倍率**录入（含旧单倍率兜底列）、「一键采用建议倍率」、**方舟通道成本对比与配置指引**（按量 / Agent Plan Small·M·L·Max 四档套餐、逐模型套餐成本与毛利、同月费可换 token、五步配置法与红线，由 `GET /admin/pricing/ark-guide` 下发）、**模型路由 · 参考价提取**（列出路由真实模型名、内置上游原价、建议客户价倍率入/出、通道类型、按量通道亏本红色提醒、未配置提示、一键填入 / 保存 / 一键提取），以及**未配价格兜底**的生效倍率 / 记账成本展示。三个价格表均显示**通道厂商**（即模型路由配置的上游通道编号 `upstream_providers.code`，直接复用 `/admin/pricing/route-models` 已有的 `providers` 字段；不新增表、不按模型名推断，仅运营后台可见，用户端统一白标 `Aiporto 智港`） |
| `/admin/system` | 系统更新 | 查看当前版本、复制一键升级命令、手动回滚说明（不执行系统操作） |
| （用户端独立站点 `frontend-user`） | 首页/注册/登录/模型配置/**可用模型**/**额度用量**/用量账单/套餐/订单 | 登录后默认进入 `/workbench`（模型配置）；`/models` 与 `/workbench` 的「可用模型」区都标注**模型功能性质**（文本 / 图片 / 视频等标签、能力说明、按类型筛选）与**支持的输入模态**（文本 / 图片 / 音频 / 视频彩色徽标）；`/quota` 按月点数/单日点数/RPM/并发四维度展示实时额度与 429 诊断，见 `USER-PORTAL.md`，公网域名 `www.aiporto.net`，容器端口 8082 |

### 重置当天用量（运营口径）

接口在双因素鉴权组内：`GET /api/admin/tenants/{id}/daily-usage` 读当天日点数计数（含统计日期、网关时区、自动重置时刻、口径说明），`POST /api/admin/tenants/{id}/reset-daily-usage` 清零并返回重置前点数。POST 除 `auditWrite` 的通用写留痕外，另落一条 `action=reset_daily_usage` 的业务审计，记下清掉的点数便于追溯。

**口径红线**：只操作 `quota.CreditDayKey` 这一把 Redis key（`gw:cr:day2:<租户>:<日期>`），日期分区按网关容器本地时区（生产 compose 为 UTC），与网关 429 日闸、用户端 `/quota` 的「今日已用」同源，所以重置后两处同步归零。**只重置当天的可用限制，已用总量不变**：月/周期累计、RPM、并发、`usage_logs`、用量看板、账本流水一律不动——这是「放行日额度硬闸」，不是删除消费记录，也不是白送月额度。key 归零后保留当天午夜过期时间，不会跨日残留。重置前应先读一次当前值确认，避免误操作。

### 厂商地址与协议（重要）

网关对外的 API 路径是 `/v1/chat/completions`。转发时会自动识别厂商「API 地址」是否已带版本号（`/v1`、`/v3`、`/v4` 等）：已带版本号的直接拼 `/chat/completions`，裸域名才拼 `/v1/chat/completions`；显式选择「强制无 /v1」的通道也直接拼 `/chat/completions`。

| 厂商 | API 地址（不要带尾部 `/`） | 协议 | 实际请求地址 |
| --- | --- | --- | --- |
| DeepSeek | `https://api.deepseek.com` | 标准 | `https://api.deepseek.com/v1/chat/completions` |
| OpenAI | `https://api.openai.com/v1` | 标准 | `https://api.openai.com/v1/chat/completions` |
| 火山方舟（按量计费） | `https://ark.cn-beijing.volces.com/api/v3` | 标准 | `https://ark.cn-beijing.volces.com/api/v3/chat/completions` |
| 火山方舟 Agent Plan | `https://ark.cn-beijing.volces.com/api/plan/v3` | 标准 | `https://ark.cn-beijing.volces.com/api/plan/v3/chat/completions` |
| 火山方舟 Coding Plan | `https://ark.cn-beijing.volces.com/api/coding/v3` | 标准 | `https://ark.cn-beijing.volces.com/api/coding/v3/chat/completions` |
| 智谱 GLM | `https://open.bigmodel.cn/api/paas/v4` | 标准 | `https://open.bigmodel.cn/api/paas/v4/chat/completions` |

订阅制方舟不支持 `GET /models`，请在后台「真实模型」里手动填 `ark-code-latest` 等套餐内模型名。厂商地址不要填 `/chat/completions`，网关自己会拼路径；改完路由缓存最多 5 秒后生效。

**Agent Plan 的生图 / 生视频是独立端点，不是 `/chat/completions`**（官方 `console.volcengine.com/ark/.../docs/ark/agent-plan-personal-visual-models`）：图片生成 `POST /images/generations`、创建视频任务 `POST /contents/generations/tasks`、查询 `GET /contents/generations/tasks/{id}`、取消 `DELETE /contents/generations/tasks/{id}`。**这些完整 URL 绝不能填进厂商的「API 地址」**——`base_url` 只放版本根（`https://ark.cn-beijing.volces.com/api/plan/v3`），网关会按路由上的「能力类型」拼对应路径；填了完整端点会再拼一次客户端路径必然出错。按量端点 `https://ark.cn-beijing.volces.com/api/v3` 的后半段路径完全相同，因此切换通道只改 Base URL 与 Key。详见 §2.4。

> **订阅套餐端点与按量端点不能混用模型名。** 套餐端点（`/api/plan/v3` / `/api/coding/v3`）只接受套餐支持清单里的模型名；把 `deepseek-flash`、`deepseek-chat` 这类按量别名当作「真实模型」填进去，上游会返回 `404 UnsupportedModel` / `does not support the agent plan feature`（附 `volcengine.com/docs/82379/2366394` 链接），网关原样透传，用户侧表现为「连接失败 404」。这类错误**不是**客户 Key、额度或地址问题。后台「简易设置」在订阅套餐端点的「真实模型」留空时会直接拒绝保存，保存后也会给出合规提醒。改通道时若换了新的真实模型名，务必在「套餐与价格」按该名字配好倍率并跑 `bash scripts/apply-pricing.sh --verify` ①——`internal/routing/routing.go` 按真实模型名关联价格行，漏配会走兜底倍率。官方明确 Agent/Coding Plan 的文本生成模型不可用于对外 API 调用，不建议作为生产上游。

**别名建议直接用厂商官方模型名**（如 `deepseek-chat`、`deepseek-reasoner`、`ark-code-latest`）：这样客户端的 `model` 字段与厂商官方教程完全一致，只需把 Base URL 和 Key 换成 Aiporto 的，所有支持 OpenAI 兼容端点的 Agent 软件都能直接对接。别名只是网关内部路由键，真实模型名仍填在「真实模型」字段。

#### Anthropic Messages 原生协议（Claude Code 直连）

网关另提供 `POST /v1/messages`（及 `POST /v1/messages/count_tokens`），让 Claude Code / CC Switch 等只认 Anthropic 协议的客户端可以**直接把 `ANTHROPIC_BASE_URL` 指向网关**，用同一个 `sk-wb-` Key，流量照常计入限流、路由与计量，不再需要本地协议转换代理。

有两种上游模式，由通道的「协议」字段决定：

| 通道协议 | 上游类型 | 网关行为 | 适用 |
| --- | --- | --- | --- |
| `anthropic_messages` | 上游本身说 Anthropic（如方舟 Agent Plan 的 `/api/plan`、Coding Plan 的 `/api/coding`，**不带 /v3**） | **纯透传**：只改写 `model` 与鉴权头（`x-api-key` / `anthropic-version`），请求体和响应体零转换 | 延迟最低，Claude Code 功能最完整 |
| 标准 `openai_compatible` | OpenAI 兼容上游（DeepSeek、方舟按量版等） | 双向转换：Anthropic 请求 → `chat/completions`，响应（含 SSE 流式、工具调用 `tool_use`/`tool_result`）→ Anthropic 事件序列 | 让 Claude Code 也能用所有已接入的 OpenAI 模型 |

配置要点：

- 原生协议的 Base URL **不要带 `/v3`**（那是 OpenAI 端点），例如 `https://ark.cn-beijing.volces.com/api/plan`；网关会拼成 `/api/plan/v1/messages`。
- 原生协议没有 `/models` 端点，后台「拉取模型」会给出明确提示，请手动填模型名并用「测试连接」验证。
- Claude Code 配置：`ANTHROPIC_BASE_URL=https://gw.aiporto.net`（**不带 `/v1`**，Claude Code 自己拼 `/v1/messages`）、`ANTHROPIC_AUTH_TOKEN=sk-wb-...`、`ANTHROPIC_MODEL` 填网关里的模型名。也可用 `ANTHROPIC_API_KEY` 发 `x-api-key` 头，网关同样接受。CC Switch 里选 Claude Code 供应商按同一地址填。
- **网关域名是 `gw.aiporto.net`，不是 `www.aiporto.net`**：后者是用户中心站点（`user-ui`，nginx 只反代 `/api/`），`/v1/*` 返回 SPA 首页 HTML（200 `text/html`）而非 JSON，客户端会报「地址不通 / 解析失败」。不要给它补 `/v1` 反代；`https://gw.aiporto.net/healthz` 回 `ok` 即说明网关侧正常。
- **带不带 `/v1` 看客户端协议，不是「所有 agent 统一不带」**：OpenAI 兼容客户端（Cursor、Cline、OpenClaw、Continue、Cherry Studio、OpenAI SDK 等）自己拼 `/chat/completions`、`/models`，因此 Base URL 要 `https://gw.aiporto.net/v1`；Anthropic Messages 客户端（Claude Code / CC Switch 的 Claude Code 供应商）自己拼 `/v1/messages`，因此用不带 `/v1` 的根地址。口诀：`填的地址 + 客户端拼的路径` 正好等于 `/v1/xxx`。网关只有 `/v1/*` 通配，OpenAI 兼容侧漏 `/v1` 会 404；Anthropic 侧多带 `/v1` 会变成 `/v1/v1/messages` 被通配接住走 chat 链路（按 OpenAI 格式解析 Anthropic 请求体），不是干净 404。两份客户端的完整对照见 `USER-PORTAL.md` 接入段。
- 客户端鉴权同时兼容 `Authorization: Bearer` 与 `x-api-key`；转发到上游时会替换成该厂商的 Key，不会泄露客户 Key。

> 关于延迟：纯透传省掉了「客户端↔本地代理」一跳和双重协议转换；转换模式只是把转换从 CC Switch 挪到网关，主要收益是链路简化与统一计费，不会改变上游模型的推理耗时。

### 后端接口清单

运营后台（登录两步；除登录接口外全部需要双因素会话 Bearer 令牌）：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| POST | `/api/admin/auth/login` | 第一步：账号密码换 90 秒 challenge，不签发会话 |
| POST | `/api/admin/auth/verify` | 第二步：TOTP 动态码换 8 小时会话，同码不可重放 |
| GET | `/api/admin/tenants` | 租户列表（余额、本月用量、有效 key 数） |
| POST | `/api/admin/tenants` | 创建租户 + 套餐 + 订阅 + API key + 控制台令牌，明文只返回一次 |
| POST | `/api/admin/tenants/{id}/keys` | 为租户签发额外 API key |
| GET | `/api/admin/tenants/{id}/keys` | 租户的 key 列表（无哈希、无明文） |
| PUT | `/api/admin/tenants/{id}/quota` | 设置套餐与限流额度 |
| GET / POST | `/api/admin/plans` | 套餐列表 / 新建或更新套餐（`monthly_token_limit` 字段语义为月度点数额度，同时返回 `monthly_credit_limit`；`daily_token_limit` 由月额度 ÷ 20 后端派生，忽略请求传值） |
| GET | `/api/admin/pricing/ark-guide` | 方舟按量 / Agent Plan 四档套餐的通道成本对比与五步配置指引（唯一真源 `internal/capability/ark_pricing.go`） |
| GET | `/api/admin/system/version` | 当前构建版本（git commit）与升级命令，只读 |
| GET | `/api/admin/usage?group=day\|tenant\|model&tenant_id=&days=` | 用量与费用聚合（含 `credits`） |
| GET | `/api/admin/ledger?tenant_id=` | 账本流水 |
| POST | `/api/admin/recharge` | 手动充值（reference_id 幂等） |
| GET | `/api/admin/alerts` | 三类异常告警 |
| PUT | `/api/admin/pricing` | 录入/更新模型价格与三组倍率：`credit_multiplier`（旧口径兜底）+ `input_multiplier` / `output_multiplier`（v7 客户价，必须成对；`clear_split=true` 显式回退旧口径） |
| GET | `/api/admin/pricing` | 价格列表（含三组倍率、`suggested_input_multiplier` / `suggested_output_multiplier` = 官方按量原价 × k、旧 `suggested_multiplier`、`split_configured`、`customer_coefficient`） |
| GET | `/api/admin/pricing/route-models` | 按真实模型名聚合路由，返回内置上游原价、建议客户价倍率、`channel_kind`（subscription / payg / mixed / none）与 `channel_warning`（按量通道只提示、不自动改价） |
| GET / POST | `/api/admin/providers` | 厂商列表（含活跃 key 数）/ 新增厂商 |
| PUT / DELETE | `/api/admin/providers/{id}` | 修改厂商（地址/协议/启停）/ 归档厂商并停用其 key 与路由 |
| GET / POST | `/api/admin/providers/{id}/keys` | 厂商 key 列表（仅掩码）/ 加密写入新 key（明文只收一次） |
| DELETE | `/api/admin/provider-keys/{id}` | 停用厂商 key |
| GET / POST | `/api/admin/routes` | 路由列表（含 `model_kind` / `capability` / `endpoint_path` / `credits_per_call`）/ 新增路由（可带功能性质、输入模态、能力类型、端点路径覆盖、按次点数；**写入侧做「能力 × 厂商 Base URL」形状校验**，不配套返回 400，填了覆盖路径则 201 带 `warning`，见 §2.4 的「适用通道约束」） |
| PUT / DELETE | `/api/admin/routes/{id}` | 修改路由（厂商/模型/优先级/启停/功能性质/输入模态/能力类型/端点路径覆盖/按次点数；指针字段不传则保持原值，形状校验用「编辑后最终生效」的值）/ 删除路由 |
| GET | `/api/admin/model-kinds` | 模型功能性质清单（code / label / note），后台下拉与用户端筛选共用，文案唯一真源在 `internal/modelkind` |
| GET | `/api/admin/modalities` | 输入模态清单（code / label / note），后台多选与用户端能力徽标共用，唯一真源在 `internal/modality` |
| GET | `/api/admin/capabilities` | 能力类型清单（code / label / note / endpoint / path_template / async / billing / credit_note / client_note / **provider_hint「适用通道」**）与 Base URL 推荐值（Agent Plan 优先、方舟按量次之），唯一真源在 `internal/capability`，见 §2.4 的「适用通道约束」 |
| GET | `/api/admin/auto-route/status` | auto 智能路由只读状态：开关、是否存在运营自建同名路由、当前策略与策略清单、拨测开关/间隔、已登记输入模态、按当前策略打分排好的候选池（别名 / 能力集合 / 倍率 / 效果·速度·省钱·总分 / 拨测样本 / 待适配模态），见 §2.3 |
| PUT | `/api/admin/auto-route/config` | **后台可配置选择**智能调度策略（A `quality_speed` / B `quality_cost`）、定时拨测开关与间隔（60–3600s）；策略白名单校验，非法 400；保存后随路由缓存（默认 5s）生效，无需重启 |
| GET / POST | `/api/admin/channels` | 通道列表（含 Key 掩码）/ 新增通道（自动建厂商、加密 Key、建路由） |
| PUT / DELETE | `/api/admin/channels/{id}` | 修改通道（Key 留空则保留原 Key）/ 删除通道（停用路由、归档 Key 与厂商） |
| POST | `/api/admin/channels/{id}/activate` | 一键切换：同一别名下只启用该通道 |
| POST | `/api/admin/channels/{id}/models` | 用该通道的 Key 拉取上游模型列表 |

网关对外接口（客户 Key `sk-wb-` 鉴权）：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/v1/models` | 列出当前 Key 可调用的全部模型名（OpenAI 标准格式，供 OpenAI SDK / Cursor / OpenClaw 等兼容客户端自动发现；Claude Code 不走此接口）。每条附加 `kind` / `kind_label` 说明功能性质、`input_modalities` / `input_modality_labels` 说明支持的输入模态，标准客户端会忽略；两类查询各自独立轻量走库（与 `AvailableModels` 同过滤条件），失败时静默省略对应字段、不影响主列表；开关打开时额外列出内置虚拟别名 `auto`（智能路由，见 §2.3）；非 chat 能力由 `routing.CapabilityModels` 独立轻量查询补进列表，额外带 `capability` / `capability_label` / `capability_note` / `endpoint` / `credits_per_call`，说明网关会切到哪个上游端点、以及客户端无需改 URL（见 §2.4、§2.4.1） |
| POST | `/v1/chat/completions` | 对话补全，`model` 填上面的模型名（网关内部叫别名），支持 `stream: true`；chat 能力按 token 倍率计费。**把 `model` 换成生图 / 生视频别名即可不改地址直接调用**：网关在 token 预扣前按能力分派到对应上游 URL、按次计费并把响应包成对话格式（§2.4.1） |
| POST | `/v1/messages` | Anthropic Messages 端点，供 Claude Code / CC Switch 直连；按通道协议决定纯透传或双向转换，支持 SSE 流式与工具调用；同样支持按 `model` 分派到能力端点，响应包成 Anthropic `message` 形状 |
| POST | `/v1/messages/count_tokens` | Anthropic token 计数（本地估算，不发上游），避免 Claude Code 长上下文时报错 |
| POST | `/v1/images/generations` | 图片生成，请求体 `model` 填 capability=image_generation 的别名，按次扣点（见 §2.4） |
| POST | `/v1/contents/generations/tasks` | 创建视频生成任务，`model` 填 capability=video_generation 的别名，按次扣点 |
| GET | `/v1/contents/generations/tasks` | 查询视频任务列表（不扣点） |
| GET / DELETE | `/v1/contents/generations/tasks/{id}` | 查询 / 取消指定视频任务（不扣点）；用 `X-Aiporto-Model` 请求头或 `?model=` 锁定与创建时相同的通道 |

#### 排障：400 `InvalidSubscription`

官方错误码（`volcengine.com/docs/6359/1282849`，HTTP 400 / Forbidden / `InvalidSubscription`）：`Your account (<账号 ID>) does not have a valid AgentPlan subscription, or your subscription has expired`，中文即「套餐未订阅或已过期」。生图 / 生视频与订阅套餐端点的文本调用都会遇到，**由上游在校验订阅时拒绝，网关原样透传**（`internal/proxy/endpoints.go` 的 `serveCapability` 只在 2xx 才包装响应，非 2xx 直接 `io.Copy`）。因此它和 `credits_per_call is not configured`（网关本地硬闸）是链路的两个不同阶段：出现本错误说明按次点数、额度、路由都已通过，请求真的发到了方舟。

排查顺序：① 打开报错里的 `console.volcengine.com` 链接，用报错中的账号 ID 核对套餐到期时间与权益状态，过期就续费，控制台状态同步最长约 5 分钟；② 确认续费的是当前调用的账号 / 空间，且用的是该订阅的专属 Key（Agent Plan 与常规方舟按量密钥体系隔离，混用报 401 `AuthenticationError` 而不是本错误）；③ 套餐有效仍报错时，核对套餐是否包含图片生成 / 视频生成能力（能力未包含一般报 403）。**订阅恢复前，改 aiporto 的任何配置都不会让通道可用。** 后台「简易设置 → 测试连接」的 `diagnoseUpstreamStatus` 对本错误给出精确诊断，不会误导运营去改 Base URL 或模型名。

#### 排障：502 `upstream unavailable`

这个错误只表示**网关没能拿到上游的有效响应**（连接失败、响应头超时、客户端提前断开），不是上游返回的 502，也不是客户 Key 无效。

**本版本起网关内置「非流式自动桥接」**：客户端发 `stream:false` 时，网关会向上游改发 `stream:true`，再把 SSE 聚合回标准非流式 JSON。因此带 reasoning 的模型（如 `ark-code-latest`）不会再因「思考太久才返回响应头」而 502，客户端**无需**改 `stream:true`，和 DeepSeek 官网一样只需 Base URL + API Key + Model 三步。

如果仍看到 502，按这个顺序查：

1. **服务器 `.env` 是否残留旧值**。线上实测非流式 `ark-code-latest` 16.8s 就 502，根因是 `.env` 里 `UPSTREAM_HEADER_TIMEOUT=15s` 覆盖了代码默认 `120s`。删除该行或改为 `120s`，执行 `docker compose up -d --force-recreate`（`restart` 不重载环境变量）。
2. **是否已更新到含桥接的版本**：`git fetch origin && git reset --hard origin/main && ./scripts/update.sh`。
3. **上游通道本身**：报错会附带当前实际生效的 `UPSTREAM_HEADER_TIMEOUT` 值。若为连接失败或上游长时间挂起，用后台「简易设置 → 测试连接」核查该通道的上游地址、密钥与配额。注意上游 Key 失效通常会**直接透传 401**（例如 `Authentication Fails`），不是 502，需要运营方到厂商控制台换新 Key。
4. 换一个模型名再试，确认是不是单条通道的问题；`/v1/models` 会列出该 Key 可调用的全部别名。

用户端公开接口（无需鉴权）：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| POST | `/api/user/register` | 发邮箱验证码（密码 bcrypt 哈希，验证码只存摘要） |
| POST | `/api/user/verify` | 核对验证码，创建用户+租户+会话，返回一次性会话令牌 |
| POST | `/api/user/login` | 邮箱密码登录 |
| GET | `/api/user/plans` | 可售套餐列表（含 `monthly_credit_limit`） |
| GET | `/api/user/config` | 公开配置，客户端地址的唯一真源：`api_base_url`（网关根）、`chat_path`、`openai_base_url`（根 + `/v1`，OpenAI 兼容客户端）、`anthropic_base_url`（根，不带 `/v1`，Claude Code / CC Switch 的 Claude Code 供应商）、`messages_path`（`/v1/messages`）。优先取 `PUBLIC_BASE_URL`，未配回退请求 Host；前端不再自行拼 `/v1`。用户端 `/docs` 顶部「配置速查」与 `/workbench` ① 接入配置直接渲染这两类地址，并提示别填用户中心域名 `www.aiporto.net` |
| GET | `/api/user/pay/channels` | 当前启用的支付渠道 |
| POST | `/api/user/pay/alipay/notify` | 支付宝异步回调（RSA2 验签 + 金额比对 + 幂等） |
| POST | `/api/user/pay/wechat/notify` | 微信 v3 回调（平台公钥验签 + AES-GCM 解密） |

用户端登录后（`Authorization: Bearer us-...`）：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| POST | `/api/user/logout` | 登出 |
| GET | `/api/user/me` | 当前用户与套餐 |
| GET | `/api/user/my-plan` | 套餐点数额度、本月点数/token、剩余点数（供 `/workbench` 展示套餐概览） |
| GET | `/api/user/limits` | 用户中心额度面板：月/日点数、RPM、并发**四个维度全部账户级**限额与实时用量、Key 状态、重置时间、429 诊断；直接读 `gw:cr:*`（月/日）、`gw:rpm2:*`、`gw:conc2:*` 硬闸计数器，Redis 不可用时降级到 `usage_logs` 并标 `source=ledger`。另返回 `effective_multiplier`（实际扣点倍率）/ `fallback_multiplier` / `prehold_min` / `prehold_typical` / `blocked_keys`，用于诊断「进度条未满但剩余不足一次预扣」的 `429 daily_credits`。**限额取 `plans`（唯一真源），与 `auth.go` 鉴权同源**；所有查询由登录会话推导租户 |
| GET | `/api/user/usage?days=` | 用户中心用量与账单：本计费周期总览（含点数）、按天、按模型、充值记录；从登录会话推导租户。**`overview.month_credits` 与 `/api/user/limits` 的 `monthly.used` 完全同源**（共用 `currentCycleCredits`：同一 `quota.CreditPeriod` 周期 + 同一 Redis 硬闸计数器），因此「额度与用量」与「账单总览」百分比一致，不再出现「额度没用完、账单 100%」。周期边界由 Go 传入（`$2/$3/$4`），不再用 DB 的 `date_trunc('month', now())`；`credits` 不与 `model_pricing` JOIN，避免同名价格行放大点数。另返回 `billing_period_start` / `monthly_reset_at` / `credits_source` / `ledger_month_credits`（账单口径，仅诊断）。费用与 token 仍是已入账账单口径，与实时点数可能略有差异 |
| GET | `/api/user/usage.csv?days=` | 用户中心按天用量 CSV 导出（含 `credits` 列） |
| GET | `/api/user/models` | 可调用的全部模型（别名/真实模型/厂商/优先级 + `kind` / `kind_label` / `kind_note` 功能性质 + `input_modalities` / `input_modality_labels` 输入模态），与网关 `/v1/models` 同口径；另返回顶层 `kinds` / `modalities` 清单供筛选与图例；每行还带 `capability` / `capability_label` / `capability_note` / `endpoint`（网关内部切到哪个上游端点、客户端不用改 URL）与非 chat 能力的 `credits_per_call`，见 §2.4、§2.4.1；开关打开时额外注入内置虚拟别名 `auto`（标签「智能路由」，见 §2.3）；**`provider` 白标映射为 `Aiporto 智港`**，不下发上游厂商编号（运营后台 `/api/admin/*` 仍见真实 `upstream_providers.code`） |
| GET | `/api/user/upgrade/quotes` | 所有可售套餐的实付报价：高于当前档 `order_kind=upgrade` + 补差价明细，低于当前档 `order_kind=downgrade` + `downgrade.effective_at` / `note`（0 元、下周期生效），同档 / 币种不一致标 `unavailable`；首次购买全额月费。另返回 `billing_period_start` / `monthly_reset_at` / `period_anchored`，以及 `price_source`（`plan` / `order` / `missing`）：**当前套餐月费 <= 0（存量遗留套餐）时，用最近一笔 paid 订单实收金额还原旧套餐月费**并返回 `price_note`；取不到则返回 `warning`，避免「抵扣 ¥0、实付=新套餐全价」被误认为补差价没计算。前端 `/plans` 报价接口失败会显式报错并可重试，不再静默按原价展示 |
| POST | `/api/user/orders` | 下单（服务端判定 `purchase` / `upgrade` / `downgrade`，金额由服务端算出，不接受前端传入；降级 0 元、不走支付渠道，落单即 `paid` 并写 `subscriptions.pending_plan_id` / `pending_effective_at`；升级把计价快照固化进 `orders.upgrade_meta`） |
| GET | `/api/user/orders` | 我的订单（含 `order_kind`：purchase / upgrade / downgrade；纯购买记录） |
| GET | `/api/user/orders/{order_no}` | 订单详情（含支付二维码/转账信息；套餐变更单 `credentials_status=merged`，不显示「领取密钥」，改为引导 `/keys`） |
| POST | `/api/user/orders/{order_no}/cancel` | 取消待支付订单 |
| POST | `/api/user/orders/{order_no}/credentials` | 兼容存量订单的一次性明文领取（新「API Key」页不用，走 `/keys/claim`） |
| GET | `/api/user/keys` | 当前用户 Key 列表（前缀/状态/本月用量/最近使用） |
| GET | `/api/user/keys/claimable` | 是否有待领取的一次性明文 `{claimable, count}` |
| POST | `/api/user/keys/claim` | **全局领取**一次性明文（无需订单号），取完立即清空 `pending_credentials` |
| POST | `/api/user/keys` | 验证密码后**兜底创建**一把 Key（账户已有 active Key 返回 409），明文只返回一次 |
| POST | `/api/user/keys/rotate` | 验证密码后轮换：停用所有 active Key、按当前生效套餐额度签发一把新 Key，并清空未领取旧凭据 |

运营后台新增（复用双因素鉴权）：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/api/admin/user-orders` | 用户端订单列表 |
| POST | `/api/admin/user-orders/{order_no}/confirm` | 对公转账收款确认并开通 |

### 2.1 计费：点数制

**套餐额度的单位是「点数」，不是原始 token。** v7 起客户价按输入 / 输出分开计费：

```
对外系数 k = 0.9（.env 的 PRICING_CUSTOMER_COEFFICIENT）
m_in  = k × 官方按量输入单价
m_out = k × 官方按量输出单价
扣点 = ceil(输入 token × m_in + 输出 token × m_out)
```

`model_pricing` 的 `input_multiplier` / `output_multiplier` 任一为 NULL 时**回退旧口径**
`扣点 = (输入 + 输出 token) × credit_multiplier`，这是灰度与回滚开关。
客户价固定、全通道统一；通道成本差异只沉淀成毛利，不让扣点随路由抖动。

| 环节 | 位置 | 行为 |
| --- | --- | --- |
| **一键配置** | `scripts/apply-pricing.sh` | 服务器执行 `--apply`，按 `PRICING-CONFIG.csv` 一次幂等写入 78 行生产价格倍率 + 三档套餐（¥50 / ¥300 / ¥1,000），带单事务、存量订阅保护与验收自检；默认只读预演、`--verify` 只复核。见 `PRICING-SETUP.md` §4 方式三 |
| 倍率配置 | 后台「套餐与价格」下半页 | 按真实模型名填 `input_multiplier` / `output_multiplier` = `官方按量单价 × k`（默认 0.9，6 位小数），两列必须成对；`credit_multiplier` = `max(1.25 × 输入单价, 输出单价) ÷ PRICING_BASE_COST_PER_1M` 保留作旧口径兜底 / 回滚开关。列表给出 `suggested_input_multiplier` / `suggested_output_multiplier`，「一键采用全部建议倍率」同时刷新两列与旧单倍率 |
| **参考价提取** | 后台「套餐与价格」→「模型路由 · 参考价提取」 | `GET /admin/pricing/route-models` 按 `routing_rules` 的真实模型名去重，关联 `model_pricing` 标出「分开计费 / 旧口径 / 未配置」；额外带出 `channel_kind`（subscription / payg / mixed / none）与 `channel_warning`。**按量通道 × k<1 会亏约 10%**，页面与 `apply-pricing.sh --verify` ⑦ 只提示、不自动改价（⑦ 是「仍会亏本」待办清单，倍率调够不亏下限后自动消失）。上游原价来自编译进后端的内置参考库（`PRICING-CONFIG.csv`），厂商 `/models` 不返回价格。`POST /admin/pricing/bulk` 单事务只为「尚未配置」的生产模型写入，已配置不覆盖，方舟 AFP 仅测算与 `qwen-deep-research` 跳过。页面三个价格表统一显示**通道厂商**（即路由配置的上游通道编号 `upstream_providers.code`），直接取 `/admin/pricing/route-models` 已有的 `providers` 字段，不新增表、不新增厂商映射、不进数据库；无对应路由的价格行显示 `—`，用户端仍统一白标 `Aiporto 智港` |
| 倍率生效 | `routing.routesFor` | 路由缓存 SQL `LEFT JOIN model_pricing`，三组倍率随候选通道一起返回；只有 `input_multiplier` 与 `output_multiplier` **都为正**才置 `Candidate.Split=true`，否则完全回退旧单倍率。非法值收敛到兜底倍率而非低倍率 |
| **未配价格兜底** | `routing.routesSQL` 的 `fb` CTE | 路由放行但价格表无对应真实模型名时，按 `max(PRICING_FALLBACK_MULTIPLIER, 三类倍率最大值)` 扣点、按 `生效倍率 × 0.8` 元/百万 token 写成本快照；**不免费、不亏本、账单不虚高**。后台 `GET /admin/pricing-fallback` 显示当前生效值与 `customer_coefficient` |
| 月度硬闸 | `quota` Redis Lua `gw:cr:month:<tenant>:<YYYYMM>`（存量）/ `gw:cr:cycle:<tenant>:<periodStartUnix>`（新购 · 升级） | 请求前原子预扣点数，用尽返回 `429 quota exceeded: monthly_credits`，**周期结束自动换 key 归零、无需 `DEL`**；请求结束按真实用量校正。周期由 `quota.CreditPeriod` 按 `subscriptions.period_start` 派生：`NULL` 走自然月次月 1 号 `EXPIREAT`，非 NULL 从支付时刻按日历月推进（月末 clamp） |
| 每日硬闸 | `gw:cr:day2:<tenant>:<YYYYMMDD>` | **账户级**：按 tenantID + 日期，零点重置。放行条件是 `已用 + 本次预扣 ≤ 上限`（不是「已用 < 上限」），所以剩余点数不够一次请求时，进度条即使只有 90% 也会返回 `429 daily_credits`。前缀带 `2` 是为了切换瞬间不与旧按 Key 计数混读 |
| RPM / 并发硬闸 | `gw:rpm2:<tenant>` / `gw:conc2:<tenant>` | 同为**账户级**：同一账户所有 Key 共用一个 60 秒滚动窗口与一个并发集合，不再按 `<keyID>` 拆成 N 份。四个维度额度都由 `auth.go` 实时 JOIN `subscriptions → plans` 读取，`api_keys` 三列快照不参与鉴权 |
| 请求预扣 | `proxy.outputPreEstimate` + `quota.EstimateCreditsSplit` | 分开计费：预扣 = `ceil(输入估算 × m_in + min(max_tokens, 4096) × m_out)`；旧口径为 `(输入估算 + 输出估算) × credit_multiplier`。请求结束由 `SettleCredits` 把预扣校正为真实用量。**预扣口径与最终命中口径分别折算**（故障转移可跨越新旧配置），否则计数器会残留差额 |
| 预扣诊断 | `/api/user/limits` → `diagnosis` | 用「今日已入账点数 ÷ token」反算**实际扣点倍率**（今日无成功请求才回退到 `max(PRICING_FALLBACK_MULTIPLIER, 价格表最大倍率)`），据此算典型预扣并标出账户 `daily_blocked`（已用尽 / 剩余不足一次请求）。不能直接用兜底倍率估算——价格表导入后它约为 170（= max(80, 全表最大倍率 170)），仍会把正常 10 倍模型误判成「剩余不足一次请求」。四个维度都按账户汇总，不再逐把 Key 判定 |
| 价格快照 | `usage_logs` | 写入 `credits`、`credit_multiplier_snapshot`、`input_price_snapshot`、`output_price_snapshot`；分开计费请求另写 `input_multiplier_snapshot` / `output_multiplier_snapshot`（旧口径为 NULL）。`v_usage_cost` 优先用快照算 cost，**改价/改倍率不重算历史账单** |
| 余额 | `v_tenant_balance` | 充值/退款/调整 − 已计量费用，只用于展示与告警，不拦调用 |
| **升级副作用** | `internal/userapi/upgrade_effects.go` | 升级单支付成功后 `SETNX gw:upgrade:applied:<orderNo>` 幂等、`DEL gw:auth:v4:<key_hash>` 清鉴权缓存；**不再向月计数器注入任何折算量**——支付时刻写入 `subscriptions.period_start=now()` 后，月计数器按新周期换 key，用量自然归零并给完整新套餐额度。降级单不重开周期、不清零用量、不写 `billing_ledger` 的 0 元流水，只写 `pending_plan_id` / `pending_effective_at`。详见 `PRICING-SETUP.md` §9 |
| **生效套餐表达式** | `internal/billing/planexpr.go` → `EffectivePlanIDExpr` | 网关鉴权、用户端 `myPlan` / `limits` / `upgradeQuotes` / `createKey` / `rotateKey` 共用：`pending_plan_id` 且 `now() >= pending_effective_at` 时用低档，否则用 `s.plan_id`。这是「降级下周期生效」的唯一判定口径 |

列名兼容：`plans.monthly_token_limit` / `api_keys.daily_token_limit` 沿用旧名不改（避免动支付回调与租户创建），语义已是点数；但 **`api_keys` 的 `rpm_limit` / `concurrency_limit` / `daily_token_limit` 三列只是开通快照，不再参与鉴权**——四个维度额度全部由 `auth.go` 实时 JOIN `subscriptions → plans` 读取，计数器按 `tenantID` 分区。`auth.Identity` 带出 `TenantID`（计数器分区）与 `subscriptions.period_start`（`PeriodStartUnix`）。缓存键升到 `gw:auth:v4:*`（v3 缓存存的是按 Key 的快照额度，必须换前缀）；新购 / 升级支付成功后主动 `DEL gw:auth:v4:<key_hash>` 让新周期立即生效。`scripts/migrate-all.sh` 仍会调用 `scripts/sync-credit-counters.sh`，把当前周期已计量点数以 `SET ... NX` 补齐到 Redis，只初始化缺失键。

参考取值与全量倍率表见 `PRICING-STRATEGY.md`（v7 §11）与 `PRICING-CONFIG.csv`：售价仍是 **1 元 = 100 万点**，每点成本上界 0.8 元/百万点；基准 `deepseek-flash` 官方 2.00 / 8.00，v7 客户价倍率 **1.800000 / 7.200000**（k=0.9），旧单倍率 **10.0000** 保留作兜底。三档套餐 5,000 万 / 3 亿 / 10 亿点对应 **¥50 / ¥300 / ¥1,000**。旧的「3:1 混合价 + ¥19.9 / ¥119 / ¥399」与「单一倍率 × 全部 token」都已废弃：后者给输入侧多收约 3 倍。

套餐变更口径：升级补差价（**新套餐全价 − 旧套餐剩余价值抵扣**）、降级下周期生效（`migrations/009_downgrade.sql` 新增 `subscriptions.pending_plan_id` / `pending_effective_at` 并放宽 `orders.order_kind_check`）、支付起算完整计费周期（`migrations/008_billing_period.sql`）与存量单 Key 合并脚本见 `PRICING-SETUP.md` §9 与 `USER-PORTAL.md`「唯一套餐 + 全局 API Key 页」。用户端主导航收敛为 5 个（`/workbench` / `/plans` / `/quota` / `/keys` / `/usage`），`/my-plan` 砍掉并重定向到 `/quota`；订单详情不再领取 Key，改引导到 `/keys`。`/plans` 的升降级报价来自 `/api/user/upgrade/quotes`，`/quota` 的「周期重置」显示当前周期结束时间。旧版 10% 最低计费比例、护栏折算量与 `upgrade_guard` 字段已移除。

### 2.2 模型功能性质（文本 / 图片 / 视频）

用户端要能看懂「这个模型能干什么」，但功能性质既不在价格表也不在上游通道里，因此由**运营在「模型路由」配置**：`routing_rules.model_kind`（`migrations/011_model_kind.sql`，`TEXT NOT NULL DEFAULT 'text'`，幂等、不做任何 `UPDATE` 回填，存量路由自动按「文本对话」展示）。

| 环节 | 位置 | 行为 |
| --- | --- | --- |
| 唯一真源 | `internal/modelkind` | 7 类代码与中文标签 / 能力说明：`text` 文本对话（默认）、`vision` 图片理解、`image` 图片生成、`video` 视频生成、`audio` 语音、`embedding` 向量嵌入、`other` 其他。后台 `GET /api/admin/model-kinds` 与用户端 `/api/user/models` 的 `kinds` 都取这份清单，前端不另写映射表 |
| 配置 | 后台 `/admin/routes` | 新增 / 编辑路由时选类型；写入侧用 `modelkind.IsValid` 白名单校验，非法代码返回 400，不落脏数据；`PUT` 不传 `model_kind` 时 SQL 用 `COALESCE` 保持原值，**启停路由不会把图片模型悄悄重置成文本对话** |
| 下发 | `/api/user/models`、`GET /v1/models` | 每行带 `kind` / `kind_label` / `kind_note`；`/v1/models` 另由 `routing.ModelKinds` 轻量查库（与 `AvailableModels` 完全相同的过滤条件，不改动计费热路径 `routesSQL` 的列数与 Scan 顺序），查询失败时省略这两个字段、不阻断主列表 |
| 展示 | 用户端 `/models`、`/workbench` ②「可用模型」 | 卡片显示彩色类型徽标 + 能力说明 + 输入模态徽标，`/models` 支持按类型筛选、`/workbench` 下拉括号里带类型；同一别名挂多条路由时类型与模态都合并去重，不漏标 |

**输入模态能力集合**（与功能性质正交）：`routing_rules.input_modalities`（`migrations/012_input_modalities.sql`，`TEXT[] NOT NULL DEFAULT '{text}'`，幂等、不回填，存量路由自动「仅文本」），由运营在「模型路由」多选配置（文本 / 图片 / 音频 / 视频），唯一真源 `internal/modality`。写入侧 `modality.NormalizeSet` 白名单校验，非法代码 400；`PUT` 不传该字段用 `COALESCE` 保持原值，**启停路由不会把多模态模型悄悄重置成仅文本**。`/api/user/models`、`GET /v1/models` 与后台 `GET /api/admin/modalities` 同源下发；网关 `routing.ModelModalities` 独立轻量查库（与 `AvailableModels` 同过滤条件，不改 `routesSQL` 计费热路径），供 auto 做覆盖匹配。**迁移必须先于代码部署**，`update.sh` 的顺序天然满足。

功能性质与输入模态**只影响展示、筛选与 auto 智能路由的目标选择**，不参与鉴权与点数计费口径；它描述的是能力而非厂商，不属于白标口径，用户端厂商仍统一 `Aiporto 智港`。图片 / 视频 / 语音等非对话类模型需上游提供对应端点，**接入前必须由运营确认网关协议兼容**，避免用户端标注了能力却调不通。迁移必须先于代码部署（列不存在会让 `/api/user/models` 报 500），`update.sh` 的顺序天然满足。

### 2.3 auto 智能路由（覆盖匹配 + A/B 策略加权打分）

`auto` 是**网关内置的虚拟别名**，不是 `routing_rules` 里的一行：一行路由的语义是「别名 → 单个厂商 + 真实模型」，没有「按场景挑模型」的表达能力。实现放在调用 `Resolve` **之前**，见 `internal/routing/auto.go` 与 `internal/proxy/proxy.go` 的 `resolveAutoModel`。

**核心判断是集合覆盖匹配，不是分类**：请求侧提取「所需输入模态」集合，模型侧由运营标注「支持的输入模态」集合，选 `required ⊆ 模型能力` 的模型；在满足者里由**后台选定的策略**加权打分取最高分。这样才能区分「文本+图片」与「文本+图片+音频+视频」两种能力档位——单一 `model_kind` 表达不了组合，按 kind 分组也回答不了「auto 该用哪个模型」。

**两种可后台配置的智能调度策略**（唯一真源 `internal/autostrategy`，落 `auto_route_config` 单行表）：

| 策略 | 文案 | 打分 |
| --- | --- | --- |
| A `quality_speed` | 智能调度模型，基于「效果 + 速度」双维度智能匹配算力与模型组合 | 效果 × 0.6 + 速度 × 0.4 |
| B `quality_cost`（默认） | 智能调度模型，基于「效果 + 费用」双维度智能匹配算力与模型组合 | 效果 × 0.6 + 省钱 × 0.4 |

「效果」「速度」都不由运营手填、也不按模型名推断，而是由**路由定时拨测实测**（`internal/routing/probe.go`）：按后台配置间隔对每条启用路由发极小、答案可校验的请求，效果 = 近期拨测成功率（含指令遵循校验），速度 = 近期响应延迟在候选池内相对归一化；省钱分由 `model_pricing` 的点数倍率归一化。默认 B 与旧版「最便宜优先」行为衔接；所有候选都还没有拨测样本时拿中性分 50，两种策略都退化为按倍率升序。效果分低于 50 的不健康通道排到健康通道之后，但仍留在池里作覆盖匹配兜底。

| 环节 | 行为 |
| --- | --- |
| 请求侧识别 | `DetectModalities` 解析 `messages[].content` 的 block 类型：`text` / `image_url`·`input_image`·`image` → image / `input_audio`·`audio` → audio / `video_url`·`input_video`·`video` → video；同一份解析覆盖 OpenAI 与 Anthropic 两个端点，识别不到兜底 `{text}`。可用 `X-Aiporto-Kind` 请求头显式指定（逗号分隔，兼容旧值 `vision`→image），该头列入 `copyRequestHeaders` 跳过名单，不透传上游 |
| 模型侧能力 | `routing_rules.input_modalities`（012 迁移）由运营在 `/admin/routes` 多选配置，读取侧 `modality.NormalizeSet` 兜底 `{text}`；`ModelModalities` 独立轻量 SQL 随 `routesFor` 同 TTL 刷新，不改 `routesSQL` 计费热路径、不给每次请求加查询 |
| 目标挑选 | `pickAutoCandidates` → `RankAutoPool` 构建按当前策略「总分降序、倍率升序、别名升序」排好的候选池（`AutoCandidate{别名, 成本, 能力集合, 效果/速度/省钱/总分, 样本数, 健康闸}`），`AutoAlias` 顺序找第一个 `modality.Covers(capabilities, required)` 的别名。成本键优先 `input_multiplier`、回退旧 `credit_multiplier`。后台状态卡片复用同一个 `RankAutoPool`，与网关挑选顺序完全同源。**候选池完全数据驱动、无任何模型名或模态白名单**：后台新增模型并勾好输入模态、配好价格，`ROUTE_CACHE_TTL`（默认 5s）刷新即自动入池参与匹配，首轮拨测后拿到实测评分；`TestPickAutoCandidatesFutureModalities` 锁死这个性质 |
| 不覆盖时 | **明确报错** `ErrAutoNoTarget`（404），绝不静默挑一个不支持该模态的模型——那只会让上游回一个莫名的 4xx，最难排查 |
| 计费 | **零改动**：只改「交给 `Resolve` 的名字」，不改 `model` 本身。候选自带按真实模型名 join 的倍率，预扣用 `candidates[0]`、结算用实际命中的 `used`，`SettleCredits` 已支持两者倍率不同，因此点数天然按实际切换到的模型计算 |
| 账单与回显 | 用量日志 `model_alias` 仍是用户填的 `auto`，`model_resolved` 是真实模型名；`X-Aiporto-Auto-Model` 响应头回显选中的别名，便于复现排查 |
| 列表注入 | `GET /v1/models` 与 `/api/user/models` 额外列出 `auto`（`kind=other`、标签「智能路由」、`input_modalities` 为已登记模态）；运营自建了同名真实路由时以运营配置为准（`ErrAutoOff`），不注入也不接管 |
| 端点能力真源 | `routing.autoSupportedModalities` + `EnableModalities` / `SupportedModality` / `SupportedModalities`，默认只登记端点能承接的 `text` / `image`；后台状态接口的 `supported_modalities` 与每个候选的 `pending` 都取这份，不各写一份清单 |
| 策略配置 | `PUT /api/admin/auto-route/config` 保存 A/B 策略、拨测开关与间隔；`autostrategy.SelectSQL` 是网关 / 后台 / 用户端共用的读取口径，`LoadAutoConfig` 失败回退默认 B。保存后随路由缓存（默认 5s）生效，**无需重启** |
| 定时拨测 | `internal/routing/probe.go` 对每条启用的 **chat 能力**路由发极小可校验请求（非对话能力走 §2.4 独立端点，不参与拨测），指数平滑累积 `route_probe_results`（013 迁移）；开关与间隔来自配置表，默认开启、300s、并发 4、单条 12s 超时。**不写 usage_logs、不扣客户点数、不进账本**，只更新评分表 |
| 开关 | `.env` 的 `AUTO_ROUTE_ENABLED`（默认 `true`），改后重启网关；后台 `/admin/routes` 的「auto 智能路由」卡片与 `GET /api/admin/auto-route/status` 展示开关、当前策略与策略清单、拨测设置、按策略排好的候选池（含各维度分数与拨测样本），以及「已就绪 / 已入队 · 音频/视频 待端点适配 / 效果偏低」状态 |

**端点边界与「后来加模型」的设计（重要）**：auto 只作用于对话链路（`/v1/chat/completions` 与 `/v1/messages`），上游路径原样透传、token 从响应 `usage` 里取；§2.4 的生图 / 生视频是另一套独立端点与按次计费，不进 auto 候选池。注意「auto 的自动切换」与「按模型名自动切上游 URL」是两件事：前者只在 chat 池里选模型，后者由 §2.4.1 的统一分派器按能力类型完成，两者都不要求客户端改地址。音频 / 视频**输入**（对话里的多模态输入）需要上游端点与网关协议兼容，现在接不住；请求真的需要未登记模态时返回 400 明确报错（`ErrAutoUnsupportedModality`），**绝不静默落到只支持文本的模型上**。注意这与「输出侧生成视频」是两件事：生视频模型上架后走 `/v1/contents/generations/tasks`，不属于 auto 的能力闸范围。**在对话地址上用 `auto` 发生图 / 生视频请求不会报错，而是被交给某个 chat 模型、由它回一段文字**（典型如「我不能直接给你 png/jpg 文件，但可以给你 SVG 源码」）——这是能力边界不是故障，网关无法在 chat 入口可靠猜测输出意图。`/v1/models` 的 `auto` 项因此明确标 `capability='chat'` 并附 `capability_note`（唯一真源 `internal/capability.AutoCapabilityNote`），客户端按该字段判断时提示「模型没有生图功能」是正确结论，文案同时给出两种正确用法。**原生能力端点上 `auto` 可用**：`capabilityLookupAlias` 把 auto 折算成空别名，`capabilityRoutesSQL` 的 `$3::text = ''` 分支返回该能力下按「租户专属优先 → priority → alias → key.priority」排好的全部候选，`serveCapability` 只取第一条，并把选中别名回写到 `X-Aiporto-Capability-Model` 与 `X-Aiporto-Auto-Model`；能力由端点 `defaultCap` 确定，不做任何 prompt 意图猜测，chat 链路与计费口径零改动；若运营自建了名为 `auto` 的真实能力路由，则精确匹配优先、不折算空别名（与 chat 链路 `ErrAutoOff` 一致）。空别名会解出多条候选，明文 Key 在请求结束时对全部候选清空。

这里刻意把**两件事解耦**，保证「以后后台增加模型，auto 也能自动把新模型算入队列」：

1. **加模型是运营的日常操作，不需要改代码。** `pickAutoCandidates` 与后台 `autoRouteStatusSQL` 都按 `input_modalities` 动态取能力集合，没有任何模型名 / 模态白名单；运营在 `/admin/routes` 新增路由、勾好支持的输入模态并在「套餐与价格」配好倍率后，新模型最迟一个缓存周期就进入候选池，状态卡片自动多出一行并按倍率参与覆盖匹配。`internal/modality` 的 4 类清单、用户端 `modalities` 与能力徽标也已包含 audio / video，新增模型无需动前端映射。
2. **能不能真的被选中，由端点能力表决定，而不是把模态种类写死在 auto 里。** `autoSupportedModalities` 默认只登记 `text` / `image`；标注了 audio / video 的模型虽已入池，状态卡片标「已入队 · audio/video 待端点适配」，请求需要这些模态时 `SupportedModality` 拒绝放行。将来适配音频 / 视频输入端点后，只需在 `cmd/gateway/main.go` 调一次 `routing.EnableModalities(modality.Audio, modality.Video)` 登记能力：候选选择、场景放行、后台状态卡片、用户端清单全自动跟进，`auto.go` 的挑选逻辑和计费链路一行都不用改。`X-Aiporto-Kind` 显式覆盖已采信全部已登记模态代码，补端点后无需重写识别层。

**因此**：支持图片等多模态**输入**的对话模型上架后会自动出现在 auto 候选池里，这不是设计限制，只是还没上架；上架到能真正调用之间，还差一次输入端点适配，这与「自动入队」不是同一件事。当前 78 行价格表里没有任何 image / video 类输出模型（唯一的 `qwen3-vl-plus` 属图片理解）；已上架的生图 / 生视频模型按 §2.4 走独立端点与按次计费，不会误入 auto 候选池；后续新增同理。

两个需要向用户说明的边界：没有模型能覆盖所需模态时明确报错而非回落文本；故障转移切到更贵的模型时，结算按实际命中模型扣点，因此 auto 是「尽量选便宜」而非「锁定最低价」。计费周期、四维度额度与白标口径都不受 auto 影响。

### 2.4 能力端点：生图 / 生视频（2026-12-14，014 迁移）

**问题**：火山方舟 Agent Plan 的图片生成与视频生成不走 `/chat/completions`，而是版本化 Base URL 之后的独立路径：图片 `POST /images/generations`；视频 `POST /contents/generations/tasks` 创建异步任务、`GET /contents/generations/tasks/{id}` 轮询、`DELETE /contents/generations/tasks/{id}` 取消（官方「视觉模型」文档）。按量端点 `/api/v3` 的后半段路径**完全相同**。

**配置模型（两层正交）**，这是「怎样配置进去才合理」的答案：

| 层 | 配在哪 | 填什么 |
| --- | --- | --- |
| ① 厂商层（版本根） | `upstream_providers.base_url`，在「厂商管理」配 | `https://ark.cn-beijing.volces.com/api/plan/v3`（主力，Agent Plan 专属 Key）或 `https://ark.cn-beijing.volces.com/api/v3`（少数按量通道）。**绝不填完整端点 URL**：`proxy.go` 的转发是 `base_url + 路径`，填完整 URL 会再拼一次客户端路径 |
| ② 路由层（能力路径模板） | `/admin/routes` 每条路由的「能力类型」+ 可选「端点路径覆盖」+「按次点数」 | 选 `image_generation` / `video_generation`，路径模板由 `internal/capability` 内置；只有上游路径不同才填相对路径（以 `/` 开头，不能带 `://`） |

因为每条路由自己指向厂商，「大部分走 Agent Plan、少数走按量」可以逐条混配；切换通道只改 Base URL 与 Key，路径模板一行都不用动。官方还明确要求 Agent Plan 必须用**专属 API Key**（其他方舟 Key 会调用失败或产生后付费额外费用），且文本生成模型不可用于对外 API 调用、非 AI 工具里用专属 Base URL 与 Key 可能被判定为滥用导致套餐停用或账号封禁——当前口径是**大部分通道走 Agent Plan**、少数高单价通道按量，`subscriptionChannelWarning` 已给同样提醒；两层配置让将来调整比例时零代码改动。

| 能力 | 网关对外端点 | 上游路径模板（相对 base_url） | 计费 |
| --- | --- | --- | --- |
| `chat`（默认） | `/v1/chat/completions` | `/chat/completions` | token 倍率（`model_pricing`） |
| `image_generation` | `/v1/images/generations` | `/images/generations` | 按次固定点数（`credits_per_call`） |
| `video_generation` | `/v1/contents/generations/tasks` + `/{id}` 查询/取消 | `/contents/generations/tasks` + `/{taskID}` | 按次固定点数，**仅创建时扣** |

**适用通道约束（写入侧形状校验，2026-12-15）**：上面两种非 chat 能力的**内置路径模板与请求体 / 响应适配都是火山方舟专属**（方舟 `/api/plan/v3`、`/api/coding/v3`、`/api/v3` 版本根），其它服务商没有这个限制，也没有对应的路径形状——保持 `chat`（对话与文本生成）即可，行为完全不变。为避免运营误把能力挂到不兼容的通道上、等客户调用时才拿到拼坏的上游地址，`POST/PUT /api/admin/routes` 现在做一次「能力 × 厂商 Base URL」校验，唯一真源是 `internal/capability/shape.go` 的 `InspectChannelShape`（`IsArkVersionRoot` 只认官方 `ark.*.volces.com` 域名 + 已知版本根路径）：

| 情况 | 结果 |
| --- | --- |
| `chat` 能力，任何厂商 | 直接放行，不检查（其它服务商没有这个限制） |
| 非 chat + 方舟版本根 | 放行，无提示（内置模板或覆盖路径都可以） |
| 非 chat + 非方舟 + 用内置模板 | **400 拒绝保存**，错误信息给出两种修法：换方舟版本化端点并绑专属 / 按量 Key，或填「端点路径覆盖」 |
| 非 chat + 非方舟 + 填了「端点路径覆盖」 | 允许保存，响应带 `warning`「配置提醒」：路径能改，但请求体形状仍是方舟格式，真正可用需先做端点适配 |

`PUT` 用「编辑后最终生效」的值判断：`capability` / `endpoint_path` 不传时读 DB 现值，**启停路由不会因为是别的厂商就突然把已有生图路由拦下来**；查询失败一律跳过检查、交给后续 UPDATE 报错，保持原有行为。`GET /api/admin/capabilities` 每条能力新增 `provider_hint`（适用通道），后台「能力端点配置」卡片多一列「适用通道」并给出上述约束说明；保存返回的 `warning` 在页面顶部显示成「配置提醒」，前端不另写判断。请求体适配文件是 `internal/capability/adapt.go`，将来接其它厂商的生图 / 生视频需要先在那里补适配，不能只改路径。`provider_hint` **只在运营后台** `/api/admin/capabilities` 下发；用户端 `/api/user/models` 与网关 `/v1/models` 仍用各自精简结构体，不带该字段、也不下发任何真实厂商名，白标 `Aiporto 智港` 不变。

**「功能性质 × 能力类型」一致性提醒（2026-12-15）**：`model_kind`（功能性质）只是用户端「可用模型」的展示 / 筛选标签，`capability`（能力类型）才是网关对外端点、上游路径与计费方式的分流闸，两者正交。**只改功能性质不会让任何 URL 变化**——客户端调用地址固定 `/v1/chat/completions`（§2.4.1），后台路由列表「能力 / 端点」列的网关对外端点、以及网关内部用 `capability.UpstreamURL` 拼出的上游地址，都只由能力类型（与端点路径覆盖、厂商 Base URL）决定。运营把功能性质标成「图片生成 / 视频生成」却没把能力类型切过去时，用户端会出现「图片生成」标签配 `/v1/chat/completions` 端点的自相矛盾展示，且调用真的走 chat 链路。现在 `POST/PUT /api/admin/routes` 用 `internal/capability/shape.go` 的 `InspectKindCapability` 做**只提醒不阻断**的一致性检查（唯一真源）：标签与能力错配时响应带 `warning`，点明「要改的是能力类型」；能力切了标签没跟上时提醒同步标签。`PUT` 同样用「编辑后最终生效」的值，纯启停 / 改优先级不触发。多条提醒在后台用 `pre-line` 分段显示。

### 2.4.1 模型名即路由：客户端 URL 不变

上表是**网关内部**的分流，不是让客户改配置。用户在自己 agent 里把 `model` 单独切到生图 / 生视频模型时，网关会按模型名自动把它改投到对应能力的上游 URL；**Base URL 与 `/v1/chat/completions` 都不用改**，也没有 302 重定向。这样「切模型」和「切地址」解耦，agent 里只维护一个 aiporto 地址。

| 点 | 做法 |
| --- | --- |
| 能力判断 | `cacheEntry.capabilities`（别名 → 能力）由 `capabilityIndexSQL` 在 `routesFor` 装载时一次查出，与路由共用 `ROUTE_CACHE_TTL`；`Router.CapabilityOf` 在缓存内 O(1) 判断，**缓存命中不给单次请求加任何 SQL**，也不改 `routesSQL` 的列数与 Scan 顺序。后台改能力类型 / 停路由最多 5s 生效 |
| 统一分派 | `internal/proxy/dispatch.go` 的 `dispatchCapability` 插在鉴权读 body 之后、`parseRequest`（token 估算 / 预扣）之前，`ServeHTTP`（OpenAI）与 `ServeMessages`（Anthropic）两个入口都接了它。返回 chat 能力的模型原样走原链路，行为零变化；非 chat 交给 `serveCapability` |
| 请求体适配 | `capability.AdaptBody` 幂等：客户端只换 model 时 body 还是 `messages`，会被补成生图的 `prompt` / `image` 或生视频的 `content[]`（含图生图 / 图生视频的图片块），并删掉 `stream` / `max_tokens` 等 chat 专属字段；已经是 OpenAI images API 或方舟原生格式（带 `prompt` / `content`）则原样放行。`size` / `duration` / `resolution` 等参数保留透传 |
| 响应适配 | 从 chat 入口分派来的**成功**响应由 `capability.AdaptResponse` 包成 `chat.completion`（`StyleOpenAI`）或 Anthropic `message`（`StyleAnthropic`）：图片给可渲染的 markdown，视频任务给状态 + 原始 JSON + 轮询提示；原始对象完整放在 `aiporto_capability` 附加字段，标准客户端忽略、需要解析 `id` / `data` 的程序不丢数据。上游报错原样透传 OpenAI 风格 `error` |
| 任务轮询 | 仍在原 URL 上：带 `X-Aiporto-Task-Id`（或 `?task_id=`）即转 `GET` 查询，加 `X-Aiporto-Task-Action: delete` 转取消，`action=list` 转列表，均不扣点。控制头与 `X-Aiporto-Model` 一样列入 `copyRequestHeaders` 跳过名单；`X-Aiporto-Capability-Model` / `X-Aiporto-Capability` 回显选中别名与能力 |

`migrations/014_capability_endpoints.sql` 幂等给 `routing_rules` 加 `capability`（默认 `chat`，存量行为不变，不回填）、`endpoint_path`（NULL = 内置模板）、`credits_per_call`（0 = 未配置），**迁移必须先于代码部署**。`internal/capability` 是能力代码、路径模板、中文文案（含 `client_note`「要不要改 URL」与 `provider_hint`「适用通道」）、Base URL 推荐、校验与「能力 × 厂商」形状判断（`shape.go`）的唯一真源，`GET /api/admin/capabilities` 下发，前端不写映射。

实现要点：

| 点 | 做法 |
| --- | --- |
| 端点分流 | `internal/server/server.go` 在通配 `/v1/*` 之前注册 5 条能力路由；`internal/proxy/endpoints.go` 的 `serveCapability` 与 chat 的 `ServeHTTP` 完全分开：不解析 `messages` 做 token 估算、不做 SSE 聚合 / 协议转换、不做故障转移（异步任务 ID 绑定通道）。原生端点与 §2.4.1 的分派器共用同一条 `serveCapability`，由 `capabilityRequest` 传递已鉴权上下文 |
| 路由解析 | `routing.ResolveCapability` 用独立轻量 SQL 按 `(capability, 别名)` 找路由并解密 Key；`capability.UpstreamURL` 拼 `base_url + 路径模板`，**不调用** `util.UpstreamPath`，也不改 `routesSQL` 的列数与 Scan 顺序 |
| 能力闸 | `routesSQL`、`probeTargetsSQL`、`autoProbeScoresSQL`、`autoRouteStatusSQL` 都加 `capability = 'chat'`：生图 / 生视频路由不进 chat 计费、不被拨测器按对话探针误判、不参与 auto 候选池；`TestCapabilityGateIsChatOnly` 锁死 |
| 按次计费 | `quota.AcquireFixedCredits` 复用同一段 Lua（日 / 月额度闸、RPM、并发占位一致），`SettleCredits` 在**上游受理成功**时按 `credits_per_call` 落账、失败全额退回；写一条 `usage_logs`（`credits` = 实际点数、`credit_multiplier_snapshot` = 0、token 列为 0）。与 token 倍率 / `model_pricing` 完全无关 |
| 异步任务 | 视频创建成功后扣一次，查询 / 列表 / 取消不扣；响应头 `X-Aiporto-Capability-Model` 回显选中别名，后续轮询用 `X-Aiporto-Model` 请求头或 `?model=` 带上它锁定同一条通道。仍用原对话地址时见 §2.4.1 的 `X-Aiporto-Task-Id` / `X-Aiporto-Task-Action`。所有 `x-aiporto-*` 控制头列入 `copyRequestHeaders` 跳过名单，绝不透传上游 |
| 按次点数配置 | 套餐通道按 **AFP 抵扣系数**（图片按输入 / 输出图张数与像素档，视频按消耗 token × 系数）、按量通道按元/张或元/M token × `usage.completion_tokens`；**只有图片没有 token 概念**。唯一真源 `internal/capability/credits.go` 给出换算公式与官方档位参考，留 0 时网关明确拒绝调用，不免费放行，见 §2.4.2 |
| 用户可见 | `/api/user/models`、`GET /v1/models` 与用户端 `/models` 增加 `capability` / `capability_note` / `endpoint` / `credits_per_call` 字段，其中 `capability_note` 明确「客户端 URL 不用改，只换 model」；标签文案仍取自 `internal/capability`，白标 `Aiporto 智港` 不变 |

**上线步骤**：跑完整 `bash scripts/update.sh`（含 014 迁移，迁移先行）→ 在「厂商管理」确认 Base URL 是版本根并绑对专属 / 按量 Key → 在「模型路由」给生图 / 生视频路由选能力类型、按需填端点路径覆盖、配按次点数 → 用 `X-Aiporto-Capability-Model` 与账单核对一次创建 + 轮询链路。后台「能力端点配置」卡片会列出 Base URL 推荐值、三种能力的路径模板、各自「适用通道」与按次计费说明；若把生图 / 生视频能力挂到非方舟厂商，保存会被拒绝并提示改法（见 §2.4 的「适用通道约束」）。**按次点数是最容易漏填的一格**：留 0 时网关会明确拒绝调用（`credits_per_call is not configured for this capability route`），不是上游故障；运营后台各表单的填空现在都有可见字段名与一句说明（`frontend/src/components/Field.jsx` 统一外壳，复用「新增可售套餐」的 `.field` 样式），不再只靠 placeholder 猜参数。

### 2.4.2 按次点数换算（官方价格核对，2026-12-15）

官方两份价格口径不要混用：

| 来源 | 通道 | 图片 | 视频 | 文本 |
| --- | --- | --- | --- | --- |
| [火山方舟「模型价格」](https://docs.volcengine.com/docs/ark/model-pricing?lang=zh) | 按量 `/api/v3` | 元/张（如 `doubao-seedream-5-0-lite` 0.22 元/张） | 元/M token × `usage.completion_tokens`（分分辨率 / 是否含视频输入；含价格示例元/个、元/秒） | 元/M token，另有输入长度分段、高峰/空闲时段、缓存命中、常规 / 低延迟 / 低优 / 批量推理四套单价 |
| [Agent Plan「套餐内 AFP 抵扣规则」](https://ark.volcengine.com/region:cn-beijing/docs/agent-plan-personal-afp-credits-billing-rules) | 订阅 `/api/plan/v3` | `∑(输入图张数 × 系数) + ∑(输出图张数 × 系数)`，按像素档分档 | `消耗 token / 10,000 × 抵扣系数`，按分辨率 / 是否含视频输入分档 | `(输入 token × 系数 + 输出 token × 系数) / 10,000` |

**结论：只有图片是「没有 token 概念」**；视频在两种通道下都以 token 用量为基础。此前文档写「官方生图 / 生视频按积分抵扣系数计费、没有 token 概念」不够准确，已按上表更正。

换算公式（Agent Plan 四档统一 `1 AFP = 0.002 元`，本项目 `1 元 = 100 万点`，成本上界 0.8 元/百万点）：

```
1 AFP = 2,000 点
保本点数   = AFP 系数 × 2,000
建议点数   = 保本点数 ÷ 0.8   （覆盖 20% 毛利）
```

图片档位参考（`internal/capability/credits.go` 为唯一真源，`GET /api/admin/capabilities` 的 `per_call_price_hints` 下发到后台「能力端点配置」卡片）：

| 模型 | 条件 | 抵扣系数 | 保本点数 | 建议点数 |
| --- | --- | --- | ---: | ---: |
| `doubao-seedream-5.0-flash` | 每张成功生成的输出图 | 60 AFP/张 | 120,000 | **150,000** |
| `doubao-seedream-5-0-pro` | 单图 ≤ 2.61M 像素 | 150 AFP/张 | 300,000 | 375,000 |
| `doubao-seedream-5-0-pro` | 单图 > 2.61M 像素 | 300 AFP/张 | 600,000 | 750,000 |
| `doubao-seedream-5-0-pro` | 图层拆分 > 2.61M 像素 | 150 AFP/张 | 300,000 | 375,000 |
| `doubao-seedream-5.5` | 输出 ≤ 2.61M 像素 | 65 AFP/张 | 130,000 | 162,500 |
| `doubao-seedream-5.5` | 2.61M < 像素 ≤ 4.63M | 115 AFP/张 | 230,000 | 287,500 |

输入图另算：`doubao-seedream-5-0-pro` 首张免费、第 2 张起 10 AFP/张（约 2.5 万点/张）；`doubao-seedream-5.5` 25 AFP/张（约 6.25 万点/张）。网关按次只扣一个固定点数、无法复现按张累加，因此按最高输出档定，多图输入场景需自行上调。

视频不能直接套上表：最高抵扣系数是 `doubao-seedance-2.5` 的 1080p 不含视频 385（480p/720p 不含视频 350，4K 不含视频 130——系数更低但 token 用量按像素面积涨）。先按官方价格示例估算目标规格的单条视频成本，再乘 `100 万点/元 ÷ 0.8` 填成固定点数。官方仅对**成功生成**的图片 / 视频计费，与网关「上游受理成功才扣一次、失败全额退回」一致。

> 官方价格会变（AFP 规则页标注更新时间 2026-12-15，且部分文本模型有限时折扣系数）。改价时只更新 `internal/capability/credits.go` 的档位表与 `PRICING-CONFIG.csv` 的生产行，不要改网关计费代码。

## 3. 两条硬约束怎么保证

**租户隔离**：运营侧控制台令牌在中间件里解析成 `tenant_id`；`www` 用户中心则由登录会话中的 `user_id` 查 `tenants.owner_user_id` 推导 `tenant_id`，两者都写进 request context。所有相关 SQL 常量都以 `$1` 接收这个 id，并带 `WHERE tenant_id = $1`；前端传来的 `tenant_id` 参数一律不参与查询。单元测试 `TestConsoleQueriesHaveTenantFilter`、`TestUserUsageQueriesHaveTenantFilter` 与 `TestUserLimitsQueriesHaveTenantFilter` 会逐条检查。

**CSV 脱敏**：导出走白名单结构体 `UsageExportRow`，字段只有 request_id、时间、模型、路径、token 数、状态码、耗时、费用。代码里没有 prompt 正文字段，因此不可能把 prompt 写进 CSV；`TestCSVExportAllowlist` 校验表头与禁用字段。

写操作审计与双因素登录的实现细节见 `SECURITY.md`。

## 4. 从零跑起来（按顺序做）

1. 完成 `CONFIG-CHECKLIST.md`，确保项目根目录有填好的 `.env`。
2. 启动数据库和 Redis：
   ```bash
   cd aiporto
   docker compose up -d
   ```
   老数据卷还要补三个迁移，命令见 `DEPLOYMENT.md` 第 6 节。
3. 启动 Go 网关（**必须在项目根目录执行**，程序读当前目录的 `.env`）：
   ```bash
   go run ./cmd/gateway
   ```
   看到 `aiporto listening on :8080` 即成功。
4. 新开一个终端，初始化前端依赖（只需一次）：
   ```bash
   cd aiporto/frontend
   npm install
   ```
5. 启动界面：
   ```bash
   npm run dev
   ```
   看到 `Local: http://127.0.0.1:5173/` 即成功。
6. 浏览器打开 `http://127.0.0.1:5173/admin`，在页面顶部输入 `ADMIN_USER` + `ADMIN_PASSWORD`，点「下一步」，再输入验证器里的 6 位动态码，点「登录」。会话只存在 sessionStorage，关闭标签页需重新登录。
7. 在「套餐与价格」录入套餐（额度填**点数**）和每个真实模型的价格 + 点数倍率；在「租户与 key」创建租户，**立刻复制显示的 API key**（只签发客户 Key，明文只显示一次）。注册用户从 `www.aiporto.net` 登录，在「用量账单 / API Key」页查看自己的数据；运营方核对单租户数据请用「用量看板 / 账本流水」按租户筛选。

> 如果只想看界面不启后端，可以 `npm run build` 生成静态文件，但页面会报「请求失败」，因为没有 API。本项目不提供假数据模式，避免误把演示数据当成真实账目。

## 5. 费用为什么可能是 0

`usage_logs.cost_amount` 在 MVP 阶段恒为 0。现在由视图 `v_usage_cost` 计算费用：**模型名必须与 `usage_logs.model_resolved` 一致**，且优先使用调用时写入的 `input_price_snapshot` / `output_price_snapshot`（价格快照）；只有升级前的旧记录（快照为 NULL）才回退到当前 `model_pricing` 表。价格表为空时费用显示 0，不影响 token 统计、点数扣减和限流。

同理，点数取 `usage_logs.credits`（调用时按倍率固化），升级前的历史记录回填为原始 token 数（按 1 倍计），并按当时价格表补齐快照，避免升级后改价重算历史。

## 6. 自测结果（2026-11-23，本轮实际执行）

| 跑了什么 | 实际输出 |
| --- | --- |
| `go mod tidy` | 下载已有依赖完成，无报错 |
| `go build ./...` | `BUILD_OK` |
| `go vet ./...` | `VET_OK` |
| `go test ./...` | `ok aiporto/internal/consoleapi 0.795s`；`ok aiporto/internal/util 1.507s`；其余包无测试文件；`TEST_OK` |
| `npm run build`（Vite 5.4.21） | `✓ 49 modules transformed`，`✓ built in 1.66s`，产物 `dist/index.html` + CSS 3.23kB + JS 190.63kB |
| `bash scripts/check-redaction.sh` | 六项全部 PASS（正文列、前端 key、日志、审计 detail、租户过滤、无 Basic Auth） |

本轮修复的三处问题：`exportBill` 里 CSV writer 覆盖了响应写入器 `w`（编译错误）；TOTP 测试向量误用了 RFC 文档的 8 位码而实现是 6 位（测试失败）；`.env.example` 缺 `POSTGRES_*`、开发编排缺 003 迁移挂载（部署一致性）。

**没有跑的**：需要真实 PostgreSQL / Redis / 上游 key 的集成场景，以及 200 并发压测。原因是你还没有填真实配置和上游凭据（见 `CONFIG-CHECKLIST.md`）。填完后按 `LOADTEST.md` 跑，结果记入 `ACCEPTANCE.md` 第 20 条。
