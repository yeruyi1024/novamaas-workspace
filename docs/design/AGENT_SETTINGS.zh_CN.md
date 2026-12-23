# NovaMaaS 控制台 · Agent 设置说明

对应《NovaMaaS Agent 桌面端接入设计与开发分工》第 5.2 节，开发分支 `feat/agent-console`。

**改动范围**　NovaMaaS 控制台将普通 API Key 和 Agent Key 分开管理。G1、G2 管理配置，G3、G4 提供只读概览和用量，沿用原架构文档第 4 节的专属 Key 和权限规则。无需新建数据表，NovaPath 桌面端接口不变。

| 用户操作 | 控制台与服务端行为 |
| --- | --- |
| 打开「API 密钥」 | 仅列出普通密钥。按 `system_type` 区分，历史同名普通密钥仍可管理 |
| 打开「我的 Agent」 | G3、G4 只读查询，不创建专属 Key |
| 点击「使用设置」或「编辑」 | 打开同一个抽屉，调用 G1。与桌面登录换票共用一条专属记录，已有配置直接回显 |
| 修改并保存 | 调用 G2。校验通过后更新当前账号的配置，其他设备使用同一份限制 |

**页面布局**　入口位于「API 密钥」旁，路径为 `/agent-settings`。宽屏顶部并列显示钱包余额、Agent 费用、请求数和 Token 用量。每日趋势和模型排行并排显示，配置摘要和设备信息置于下方。模型、IP 和自动分组详情按需展开。窄屏指标和配置各分两列，图表单列显示，编辑使用全屏抽屉。名称 `novapath` 以只读标签显示。页面不提供密钥明文、复制或删除操作，文案沿用控制台多语言机制。

**待确认**　当前实现中，专属 Key 不占普通密钥的创建名额。例如普通密钥上限为 5 个时，账号可同时持有 5 个普通 Key 和 1 个 Agent Key。请确认是否沿用这一规则。

## 我的 Agent · 控制台查询

沿用 Web 登录态及 `success / data / message` 响应。账号及专属令牌从服务端取得，不接受客户端指定的用户或令牌 ID。金额均为内部额度整数，由控制台按当前币种格式化。钱包与普通 API 共享，Agent 限额不计入余额。

| 接口 | 字段与行为 |
| --- | --- |
| G3 · `GET /api/agent/overview` | `initialized` 表示已有配置，`has_usage` 表示存在专属令牌消费或退款记录。返回 `wallet`、`preference`、`plans[]`（id、title、remaining、unlimited、expires）、`settings`（同 G1，未初始化时为 null）、`models[]` 和 `model_count`。模型按当前请求 IP、令牌状态、分组及渠道计算 |
| G4 · `GET /api/agent/usage?range=7d` | 默认 7d，支持 30d 和 month。按 Asia/Shanghai 切日，含今天。返回秒级时间戳 `start`、`end`、`updated_at`，以及 `timezone`、`currency`、`total`、`days[]`、按模型名索引的 `models`。总计、每日、模型均含 `quota`、`calls`、`tokens`，每日另含 `date` 和 `available` |

统计按有效消费日志计算，扣除退款，应用已有计费修正。未完成的异步任务暂不计入。逻辑调用按任务 ID 或请求 ID 去重，补扣与退款不重复计次。关闭消费日志时标注数据暂缺，已清理的历史日志无法从现有数据还原。

用量明细走 `GET /api/log/self` 和 `GET /api/log/self/stat`，携带 `source=agent`、`start_timestamp`、`end_timestamp`（秒，区间最长 32 天）及可选 `model_name`。此处 source 是日志筛选条件。管理员也只看本人的专属消费，普通日志行为不变。

登录设备复用现有会话列表和单设备撤销，只显示返回列表内有效的 `agent_desktop` 会话，受原接口条数限制。暂不支持批量撤销。下载及指南地址未提供时不展示入口。

<a id="agent-settings-ensure"></a>

## G1 · 打开编辑抽屉，获取或创建配置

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
