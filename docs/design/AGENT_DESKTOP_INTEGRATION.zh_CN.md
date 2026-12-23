wo# NovaMaaS Agent 桌面端接入设计与开发分工

**实施范围**　novapath 个人账号、浏览器授权、内置模型、双协议推理和轮次用量。本文覆盖完整接入方案，各模块的交付进度见下表。

| 模块 | 当前实现 |
| --- | --- |
| A、B | 已实现专属 Key、授权码换票、独立桌面会话、刷新与退出 |
| C | 已提供资料、额度和摘要查询。纯钱包暂以 `creditsLimit=0` 表示没有周期上限，待确认项见第 11 节 |
| D | 已实现可用模型和价格目录。首版仅下发真实模型，预设解析返回未启用提示 |
| E | 已接入 OpenAI 和 Anthropic 推理、专属 Key 权限校验、渠道分发、计费和请求追踪，待真实客户端联调 |
| F | 已实现会话标题按版本同步、按 Trace 查询请求及消费日志，待真实客户端联调 |
| G | 已在原登录页接入授权回跳。Agent 设置独立管理专属 Key，API 密钥页仅管理普通 Key |

**协议基线**　LobsterAI 仓库的 `docs/server-integration/novamaas-api.md` 和 `docs/server-integration/novamaas-openapi.yaml`（OpenAPI 3.0.3，接口版本 2.1.0）。沿用全部 13 条客户端接口的路径、方法、请求头、字段、类型和响应格式。下文另列的 Web 授权和设置接口只供控制台使用。

## 1. 用户如何使用桌面端

用户用已有 NovaMaaS 账号登录 novapath，直接选模型、发消息、查看每轮费用。用户无需先到控制台复制密钥。管理员继续使用现有分组和渠道管理模型，用户可以在控制台的「我的 Agent」页限制桌面端可用的模型和消费额度。

### 1.1 从登录到查看消费

以一位只有钱包余额的用户为例。控制台显示余额 50 元，用户把桌面端专属 Key 的可用额度限制为 10 元，只允许模型 A。以下金额和模型名称只用于说明流程。

| 用户动作 | 客户端与服务端的交互 | 用户可观察的结果 |
| --- | --- | --- |
| 在桌面端点登录 | 浏览器完成登录和授权，桌面端用一次性授权码换取登录凭证。服务端获取或创建专属 Key | 用户进入原账号。可在控制台「我的 Agent」中调整权限 |
| 打开个人资料 | 服务端读取账号、钱包和订阅，把结果转换为桌面端已有的字段 | 桌面端显示可用余额 10 元，控制台钱包仍为 50 元 |
| 打开模型选择器 | 服务端读取专属 Key 的分组和模型限制，返回允许使用的对话模型 | 即使用户的其他 Key 可以使用模型 B，这里也只列出 A |
| 发送一条消息 | 桌面端可能先调用模型分析问题，再调用模型整理工具结果。服务端对每次调用执行现有权限和计费流程 | 用户看到连续输出，控制台消费记录归属同一个专属 Key |
| 查看本轮用量 | 假设两次请求分别结算 0.02 元和 0.03 元。服务端按本轮追踪标识汇总 | 本轮费用 0.05 元。无其他收支时，钱包剩余 49.95 元，Key 额度剩余 9.95 元 |

### 1.2 开发时需要区分的对象

| 对象 | 由谁持有或生成 | 用途 |
| --- | --- | --- |
| 桌面登录凭证 | 桌面端持有 `accessToken` 和 `refreshToken` | 访问凭证是 JWT，放在 `Authorization: Bearer <accessToken>` 中。刷新凭证用于续期 |
| Agent 专属 API Key | 服务端为用户创建并保管 | 决定推理分组、模型、独立额度和消费归属。退出一台设备不影响其他设备 |
| 登录会话与对话会话 | 服务端管理登录会话，客户端生成对话 `sessionId` | 前者控制设备登录状态，后者把多轮对话和标题关联起来 |
| 轮次、Trace 和请求 | 一次用户输入形成一轮，客户端通过 `traceparent` 关联请求，服务端为每次请求生成 `request_id` | 一个 Trace 可包含多次独立推理。一次推理的渠道重试沿用同一个请求 ID |

### 1.3 共同约束

- 每个用户拥有一个 Agent 专属 API Key，多设备共享。每台设备持有独立的登录会话。客户端只持有登录凭证，服务端在推理时加载专属 Key。
- **固定标识为 `Token.SystemType = "agnet"`**。数据库列 `system_type` 按字面量 `agnet` 写入和比较。控制台通过当前登录用户定位专属 Key，新建记录的名称固定为 `novapath`。不引入 `AgentDefaultTokenName`、环境变量或管理设置。名称不参与身份识别。
- Agent 与控制台共享账号、钱包、订阅、分组、渠道和计费规则。模型权限由专属 Key 及用户权限共同决定。沿用现有模型管理和消费日志。
- 保留客户端 `credits*` 字段，数值采用控制台实际金额。会话只保存标题、版本和请求关联。Agent 模块不另存消息摘要、正文、回复或工具内容。

## 2. 开发分工与交付依赖

| 编号 | 负责模块 | 交付物 | 联调依赖 |
| --- | --- | --- | --- |
| A | 令牌与数据迁移 | 专属类型、唯一约束、获取或创建、令牌管理保护、普通鉴权隔离 | 可先行 |
| B | 登录与会话 | Web 授权、换票、刷新、退出、Agent JWT 中间件 | A 的获取或创建接口、C 的账号快照 |
| C | 用户与金额 | 资料、额度、摘要、换票共用的用户快照及金额换算 | 可先行 |
| D | 模型目录 | 可用模型、公开价格、预设兼容响应、有效模型范围 | A 的 Key 及分组上下文 |
| E | 推理接入 | 两条代理路由、权限校验、原生协议、请求关联事件 | A、B、D、F |
| F | 会话与用量 | 两张业务表、请求开始与结束记录、用量聚合、标题同步 | 与 E 先约定请求字段，与 C 共用金额换算 |
| G | Web 控制台 | 登录回跳、Agent 设置、普通密钥管理隔离 | A 的 `system_type`、B 的授权接口 |

模块字母表示负责人分工，数字表示该模块的接口。例如 C2 是账号模块的余额查询。各模块交付对应路由、业务逻辑、数据访问和回归测试。分工时先约定以下交接内容。

| 提供方 → 使用方 | 调用方传入 | 提供方返回或完成 |
| --- | --- | --- |
| A → B、D、E | 已认证用户 ID | B、E 获取或创建专属 Key，D 读取同一条记录。返回内部令牌对象及状态，查询错误与不存在分开处理 |
| B → C、D、E、F | 桌面端 Bearer 凭证 | 完成设备会话和用户状态校验，写入可信用户 ID。D2 匿名访问 |
| C → B、F | B 传用户 ID，F 传本轮汇总后的内部额度 | B 取得换票所需的 user、quota，F 取得与余额相同币种的金额数字 |
| D → E | 用户、专属 Key、请求模型 | 共用分组和模型限制判断，避免列表可见性和实际推理权限各自维护 |
| E → F | 用户、令牌、对话、轮次、Trace、请求 ID、模型及时间 | 首次登记请求，按同一请求 ID 更新最终状态。F 读取已有消费记录汇总金额 |

## 3. 接口变更清单

### 3.1 新增 HTTP 接口共 16 条

前 13 条沿用客户端协议，后 3 条为 Web 内部接口。表中的“复用”指服务端调用现有业务逻辑，原接口继续服务原客户端。

| 编号 | 方法与路径 | 鉴权 | 输入、输出与复用点 |
| --- | --- | --- | --- |
| B1 | `POST /api/auth/exchange` | 一次性授权码 | `authCode` 和来源字段，返回 `accessToken, refreshToken, user, quota` |
| B2 | `POST /api/auth/refresh` | 刷新凭证 | `refreshToken` 和来源字段，返回新访问凭证及轮换后的刷新凭证 |
| B3 | `POST /api/auth/logout` | Agent JWT | 接收来源字段，撤销当前设备会话 |
| C1 | `GET /api/user/profile` | Agent JWT | 返回 Profile，复用 `/api/user/self` 数据源 |
| C2 | `GET /api/user/quota` | Agent JWT | 返回 Quota，读取钱包、订阅和用户计费设置 |
| C3 | `GET /api/user/profile-summary` | Agent JWT | 接收来源查询参数，返回 Summary 和额度明细 |
| D1 | `GET /api/models/available` | Agent JWT | 接收客户端能力头及可选来源参数，`data` 直接返回模型数组 |
| D2 | `GET /api/models/pricing-catalog` | 匿名 | 复用公开价格数据，返回 Prices |
| D3 | `POST /api/models/{modelId}/resolve` | Agent JWT | 接收 `sessionId, requiresImage`，未启用的预设返回明确业务错误 |
| E1 | `POST /api/proxy/v1/chat/completions` | Agent JWT | 复用 OpenAI Chat Completions Relay，返回原生 JSON 或 SSE |
| E2 | `POST /api/proxy/v1/messages` | Agent JWT | 复用 Anthropic Messages Relay，保留 `beta` 查询参数，返回原生 JSON 或 SSE |
| F1 | `GET /api/usage/llm-traces/{traceId}` | Agent JWT | 接收毫秒时间 `since`、可选 `mediaTaskIds` 和来源字段，返回 Usage |
| F2 | `POST /api/usage/session-metadata` | Agent JWT | 接收 `sessionId, title, revision`，成功返回 HTTP 2xx 和 `code=0` |
| B4 | `POST /api/agent/authorize` | 已登录 Web 用户 | 确认桌面授权并签发一次性授权码，使用控制台响应格式 |
| G1 | `POST /api/agent/settings/ensure` | 已登录 Web 用户 | [打开编辑抽屉，获取或创建配置](#agent-settings-ensure) |
| G2 | `PUT /api/agent/settings` | 已登录 Web 用户 | [保存配置，返回更新结果](#agent-settings-update) |
| G3 | `GET /api/agent/overview` | 已登录 Web 用户 | [查询账户及配置摘要](./AGENT_SETTINGS.zh_CN.md) |
| G4 | `GET /api/agent/usage` | 已登录 Web 用户 | [按日及模型汇总用量](./AGENT_SETTINGS.zh_CN.md) |

客户端普通业务接口成功返回 `{"code":0,"data":...}`，错误使用非零业务码和可读消息。推理接口的成功、错误和流式事件均遵循对应原生协议。来源字段 `firstKeyfrom, latestKeyfrom, version, uuid, userId` 只作客户端信息，用户归属统一取自已验证的身份。

### 3.2 改造现有 HTTP 接口共 10 条

以下为 A 模块的令牌管理接口，保持控制台及小程序原有响应格式。G 模块拆分管理入口时调整了前 5 条的行为，后 5 条沿用已有保护。

| 方法与路径 | 改造要求 |
| --- | --- |
| `GET /api/token/` | 仅返回普通密钥并脱敏，分页总数排除专属 Key |
| `GET /api/token/search` | 搜索结果与列表采用同一规则 |
| `GET /api/token/:id` | 仅允许读取普通密钥的脱敏详情 |
| `POST /api/token/` | 禁止手动创建保留名称，禁止指定系统类型。当前实现不计入专属 Key，数量上限规则待确认（第 5.2 节） |
| `PUT /api/token/` | 拒绝操作专属 Key，禁止普通 Key 改成保留名称，覆盖 `status_only` 分支 |
| `DELETE /api/token/:id` | 禁止删除专属 Key |
| `POST /api/token/batch` | 批量删除前检查全部目标，包含专属 Key 时整批拒绝 |
| `POST /api/token/:id/key` | 禁止获取专属 Key 明文 |
| `POST /api/token/batch/keys` | 包含专属 Key 时整批拒绝，不返回部分明文 |
| `POST /api/mini/token/:id/key` | 小程序完成安全验证后仍执行相同限制 |

### 3.3 公共鉴权改造与保持原样的接口

- A 修改 [TokenAuth 和 TokenAuthReadOnly](../../middleware/auth.go)，覆盖标准推理、模型列表和只读用量查询。普通入口即使收到有效的专属 Key 明文也必须拒绝。只读入口直接按 Key 查询，需独立检查类型。
- B 将桌面访问、刷新凭证与控制台及小程序会话隔离。现有控制台和小程序的刷新入口也要校验会话用途，防止跨端换票。
- 保留 `/api/user/self`、`/api/user/models`、`/api/pricing`、`/v1/models` 和标准推理接口的既有协议。新增模型路由独立注册，不能继承 [管理员模型路由](../../router/api-router.go) 的 AdminAuth，也不能放宽原管理接口权限。

### 3.4 登录后请求和限流

桌面端遇到 HTTP 401 会刷新凭证并重试。必须显式注册桌面端用户和模型路径，避免请求落到管理员的 `/api/user/:id` 或 `/api/models/:id`。模型目录已启用，凭证无效时才返回认证错误。

桌面授权和退出分别按用户计数。桌面换票、桌面刷新、Web 刷新及 Web 退出分别按 IP 计数。各项沿用关键操作的次数和窗口配置。刷新达到上限后，退出、再次授权和密码登录仍使用各自的剩余次数。回归测试见 [桌面端重新登录](../../router/agent_login_test.go)。

## 4. A · 为每个账号创建并保护专属 Key

**交付结果**　同一用户在两台电脑上同时首次登录，也只创建一条专属记录。用户可限制其使用范围，即使更换设备或重新登录，原限制仍然有效。

实现入口见 [令牌模型](../../model/token.go)、[令牌控制器](../../controller/token.go) 和 [小程序密钥读取](../../controller/miniapp_security.go)。

| 数据项 | 规则 |
| --- | --- |
| `tokens.system_type` | 可空 `varchar(32)`，Go 使用 `*string`。普通记录为 SQL NULL，专属记录为 `agnet` |
| 唯一约束 | `(user_id, system_type)`，不包含 `deleted_at`，软删除后仍占用原位置 |
| 初始属性 | 名称 `novapath`，启用，`expired_time=-1`，`unlimited_quota=true`，空分组跟随用户，默认不额外限制模型和 IP |
| 可编辑属性 | 启停、分组、自动分组、模型限制、独立额度、有效期和 IP 限制，沿用普通令牌的校验规则 |

1. 迁移时既有记录全部保留 NULL，包括历史同名记录。禁止按名称批量转换。已有同名普通 Key 仍可使用或改名，禁止新建同名及将其他普通 Key 改成保留名称。名称校验统一去除首尾空白并忽略大小写。
2. B1 和 E1/E2 调用同一获取或创建服务，按已认证的用户 ID 和固定类型查询，覆盖软删除记录。只有明确查无记录才允许创建。并发冲突后重读同一记录，数据库错误直接返回，不能触发补建。
3. 软删除时恢复原记录，保留 ID、状态、额度、已用量、有效期和权限。禁止自动启用、补足额度或重置限制。清理任务不得物理删除活跃账号的专属记录。更新和恢复后同步失效缓存。
4. 启用、禁用、过期和额度耗尽都属于“已有记录”。登录仍可完成，推理按实际状态执行。注销设备只撤销会话。
5. 独立额度不限只表示 Key 没有额外上限。所有调用仍经过用户钱包或订阅的预扣、结算及退款。修改名称、复制、删除等限制必须由后端执行，禁止从客户端请求绑定系统身份。

迁移在 SQLite、MySQL、PostgreSQL 上验证普通 Key 可重复创建、同一用户专属 Key 唯一、不同用户互不影响。查询和写入使用 GORM，涉及行锁时使用 `lockForUpdate(tx)`，最终由唯一约束保证并发一致性。

## 5. B、G · 从浏览器登录桌面端，在控制台管理专属 Key

### 5.1 B 负责授权与登录会话，G 负责浏览器页面

桌面端借助系统浏览器完成已有的密码、短信、第三方登录或二次验证。浏览器只负责把单次有效的授权码交给发起登录的桌面端。桌面端随后直接向服务端换取自己的凭证。

1. 桌面端打开登录页并携带 `source=electron`、`redirect_uri`、`state`。G 在登录、二次验证及第三方登录完成前后保存授权上下文。支持已有登录态和哈希路由查询参数。
2. 用户确认后，G 调用 B4，提交来源、回跳地址和原始状态。B 校验 Web 会话及回跳目标。正常流程只允许已约定的本机回调地址 `http://127.0.0.1:<动态端口>/auth/callback`。仅带 `source` 的备用流程使用客户端已注册的固定深链 `novapath://auth/callback`，不接受任意跳转目标。
3. B 通过 [AuthFlow](../../model/auth_flow.go) 签发短时、单次、限定用途的授权码。Web 回跳保留已有查询参数，附加 `code` 和原始 `state`。访问凭证和刷新凭证不得进入 URL。
4. B1 原子消费授权码，校验用户状态，确保专属 Key 存在，复用 [会话服务](../../service/auth_session.go) 和 [JWT 服务](../../service/auth_token.go) 创建桌面会话。换票响应必须包含 `quota.subscriptionStatus`。专属 Key 不得下发。
5. 使用独立 JWT audience，并在服务端会话中持久区分桌面用途，可复用现有 `LoginMethod`。刷新前校验会话用途、状态和用户认证版本。B2 返回轮换后的凭证。客户端遇到 HTTP 401 或业务码 `40100`、`40101`、`41602` 会清除会话，仅在确需重新登录时使用。临时服务故障不得误报为会话失效。
6. 用户退出时，桌面端使用清理前的访问凭证调用 B3。B 只撤销该登录会话。其他设备继续使用原 Key，已退出设备不能再刷新或推理。

桌面本地回调接收授权码后，若浏览器返回 `/sign-in?source=electron&electronLogin=success`，Web 端尝试关闭当前标签页。浏览器不允许关闭时提供手动关闭提示。此标记只用于页面展示，不作为换票成功或已登录的依据。

### 5.2 G 控制台「我的 Agent」

[单独查看 Agent 设置说明书](./AGENT_SETTINGS.zh_CN.md)

**改动范围**　NovaMaaS 控制台将普通 API Key 和 Agent Key 分开管理。G1、G2 管理配置，G3、G4 提供只读概览和用量，沿用第 4 节的专属 Key 和权限规则。无需新建数据表，NovaPath 桌面端接口不变。

| 用户操作 | 控制台与服务端行为 |
| --- | --- |
| 打开「API 密钥」 | 仅列出普通密钥。按 `system_type` 区分，历史同名普通密钥仍可管理 |
| 打开「我的 Agent」 | G3、G4 只读查询，不创建专属 Key |
| 点击「使用设置」或「编辑」 | 打开同一个抽屉，调用 G1。与桌面登录换票共用一条专属记录，已有配置直接回显 |
| 修改并保存 | 调用 G2。校验通过后更新当前账号的配置，其他设备使用同一份限制 |

**页面布局**　入口位于「API 密钥」旁，路径为 `/agent-settings`。宽屏顶部并列显示钱包余额、Agent 费用、请求数和 Token 用量。每日趋势和模型排行并排显示，下方为配置摘要和「登录设备」占位。本期不在此处查询或撤销会话。模型、IP 和自动分组详情按需展开。窄屏指标和配置各分两列，图表单列显示，编辑使用全屏抽屉。名称 `novapath` 以只读标签显示。页面不提供密钥明文、复制或删除操作，文案沿用控制台多语言机制。

**待确认**　当前实现中，专属 Key 不占普通密钥的创建名额。例如普通密钥上限为 5 个时，账号可同时持有 5 个普通 Key 和 1 个 Agent Key。请确认是否沿用这一规则。

<a id="agent-settings-ensure"></a>

#### G1 · 打开编辑抽屉，获取或创建配置

`POST /api/agent/settings/ensure`，无需请求体。服务端从 Web 登录态获取账号，调用与 B1 换票相同的 `GetOrCreateAgentToken`。首次编辑且没有记录时创建；已有记录时保留原状态、额度和权限。重复进入不会重新启用已禁用的 Key。

首次创建后的响应示例

```json
{
  "success": true,
  "message": "",
  "data": {
    "name": "novapath",
    "status": 1,
    "group": "",
    "auto_groups": [],
    "cross_group_retry": false,
    "expired_time": -1,
    "unlimited_quota": true,
    "remain_quota": 0,
    "model_limits": "",
    "model_limits_enabled": false,
    "allow_ips": ""
  }
}
```

<a id="agent-settings-update"></a>

#### G2 · 保存已有配置

`PUT /api/agent/settings`，请求体为 JSON。服务端按 Web 登录账号查找已有专属 Key。G2 不创建记录。成功后返回与 G1 相同结构的最新配置。

例如，用户仅将可用模型限制为 `model-a`，其余设置保持上述初始值。请求中仍需提交所有必填字段。

```json
{
  "status": 1,
  "group": "",
  "auto_groups": [],
  "cross_group_retry": false,
  "expired_time": -1,
  "unlimited_quota": true,
  "model_limits": "model-a",
  "allow_ips": ""
}
```

#### G1、G2 字段和错误处理

下表列出两个接口返回的 `data` 字段。两者都不返回密钥、令牌 ID 或用户 ID。前端无需提交这些标识。

| 字段 | 类型 | G2 提交要求 | 含义与校验 |
| --- | --- | --- | --- |
| `name` | string | 只读 | 专属名称 `novapath` |
| `status` | int | 必填 | 1 启用、2 禁用。3 过期和 4 耗尽只能保留原状态。启用时须在有效期内，有限额度须大于 0 |
| `group` | string | 必填 | 空串跟随账号，也可选择可用分组或 `auto` |
| `auto_groups` | string[] | 必填 | 自动分组顺序，空数组继承全局顺序。非 `auto` 时清空 |
| `cross_group_retry` | bool | 必填 | 跨组重试，仅在 `auto` 下有效 |
| `expired_time` | int64 | 必填 | Unix 时间戳，单位为秒，-1 表示永不过期 |
| `unlimited_quota` | bool | 必填 | true 表示取消专属 Key 的额外上限，钱包或订阅仍正常计费 |
| `remain_quota` | int | 条件必填 | 令牌内部额度单位。从无限切换到有限时必填，主动调整余额时提交。其余情况省略，避免覆盖期间消费。无限额度时禁止提交 |
| `model_limits` | string | 必填 | 模型 ID 用英文逗号分隔，空串表示不额外限制 |
| `model_limits_enabled` | bool | 只读 | 由服务端根据模型列表是否为空生成 |
| `allow_ips` | string | 必填 | 每行一个 IP 或 CIDR，空串表示不限制。历史空值可能返回 null，提交时转为空串 |

未登录时返回 HTTP 401。业务校验失败时返回 HTTP 200，`success=false`，`message` 说明原因。前端应检查 `success` 后再提示保存成功。

#### 验收要点

1. 先验证仅浏览概览不创建记录。分别以主动编辑和桌面登录作为首次入口，确认同一账号只创建一个 Agent Key。禁用后重新进入，状态保持不变。
2. 检查普通密钥列表、搜索和分页总数。直接通过普通接口读取或修改专属 Key 应失败，历史同名普通密钥不受影响。
3. 打开有限额度的设置页，在发生消费后仅修改模型限制，确认保存不会恢复旧余额。使用第二个账号验证配置互不影响。
4. 桌面联调时选择一个账号原本可用的模型，保存限制后刷新模型目录。最后禁用 Agent，确认桌面端不能继续推理。

## 6. C · 让桌面端显示已有账号的资料和余额

**为什么要做**　桌面端登录成功后立即读取昵称和套餐状态，之后会单独刷新余额、打开个人资料和余额明细。控制台已有账号数据，但字段不同。例如控制台返回 `display_name` 和内部额度 `quota`，桌面端读取 `nickname` 和金额 `creditsRemaining`。C 负责读取同一份数据，按桌面端协议返回。这里没有充值、扣款或创建积分账户的操作。

### 6.1 需要实现的三个查询和一个内部调用

| 使用场景 | 接口或调用方 | 开发任务 |
| --- | --- | --- |
| 首次登录后立即展示账号 | B1 换票服务调用 C 的账号读取逻辑 | 按用户 ID 返回 `user` 和 `quota` 两个对象。B 补充凭证。客户端立即访问 `quota.subscriptionStatus`，不能等下一次查询补齐 |
| 重新加载个人资料 | C1 · `GET /api/user/profile` | 返回同一个用户的 ID、昵称、头像和状态。只返回桌面端约定的资料字段 |
| 刷新账户余额 | C2 · `GET /api/user/quota` | 返回与换票时相同结构的 `quota` 对象，读取当前钱包和有效订阅 |
| 展开余额明细 | C3 · `GET /api/user/profile-summary` | 返回用户资料、总余额和分项数组。明细只列协议能准确表达的项目 |

C1、C2、C3 均从登录凭证取得当前用户。参考 [GetSelf 和 buildSelfUserData](../../controller/user.go) 读取用户资料，参考 [GetSubscriptionSelf](../../controller/subscription.go) 读取计费偏好和有效套餐。不要把控制台完整用户对象或管理员权限直接返回桌面端。

### 6.2 字段怎样填

| 桌面端字段 | 数据来源和处理方式 |
| --- | --- |
| `user.yid`、`profile.yid`、`summary.id` | 使用同一用户主键。前两个为字符串，例如 `"42"`，后者为数字 `42` |
| `nickname`、`avatarUrl`、`accountMode` | 显示名为空时使用用户名，无头像返回 JSON null，个人账号模式为 `personal` |
| `planName`、`subscriptionStatus` | 读取当前生效的订阅及其套餐名称。无有效订阅为 `free`，有有效订阅为 `active`。有钱包余额不代表订阅有效 |
| `creditsRemaining`、`totalCreditsRemaining` | 换票、额度接口和摘要接口统一显示桌面端可用金额。先按计费偏好汇总钱包和订阅余额。专属 Key 不限额时显示账户可用余额，有限额时取账户可用余额和 Key 剩余额度的较小值，最低为零。套餐明细仍反映套餐自身的余额 |
| `creditsLimit`、`creditsUsed` | 两者都是必填数字。无有效订阅时，`creditsUsed` 按账号累计消费 `UsedQuota` 换算，`creditsLimit=0` 表示无周期上限。有明确周期的单一限额套餐按同一周期的总额、已用额返回。用户 `UsedQuota` 是账号累计消费，不能直接作为套餐本期已用额 |
| `creditItems[]` | 每项包含 `type, label, creditsRemaining, expiresAt`。有效套餐使用 `subscription`。协议没有普通钱包类型，不把钱包归入赠送或活动。无可表达的明细时仍返回数组 |
| F1 的 `creditsUsed` | 仅代表本轮实际消费。由 F 汇总有效结算后调用 C 的金额转换逻辑，与 C2 的统计范围不同 |

### 6.3 如何核对金额

控制台采用内部额度单位记账。先按 [显示配置](../../controller/misc.go) 将内部额度除以 `QuotaPerUnit` 得到美元金额。人民币模式再乘控制台的美元兑人民币汇率，自定义货币沿用控制台自定义汇率。可对照 [LogQuota](../../logger/logger.go) 的换算分支，接口返回 JSON 数字，不带货币符号。先汇总后换算，避免多笔小额消费逐笔舍入后丢失。

**验收示例**　以第 1 节的用户为例，假设用户 ID 为 42，昵称为小林。C1 的完整成功响应如下。

```json
{"code":0,"data":{"id":42,"yid":"42","nickname":"小林","avatarUrl":null,"accountMode":"personal"}}
```

| 核对位置 | 消费前 | 本轮结算后 |
| --- | ---: | ---: |
| C2 的 `data.creditsRemaining` | 10 | 9.95 |
| C3 的 `data.totalCreditsRemaining` | 10 | 9.95 |
| 控制台专属 Key 的剩余额度 | 10 | 9.95 |
| F1 的 `data.creditsUsed` | 尚未发起请求 | 0.05 |

**待产品确认**　纯钱包没有天然的周期总额，钱包和套餐也可能同时存在。第 11 节列出了未确定的字段取值。示例只验证已明确的金额关系，不能据此推导钱包总额、虚构套餐或修改扣费顺序。桌面端现有“积分”文案和显示精度由桌面端负责人核对，服务端保留原字段名。

## 7. D · 让桌面端列出当前用户能调用的模型

**为什么要做**　用户打开模型选择器时，桌面端需要知道具体模型、调用协议和工具能力。控制台可以管理很多模型，但专属 Key 可能只允许其中一个。D 从已有权限和模型资料生成客户端所需的列表，无需新建 Agent 模型表、后台页面或分组。

### 7.1 D1 生成模型选择器列表

实现 `GET /api/models/available`，按以下顺序处理。

1. 从已验证的登录身份取得用户 ID，通过 A 读取其专属 Key。不能用用户的第一把普通 Key，也不能让客户端指定 Key。
2. 复用 [getModelListGroups 和 availableOpenAIModels](../../controller/model.go) 中的有效分组、自动分组、已启用模型、Key 白名单和计费配置过滤。控制台 [GetUserModels](../../controller/user.go) 在未指定分组时会合并多个分组，直接返回该结果可能列出专属 Key 无权使用的模型。
3. 从现有模型元数据、供应商和已支持的端点取值，结合 `X-LobsterAI-Client-Version` 与 `X-LobsterAI-Client-Capabilities` 确认能使用的协议。每项必须包含请求用的 `modelId`、展示用的 `modelName`、供应商 `provider` 和协议 `apiFormat`。后者决定客户端调用 E1 还是 E2。
4. 按实际能力填写 `supportsToolCalling`、`agenticReady`、`supportsImage`、`supportsThinking`、`contextWindow`、`maxTokens` 等。部分客户端执行路径要求工具调用及 Agent 能力显式为 true。缺少依据时不得统一标为支持。无符合条件的模型时返回成功和空数组。
5. E 在每次推理时重查权限。若用户打开列表后在控制台移除了模型 A 的权限，旧页面向 E 请求 A 也必须被拒绝。

**验收示例**　用户所在分组启用了 A、B，专属 Key 只允许 A。假设 A 支持 OpenAI 协议和工具调用，D1 返回如下结果。示例 ID 和供应商仅供测试。

```json
{
  "code": 0,
  "data": [
    {
      "modelId": "model-a",
      "modelName": "模型 A",
      "provider": "example",
      "apiFormat": "openai",
      "supportsToolCalling": true,
      "agenticReady": true
    }
  ]
}
```

把该 Key 的白名单改成仅允许 B，刷新后应只出现 B。修改同一账号下其他普通 Key 的白名单不应改变本列表。

### 7.2 D2 提供匿名价格展示

桌面端无需登录就会请求 `GET /api/models/pricing-catalog`。从 [GetPricing](../../controller/pricing.go) 的公开数据中提取可展示的信息，按客户端的 `textModels`、`imageModels`、`videoModels` 数组组织，按实际可用数据返回。不要公开用户分组专属价格、供应商成本或内部渠道配置。

例如公开目录中可以同时出现 A 和 B，而上述用户的 D1 只有 A。公开展示不授予推理权限。用户实际支付多少由 E 的现有结算流程决定，F 从结算结果读取。

### 7.3 D3 保留客户端已有的预设入口

客户端支持两种选模型方式。直接选择模型 A 时，客户端使用 A 的 ID 发起推理，不调用 D3。选择“均衡”或“旗舰”时，客户端才会向 `POST /api/models/{modelId}/resolve` 提交虚拟模型 ID `yd-fast` 或 `yd-ultra`，请求服务端根据 `sessionId` 和 `requiresImage` 选择具体模型。

首版 D1 只返回真实模型，不下发 `presetId`。旧会话仍请求 D3 时，返回非零业务码和“当前未启用模型预设”的提示，不自动替换用户选择的模型。思考档位控制已选模型的推理强度，首版不实现档位自动映射。

## 8. E · 用桌面登录凭证发起模型调用

**交付结果**　用户选定模型后，桌面端只提交登录凭证和模型请求。服务端自动使用该账号的专属 Key，沿用现有推理转发服务（Relay）选择渠道、调用上游和结算费用。桌面端可选择一次性接收 JSON，或通过服务器发送事件（SSE）逐段接收输出。

| D1 返回的协议 | 桌面端请求 | 内部处理 | 流式结束标志 |
| --- | --- | --- | --- |
| `openai` | E1 · `POST /api/proxy/v1/chat/completions` | `/v1/chat/completions`，保留 `messages`、工具调用和流式选项 | `data: [DONE]` |
| `anthropic` | E2 · `POST /api/proxy/v1/messages` | `/v1/messages`，保留 `max_tokens`、工具结果、思考配置和 `beta` 参数 | `message_stop` |

### 8.1 每次推理的处理顺序

1. 在[推理路由](../../router/relay-router.go)注册两个精确路径。验证 Agent JWT、设备会话及账号状态，按用户 ID 获取专属 Key。忽略客户端提供的其他 Key、用户 ID 或令牌 ID。
2. 复用普通令牌的状态、有效期、独立额度、IP、分组、模型权限检查，再建立令牌上下文。仅调用 `SetupContextForToken` 不足以完成这些校验。禁止把 JWT 或专属 Key 转发给上游。
3. 在分发前将内部请求路径规范为对应的 `/v1/...`，保留查询参数和原始对外路径用于审计。复用系统负载检查、限流、渠道分发、Relay 和[计费会话](../../service/billing_session.go)。不使用 Playground 免扣令牌额度的处理。
4. 从 `traceparent` 提取轮次 Trace ID，读取可选的 `x-lobster-session-id`、`x-lobster-turn-id` 和 `x-lobster-model-preset`。在写入响应前将服务端请求 ID 写入 `X-Lobster-Trace-Id`。客户端 Trace ID 与服务端请求 ID 分列存储。
5. 请求开始时写入一次关联，最终完成、失败或断流时更新结果。流式输出按流结束原因和错误记录判断，客户端收到结束事件后断开连接不算失败。渠道重试沿用该请求 ID。保留工具调用、扩展字段、原生错误和 SSE 事件边界，避免通用 API 压缩或包装影响流式输出。

### 8.2 与用量模块的交接示例

第 1 节两次推理共用对话 ID、轮次 ID 和 Trace ID。第一次请求分配请求 ID R1，第二次分配 R2。若 R2 在上游超时后换渠道成功，E 仍只通知 F 更新 R2 的最终结果。F 统计两次请求，不能计成三次。R1、R2 是示意名称，实际使用服务端生成的请求 ID。

## 9. F · 同步对话标题，回答“这一轮花了多少”

**交付结果**　用户发送一次消息可能引发多次模型调用。桌面端用 F1 查询同一 Trace 的用量，用 F2 单独更新对话标题。标题可以晚于请求到达，也可以被反复修改。两条接口都只处理当前登录用户的数据。

### 9.1 保存请求关联和对话信息

| 表 | 主要字段 | 约束和查询 |
| --- | --- | --- |
| `agent_sessions` | `id, user_id, session_id, title, revision, created_at, updated_at` | 唯一键 `(user_id, session_id)`。原子比较版本，仅更新更大的 revision |
| `agent_requests` | `id, user_id, token_id, session_id, turn_id, trace_id, request_id, model_name, model_preset, status, created_at, updated_at` | 唯一键 `(user_id, request_id)`，查询索引 `(user_id, trace_id, created_at)` |

`revision` 和时间字段使用 64 位 Unix 毫秒。标题和推理允许乱序到达，缺少会话标题不阻塞推理。无有效客户端 Trace 时仍保留服务端请求 ID，不将无 Trace 请求合并成一轮。Agent 关联表不保存 `x-lobster-user-message`。数据库迁移由 F 负责。

### 9.2 F2 同步标题

收到 `POST /api/usage/session-metadata` 后，用用户 ID 和 `sessionId` 查找对话。记录不存在时创建。已有记录时只接受更新的 `revision`。例如先收到版本 200 的“项目总结”，后收到版本 100 的“新对话”，最终保留“项目总结”。重复或过期版本无需再次写入，返回成功，避免客户端反复重试。

### 9.3 F1 汇总单个 Trace 的用量

桌面端调用 `GET /api/usage/llm-traces/{traceId}` 查询一组关联请求。以一次 Trace 覆盖整轮的场景为例，R1 和 R2 的结算金额相加就是本轮费用。同一轮含多个 Trace 时，客户端分别查询并合并，服务端不能把整个对话的用量重复返回给每个 Trace。


- F1 校验 `traceId` 为 32 位小写十六进制，按当前用户、Trace ID 和 `since` 毫秒下界筛选。可选媒体任务 ID 必须校验用户归属。跨用户即使 Trace 或 Session ID 相同也不能互查。
- 按服务端请求 ID 去重，返回 `requestCount, failedRequestCount, models, billingScope, traceId`。个人账号使用 `personal`。一次外部请求发生多次内部渠道尝试仍计一次。
- 用用户 ID 和请求 ID 分批读取[消费日志](../../model/log.go)及有效结算数据，支持日志库独立部署，无跨库外键或强制跨库 JOIN。费用按实际扣费、退款和有效修正计算，不能按当前价格重算。
- 区分普通输入、缓存读取、缓存写入和输出。按供应商语义归一化后满足 `inputTokens = uncachedInputTokens + cacheReadTokens + cacheWriteTokens`，`totalTokens = inputTokens + outputTokens`。不得将已含缓存的输入量再累加一次缓存。
- SSE 结束与结算可存在时间差。未完成的结果允许后续重查，避免把暂未入账当作永久零消费。关联写入故障需记录可定位的错误，不能触发重复推理或重复扣费。

**验收示例**　R1 和 R2 均成功，合计普通输入 800、缓存读取 150、缓存写入 50、输出 200 个 Token。F1 的成功响应如下。

```json
{
  "code": 0,
  "data": {
    "traceId": "0123456789abcdef0123456789abcdef",
    "billingScope": "personal",
    "requestCount": 2,
    "failedRequestCount": 0,
    "models": ["model-a"],
    "uncachedInputTokens": 800,
    "cacheReadTokens": 150,
    "cacheWriteTokens": 50,
    "inputTokens": 1000,
    "outputTokens": 200,
    "totalTokens": 1200,
    "creditsUsed": 0.05
  }
}
```

## 10. 联调与上线验收

| 责任模块 | 必测场景 | 验收结果 |
| --- | --- | --- |
| A、G | 历史同名、并发首次登录、混合批量删除或取密钥、普通 Key 回归 | 历史记录不被接管，每人仅一个专属 Key，受限操作无部分成功 |
| A、E | 禁用、过期、耗尽、软删除恢复、分组或 IP 受限、普通入口使用专属 Key | 原限制持续生效，不能通过重新登录或补建重置额度 |
| B、G | 已登录与未登录、二次验证、带查询参数回跳、授权码重放、双设备退出、跨端刷新 | 回跳参数完整，授权码只能用一次，退出只影响当前设备 |
| B、C、F | 钱包、套餐、混合支付、小额多次消费、失败退款 | 换票、余额页、轮次汇总与控制台在同一时点可对账 |
| D、E | 修改 Key 分组及白名单、匿名目录、未配置预设、模型管理权限 | 列表和实际调用权限一致，管理员接口权限不变 |
| E、F | 双协议 JSON/SSE、工具调用、重试、断流、多请求同轮、结算延迟 | 原生事件完整，重试不重复计数，最终消费与账本一致 |
| F | 两用户相同 Trace、重复提交标题、旧版本晚到、独立日志库 | 用户隔离，标题不回退，汇总不依赖同库部署 |

发布顺序为数据库迁移、全节点令牌保护与凭证隔离、业务接口和 Web、桌面端联调。所有服务节点具备专属 Key 保护后再开放自动创建。回滚时先关闭桌面接入，保留专属类型、普通入口拒绝逻辑和既有账务数据，避免旧节点将专属 Key 当成普通 Key。

## 11. 联调前需要确认的产品规则和客户端行为

下表各项尚未确定。开发人员可先完成已明确的查询、权限检查和协议转换。在对应场景联调前，由责任模块记录最终规则并补充验收用例。

| 责任模块 | 需确定的内容 | 影响 |
| --- | --- | --- |
| A | 用户已达到普通 Key 数量上限时，系统专属 Key 是否占用普通名额 | 首次换票与普通 Key 创建 |
| C | 纯钱包的 `creditsLimit`、钱包与订阅并存时的总额及明细口径、非货币显示配置的处理 | 换票、余额和摘要一致性 |
| C、桌面端 | 当前界面仍显示“积分”，部分位置只显示两位小数。核对币种文案及小额精度，保持接口协议不变 | 实际金额的用户可见展示 |
| F | 媒体任务与文本请求的关联、去重、结算中状态和最终金额 | 携带 `mediaTaskIds` 的用量查询 |
