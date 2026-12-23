# NovaMaaS 控制台 · 我的 Agent

个人账号登录控制台后，打开「我的 Agent」即可查看账户余额、Agent 消费和使用配置。原书签 `/agent-settings` 继续有效。

**本期范围**　此页展示 Agent 消费统计，逐笔明细在平台原有的「使用日志」查看。**登录设备仅作界面占位**，不查询会话、不提供退出操作。原有登录认证逻辑保持不变。

[产品需求](./AGENT_CONSOLE_PRD.zh_CN.md) · [桌面端接入设计第 5.2 节](./AGENT_DESKTOP_INTEGRATION.zh_CN.md) · [深色模式](./images/agent-console/dark.png) · [窄屏](./images/agent-console/mobile.png)

![我的 Agent 桌面概览，使用本地模拟数据](./images/agent-console/desktop.png)

## 使用流程

| 用户操作 | 控制台与服务端行为 |
| --- | --- |
| 打开「API 密钥」 | 仅列出普通密钥。按 `system_type` 区分，历史同名普通密钥仍可管理 |
| 打开「我的 Agent」 | G3、G4 只读查询，不创建专属 Key |
| 点击「使用设置」或「编辑」 | 打开同一个抽屉，调用 G1。与桌面登录换票共用一条专属记录，已有配置直接回显 |
| 修改并保存 | 调用 G2。校验通过后更新当前账号的配置，其他设备使用同一份限制 |
| 切换最近 7 天、最近 30 天或本月 | 仅更新费用、请求数、Token 用量、每日趋势和模型排行。钱包余额和当前配置不随时间范围变化 |
| 点击「用量明细」 | 打开平台原有的「使用日志」，由用户在该页选择查询条件。模型排行仅展示统计结果 |
| 查看「登录设备」 | 仅显示“设备管理暂未开放”，不查询设备，也不提供退出操作 |

每日趋势和模型排行可分别切换费用、请求数和 Token。悬停、触摸或用键盘聚焦柱形可查看单日读数。排行列出前五个模型，其余合并到可展开的「其他」。存在负值或总额为零时隐藏百分比。

使用配置默认只展示摘要。点击模型数、IP 规则数或自动分组可查看详情。编辑抽屉中的名称 `novapath` 只读，页面不展示、复制或删除密钥。沿用原有规则，专属 Key 不占普通密钥的创建名额。

## 桌面授权回跳

1. 用户在浏览器确认授权，MaaS 将一次性授权码送到桌面端的本机回调地址。
2. 桌面端收到授权码后，如果浏览器返回 `/sign-in?source=electron&electronLogin=success` 且不带 `redirect_uri` 和 `state`，页面会尝试关闭当前标签页，不再显示授权按钮。
3. 浏览器阻止关页时，页面提示用户返回 NovaPath 并手动关闭。该标记仅控制页面显示。桌面登录是否成功仍取决于 `/api/auth/exchange` 的换票结果。

普通网页登录和失败处理保持原有流程。此次不调整 JWT 签发、同来源互顶或会话存储。

## G3、G4 · 概览与用量查询


沿用 Web 登录态及 `success / data / message` 响应。账号及专属令牌从服务端取得，不接受客户端指定的用户或令牌 ID。金额均为内部额度整数，由控制台按当前币种格式化。钱包与普通 API 共享，Agent 限额不计入余额。

| 接口 | 字段与行为 |
| --- | --- |
| G3 · `GET /api/agent/overview` | `initialized` 表示已有配置，`has_usage` 表示存在专属令牌消费或退款记录。返回 `wallet`、`preference`、`plans[]`（id、title、remaining、unlimited、expires）、`settings`（同 G1，未初始化时为 null）、`models[]` 和 `model_count`。模型按当前请求 IP、令牌状态、分组及渠道计算 |
| G4 · `GET /api/agent/usage?range=7d` | 默认 7d，支持 30d 和 month。按 Asia/Shanghai 切日，含今天。返回秒级时间戳 `start`、`end`、`updated_at`，以及 `timezone`、`currency`、`total`、`days[]`、按模型名索引的 `models`。总计、每日、模型均含 `quota`、`calls`、`tokens`，每日另含 `date` 和 `available` |

统计按有效消费日志计算，扣除退款，应用已有计费修正。未完成的异步任务暂不计入。逻辑调用按任务 ID 或请求 ID 去重，补扣与退款不重复计次。关闭消费日志时标注数据暂缺，已清理的历史日志无法从现有数据还原。

逐条消费记录统一在平台原有的「使用日志」查看。入口沿用菜单权限，直接打开 `/usage-logs/common`，不附加来源、日期或模型筛选。原日志页的权限、默认范围和查询接口保持不变。

原有账号安全页不变。禁用 Agent 会暂停模型调用并保留登录会话。客户端下载和使用指南入口待提供正式地址。

<a id="agent-settings-ensure"></a>

## G1 · 打开编辑抽屉，获取或创建配置

`POST /api/agent/settings/ensure`，无需请求体。服务端从 Web 登录态获取账号，调用与 B1 换票相同的 `GetOrCreateAgentToken`。首次编辑且没有记录时创建。已有记录时保留原状态、额度和权限。重复进入不会重新启用已禁用的 Key。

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

## G2 · 保存已有配置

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

## G1、G2 字段和错误处理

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

## 验收要点

1. 先验证仅浏览概览不创建记录。分别以主动编辑和桌面登录作为首次入口，确认同一账号只创建一个 Agent Key。禁用后重新进入，状态保持不变。
2. 检查普通密钥列表、搜索和分页总数。直接通过普通接口读取或修改专属 Key 应失败，历史同名普通密钥不受影响。
3. 打开有限额度的设置页，在发生消费后仅修改模型限制，确认保存不会恢复旧余额。使用第二个账号验证配置互不影响。
4. 桌面联调时选择一个账号原本可用的模型，保存限制后刷新模型目录。最后禁用 Agent，确认桌面端不能继续推理。
5. 分别用普通 Key、同名普通 Key 和专属 Key 产生消费。核对 Agent 总计、每日和模型统计，确认退款不新增调用，零费用请求仍计次。
6. 切换到最近 30 天，点击「用量明细」，确认进入平台原有使用日志，地址不包含筛选参数。
7. 在人民币模式输入 3.25 元并保存，确认显示“Agent 设置已保存”，刷新重开后仍为 3.25。检查窄屏日期、极小费用和深色模式下的可读性。
8. 用 NovaPath 发起登录，先确认浏览器完成回跳并关闭或显示关闭提示，再独立确认桌面端已成功换票并能访问账号。
9. 打开「我的 Agent」并切换时间范围，确认「登录设备」只显示“设备管理暂未开放”，没有退出按钮。浏览器网络面板中不应出现本页发起的 `/api/user/sessions` 或 `/api/agent/devices` 请求。
