# Hy-Image 3.5 单张文生图接入与核对

本地模拟验证已通过。生产渠道、NovaPath 真机和腾讯账单尚未验收。范围见[项目计划](TENCENT_HY_IMAGE_PROJECT_PLAN.zh_CN.md)。失败时按计划第 08 节处理，结果不明时保留预扣。

## 开通与迁移

1. 主库迁移会新增 `hy_image_orders`。先确认迁移成功，开启消费日志，确保财务核算管理员能查待核对订单，并指定日结前的处理人。
2. 在隔离分组新增腾讯类型 23 渠道，输出类型选图片，地址填 `https://tokenhub.tencentmaas.com`，使用单段 TokenHub Key。只添加 `hy-image-v3.5`，关闭透传，清空模型映射、参数和请求头覆写。确保服务端允许出站 HTTPS 访问 TokenHub 及腾讯交付图域名。需要图片的付费测试使用普通 Key，后台自动探测不会调用生图。
3. 按已批准的单一 Token 价格配置。人民币示例为在现有 `ModelCNYPrice` 中合并 `"hy-image-v3.5":{"input_per_million":10}`，保留其他模型。核实兑换率、有效分组和分时倍率。按次和表达式计价不可用。采购基准一致时按合同配置成本折扣，缺省按销售额记成本。快照是估算，实付以腾讯对账为准。
4. 盘点并先迁移 #72 的聊天调用方。部署本版本后正式模型的聊天请求会被拒绝。目标分组撤掉旧路由后再开新路由，刷新缓存，确认普通和 Agent 目录及模型白名单。保留 #73 原配置。

## 普通 Key 与 Agent

普通 Key 先查 `GET /v1/models`，再向 `POST /v1/images/generations` 发送下列 JSON。

```json
{"model":"hy-image-v3.5","prompt":"白底红苹果","size":"1536x1024","n":1,"response_format":"b64_json"}
```

成功时解码 `data[0].b64_json`。首次仅开放单图，尺寸可省略或传 auto，不接受编辑、流式、临时 URL 或显式透明背景。成图只读取腾讯最终交付字段，使用 HTTPS 下载，禁止跳转，限制 20 MiB 和 4,194,304 像素。上游格式参见[腾讯 Hy 生图调用指南](https://cloud.tencent.com/document/product/1823/135745?lang=zh)。

Agent 使用独立会话 JWT，查询 `GET /api/agent/v1/models?type=image`，携带唯一 `Idempotency-Key` 将同一请求体提交到 `POST /api/agent/v1/images/generations`。收到 202 后按任务标识轮询 `GET /api/agent/v1/images/tasks/{id}`，成功后按返回的 `content_path` 下载。重查任务或内容不触发计费。普通 Key 重发会产生新请求，结果待核对时禁止重发。

## 超时与重复提交

生成和取图共用最长 15 分钟的请求时限。若 Agent 任务或客户端更早取消，上游请求也随之取消。取消不代表腾讯未计费。已发出的请求若超时或断连，先查平台请求 ID 和腾讯账单，禁止自动重发。

## 异常核对

财务核算管理员通过 `GET /api/billing/admin/hy-images` 查看最早的 100 条未完成记录，含在途请求。追加 `?request_id=平台请求ID` 可定位单笔，包括已完成订单。按 `upstream_request_id` 对照腾讯账单，按平台请求 ID 对照钱包操作或订阅记录、令牌、消费日志和成本快照。预留和实际值都是整数额度，`actual` 在结算前表示拟结算值，须结合阶段确认。交付状态独立于资金状态。

| 阶段 | 处理 |
| --- | --- |
| rejected / released | 明确拒绝且无执行证据时自动释放。已释放无需操作。 |
| transport_failed / partial / upstream_unknown / invalid_* / download_failed | 已停止生成重试。下载失败最多重取同一图片一次。先确认是否执行、收费及交付，再处理预留。 |
| reserving / reserve_unknown | 检查钱包、订阅和令牌记录，不能据此推断已预扣或已退。 |
| dispatched / settling / recording | 可能仍在执行。中断 20 分钟以上才能按中断订单处理，先查在途任务。 |
| settlement_failed / settled / log_failed / cost_failed | 从保存的报价和记账凭据恢复，先核实已完成步骤。 |
| complete | 资金、消费日志和成本快照已处理。若 delivery 不是 delivered，需另查交付和售后。 |

以下操作只允许有财务核算权限的 Root 登录会话执行。每次操作后重新按请求 ID 查询，核对处理人和资金记录。

- 腾讯已明确确认未收费时，调用 `POST /api/billing/admin/hy-images/{request_id}/release-confirmed-uncharged`。该操作在同一事务释放资金和令牌，拒绝退回已经进入结算的订单。
- 已有可信计量和完整结算凭据时，调用 `POST /api/billing/admin/hy-images/{request_id}/repair-accounting`。结算失败时按原始报价重试事务，已结算时仅补缺失的消费日志或成本快照。不会重新生图或恢复已失效的图片。
- 已收费但缺失可信计量、预扣中断、订阅跨重置周期、记录不一致等情况交财务逐笔核账，不自动补扣或释放。交付失败由支持人员独立处理。核账结论和售后凭据按请求 ID 归档，禁止保存签名 URL、密钥、推理历史或图片正文。

## 验收与回退

隔离 SQLite、模拟 Redis 和模拟腾讯响应已验证普通 Key、测试会话 JWT、跨用户拒绝、重复取图、四档用量、分组与分时倍率、汇率冻结、额度不足、订阅退差、超时、非法计量、下载失败及结算和记账故障恢复。按每百万 Token ¥10、汇率 7、倍率 1，普通用量 21 与腾讯计量 20,000 并存时，预留 21,429，实扣 14,286，返还 7,143。模拟采购折扣 0.60 对应估算成本 8,572。

灰度前仍需在实际数据库和网络环境验证迁移、管理员权限及恢复操作。普通 Key 与真实 NovaPath 分别留存一笔脱敏验收证据，对照真实账单和资金变动。出现错扣、漏账、越权或未处理预留时，停止新请求，保留核对表、已有任务和日志，核实在途订单，隔离渠道后再回退代码。不要恢复 #72 的少扣费链路。
