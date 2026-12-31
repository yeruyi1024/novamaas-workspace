# 国内图片与视频计费｜现有接口与联调说明

[OpenAPI 3.0.3](billing-openapi.yaml) · [计价与退差用例](../../../relay/common/media_billing_test.go)

**基线**　`origin/main@014c4302c`。以下三项是主线现有设置与价格目录接口。文档只覆盖本次计价相关字段。新增自主定价沿用相同接口，字段见下文。

## 1　现有接口

| 方法与路径 | 身份 | 作用 |
| --- | --- | --- |
| `GET /api/option/` | Root 控制台 | 返回设置数组。按 `key` 读取需要的配置，价格映射存于 `value` 字符串 |
| `PUT /api/option/` | Root 控制台 | 更新设置。多媒体价格可与分时规则一起提交。价格映射按整个键替换，不能只发送改动的一个模型 |
| `GET /api/pricing` | 由价格导航开关及登录要求决定 | 返回调用方可见的价格与分组。页面禁用时返回 403，要求登录时需控制台身份 |

依据见[路由](../../../router/api-router.go)、[Root 鉴权](../../../middleware/auth.go)、[价格目录权限](../../../middleware/header_nav.go)、[设置控制器](../../../controller/option.go)及[目录控制器](../../../controller/pricing.go)。管理接口使用现有控制台访问凭证，不使用模型调用 Key。

## 2　读取和保存

| 当前设置键 | 内容与用途 |
| --- | --- |
| `billing_setting.billing_mode` | 按公开名选择现有模式。主线接受空串、`ratio`、`video_per_second` 及历史 `tiered_expr`。不新增表达式编辑入口 |
| `billing_setting.video_pricing` | 按公开名设置视频输入秒、输出秒单价及分辨率档。币种在模型层设置 |
| `billing_setting.time_pricing` | 按模型设置每周时区、起止时间、星期与倍率 |
| `ModelCNYPrice` | 旧人民币基础价。按次价与每百万输入 Token 单价二选一，不能直接承载图片输入输出分档 |

**示例只适用于隔离测试环境。** 假设读取到的对应设置只包含一个测试模型。实际保存须合并原映射并保留所有未修改条目，不记录整份设置或凭据。

~~~json
{
  "success": true,
  "message": "",
  "data": [
    {"key":"billing_setting.billing_mode","value":"{\"demo-video\":\"video_per_second\"}"},
    {"key":"billing_setting.video_pricing","value":"{\"demo-video\":{\"currency\":\"CNY\",\"resolutions\":{\"1080P\":{\"input_video_price_per_second\":0.2,\"output_price_per_second\":0.5}}}}"}
  ]
}
~~~

下例只更新已有按秒模式的价格。请求正文为 `application/json`，外层传 `key` 与 `value`，内层映射序列化为字符串。人民币档必须同时显式提供输入和输出单价，输入免费时填 0。

~~~json
{
  "key": "billing_setting.video_pricing",
  "value": "{\"demo-video\":{\"currency\":\"CNY\",\"resolutions\":{\"1080P\":{\"input_video_price_per_second\":0,\"output_price_per_second\":0.5}}}}"
}
~~~

成功为 `{"success":true,"message":""}`。**HTTP 200 也可能是业务失败**。例如人民币档缺少输入单价，可能收到下列响应。

~~~json
{"success":false,"message":"video_pricing[demo-video] 1080P requires both CNY rates"}
~~~

正文无法解析时可返回 400。身份无效时可返回 401，非 Root 调用管理接口返回 403。前端须同时检查 HTTP 状态和 `success`，仅在保存成功后更新本地已保存值。提交结果未知时重读比对，不自动用旧缓存覆盖当前设置。

## 3　价格目录与联调

目录的 `data` 元素可包含 `model_name`、`quota_type`、`billing_mode`、`video_pricing`、`enable_groups`、`supported_endpoint_types` 等。顶层另有 `usable_group` 和 `group_ratio`。

**原币与目录换算**　[主线目录](../../../model/pricing.go) 通过 [USDVideoPricing](../../../setting/billing_setting/video_billing.go) 将人民币视频价换算为美元展示。缺省币种按美元解释。编辑器须从设置读取原价，不得把目录换算值写回配置或用作历史订单的计费依据。

| 联调阶段 | 验收动作 |
| --- | --- |
| 现有接口回归 | 从隔离环境取两条映射，只改 A 并完整写回。读回后 B 不变。再试错误价格和非 Root 写入，原值均不得改变 |
| PR 1 | 新方式只在明确选用后启用。完整替换 media_pricing，确认刷新回显、错误回滚和关闭后的原价 |
| PR 2 | 复用[图片及 Agent 入口](../../../router/relay-router.go)、[视频入口](../../../router/video-router.go)。分别检查发出的实际请求、上游原始回包、客户响应及账目。不要依赖客户传入单价或已扣金额 |

先部署支持对应计量方式的渠道适配器，再启用多媒体价格。仅合入 PR 1 时请保留现网配置。

## 4　自主定价

Root 将完整映射序列化为字符串，写入单键 `billing_setting.media_pricing`。下例展示字符串解码后的内容。

~~~json
{
  "A":{"mode":"image","currency":"CNY","rates":[{"price":"0.08"}]},
  "B":{"mode":"image","currency":"CNY","input":"0.05","free_inputs":0,"rates":[{"resolution":"1K","price":"0.08"},{"resolution":"2K","price":"0.16"}]},
  "C":{"mode":"io_seconds","currency":"USD","rates":[{"resolution":"4K","hdr":true,"input":"0.2","price":"0.50"}]}
}
~~~

按公开名精确匹配。移除该条目即可恢复原配置。在途单沿用提交时快照。在「模型定价 → 模型价格」中选中模型，即可在右侧编辑对应单价和分时规则。已配置多媒体价的模型不会出现在「未设置价格模型」中。修改分时时，PUT 请求在 key、value 同级附带 time_pricing 字符串，内容为 billing_setting.time_pricing 的完整映射。两份配置共同校验并在同一事务中保存。省略该字段（包括恢复基础定价时）不会改动分时规则。目录受原分组可见性限制，命中时返回 `billing_mode=media` 和原币 `media_pricing`，不要使用旧的 model_price 作为单价。

| mode | price 单位与附加字段 |
| --- | --- |
| image | 每张成功产物。顶层 input 为每张输入价，free_inputs 为每单免费张数。layer=true 的行仅用于图层。只收输入时可省略 rates |
| output_seconds | 每输出秒 |
| io_seconds | 每输出秒，行内 input 为每输入秒 |
| billed_seconds | 每个供应商确认的计费秒 |
| video_tokens | 每百万个计费 Token |

单价均为非负十进制字符串，整数至多 12 位，小数至多 18 位。显式 "0" 表示免费。resolution 是协议确认的档位。视频 reference 区分有无参考视频，按秒的 audio 和 hdr 区分声音及动态范围。省略条件表示不限。hdr_extra 是每个 HDR 输出秒的附加费，与同一行 hdr 互斥。条件重叠或缺价会拒绝整份写入。保存不代表渠道支持该计量。返回未知或缺少必需证据时，按请求或任务 ID 核对预扣，不自动重试。
