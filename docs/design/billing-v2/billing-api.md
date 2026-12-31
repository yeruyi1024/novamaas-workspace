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
| 定价配置 | 保存完整的 `media_pricing` 映射，核对刷新回显、校验失败时的回滚和恢复基础定价后的单价 |
| 渠道计量 | 复用[图片及 Agent 入口](../../../router/relay-router.go)、[视频入口](../../../router/video-router.go)。分别检查发出的实际请求、上游原始回包、客户响应及账目。不要依赖客户传入单价或已扣金额 |

合并后原有定价继续生效。确认渠道能返回所需用量，再逐个为公开模型名启用多媒体定价。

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

## 5　渠道字段与本地联调结果

以下记录区分计价单测、模拟 HTTP 订单和适配器测试。测试使用隔离数据库或固定回包。没有向生产渠道派单，没有供应商实单或采购账单验收记录。

| 渠道 | 接口、配置与用量 | 已验证范围 |
| --- | --- | --- |
| [百炼千问图片](https://help.aliyun.com/zh/model-studio/qwen-image-generation-and-editing-api-reference) | 3.5、3.0、3.0 Pro 经阿里同步转换。image 按输出面积分 1K 和 2K，2,250,000 像素归 1K。回传上轮图片计入本次输入。 | 3.5 兼容接口模拟订单验证公开名映射、部分成功、汇率变化、余额不足。计量单测覆盖两侧枚举、尺寸冲突、重复产物与缺字段。 |
| [方舟 Seedream](https://console.volcengine.com/ark/region%3Acn-beijing/docs/image-generation-api) | 5.5 的 1.5K、2K、4K 价格档上界依次为 2.61M、4.63M、8.30M 像素。5.0 使用前两档。1K 和 1.5K 的常见输出同属首档。拆层行与普通行分开。4.0 使用统一输出价，不配置输入费。 | 4.0 原生组图部分成功和 5.5 Agent 兼容入口模拟通过。混合尺寸、图层上限和去重有单测。只支持非流式新计费。 |
| [方舟 Seedance 创建](https://console.volcengine.com/ark/region%3Acn-beijing/docs/create-video-generation-task-api)与[查询](https://console.volcengine.com/ark/region%3Acn-beijing/docs/get-video-generation-task-api) | video_tokens。按档位可用的最大面积、帧率及输入输出时长依据预扣。自动时长使用协议上限。终态只计 completion_tokens。 | 2.5 原生 4K 模拟订单、兼容编辑请求和 2.0 / 2.5 / 2.6 系列规格矩阵测试通过。预扣公式是估算依据，不能视为供应商保证上界。 |
| [Wan 3.0 Prime](https://help.aliyun.com/zh/model-studio/wan3-0-video-prime)与 [HappyWan](https://help.aliyun.com/zh/model-studio/happywan-video-generation-api-reference) | output_seconds 或 io_seconds。分别读取物理秒数。4K 联合核对 SR 和 dynamic_range。served_model 留作采购核对，不修改销售规则。 | 百炼原生 HappyWan、Prime 4K HDR、Wan Prime 降级模拟订单通过。覆盖未知受理、失败退款、缺失用量、时长冲突。 |
| [百炼](https://help.aliyun.com/zh/model-studio/kling-video-generation-api-reference/)及[可灵原生 4.5 Preview](https://kling.ai/document-api/api/video/4-5-preview/draft-to-video) | 推荐 `output_seconds`。480P 样片和 1080P 正片分别设置单价。未指定时长时按 45 秒预扣，转正按已结算样片的计费时长预扣。每次转正独立结算。 | 两个渠道均有模拟订单。可灵文件 35.04 秒、计费 35 秒，百炼输出 35 秒。核对退差、转正、跨用户与过期拒绝。 |
| [百炼可灵](https://help.aliyun.com/zh/model-studio/kling-video-generation-api-reference/) | 4.0 / Flash 使用 billed_seconds。标准版 mode 支持 std、pro、4k，Flash 仅 std。直接使用 usage.duration。 | 4.0 Omni 原生 4K 模拟订单，输入 5 秒、输出 10 秒、计费 20 秒。 |
| [快手可灵直连](https://klingai.com/document-api/api/video/4-0/video-omni)与[任务查询](https://klingai.com/document-api/api/video/4-0/video-omni/query-omni-video-single) | 4.0 / [Flash](https://klingai.com/document-api/api/video/4-0-flash/video-omni) 使用 billed_seconds。以 usage.input_duration 和 usage.output_duration 核对[计费规则](https://klingai.com/document-api/pricing/base/video)。HDR 附加价只乘输出计费秒。 | 适配器模拟验证标准版 4K HDR、Flash 720p、参考素材、文件时长与计费时长差异。查询不返回分辨率时需探测成片，无法确认则保留预扣。无动态范围回显时按实际提交设置处理。 |

**分辨率后缀兼容**　现有 `video_per_second` 配置可继续使用。以 `happywan-prime-720p` 为例，按公开名鉴权和计费，渠道映射到 `happywan-prime`。百炼原生入口会去掉渠道覆盖规则额外写入的、与后缀一致的 `metadata.parameters.resolution`，仍拒绝客户直接提交 `metadata`。

如要切换到 `io_seconds`，须在该公开名下配齐允许交付的分辨率。旧按秒规则可从同系列其他公开名查价，新规则只使用当前公开名的价格快照。例如申请 720P、实际交付 1080P，缺少 1080P 单价时会保留预扣并转入 `review`。

[方舟模型价格说明](https://console.volcengine.com/ark/region%3Acn-beijing/docs/model-pricing)用于核对分档和计量语义。平台不预设厂商单价。未逐组合验收的入口、自动规格、素材类型和采购折扣应保留关闭状态，尤其是供应商最低 Token 用量与转码后交付规格。

**回退**　在「模型定价 → 模型价格」中选中公开模型名，点击「恢复基础定价」。也可读取完整映射，删除受影响模型后写回并刷新核对。若旧价不能覆盖该规格，应先停用对应路由。保留在途任务私有快照和可解析它的结算代码。按公开任务 ID 或请求 ID 核对资金来源、令牌、预扣和差额。状态为 review 时禁止自动重发或直接释放。
