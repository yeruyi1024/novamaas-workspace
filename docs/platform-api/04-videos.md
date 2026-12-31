# 视频生成

HappyWan 和 HappyWan Prime 请参阅 [HappyWan 视频生成 API](../HAPPYWAN_VIDEO_API.zh_CN.md)，包含百炼原生、通用视频和 OpenAI 兼容接口的请求与响应示例。

平台全面支持火山方舟官方原生 v3 视频生成规范与网关兼容模式。**强烈推荐客户系统优先接入官方原生 v3 协议栈**，网关兼容模式仅作为存量系统过渡通道（不推荐新业务使用）。

## 首选推荐规范：火山方舟官方原生 v3 协议

> [!TIP]
> **企业对接最佳实践首选建议**：
> 强烈推荐优先接入火山方舟官方原生协议栈（素材库 Action RPC + 视频任务 `POST /api/v3/contents/generations/tasks` + 状态轮询 `GET /api/v3/...`）。
> 
> **核心技术收益**：
> 1. **100% 完整支持官方高级特性**：全面支持豆包 Seedance 2.0 / 2.5 系列模型，支持结构化输入、首尾帧控制、多图参考、音画同步与 Base64 直传。
> 2. **彻底消除真人审核拦截**：素材库签发的 `asset://` 资产句柄直接在原生层毫秒级加载特征缓存，杜绝真人出镜审核被拒风险。
> 3. **火山 TOS 极速 CDN 直链**：结果直接返回火山 TOS 官方极速 CDN 专属直链，下载吞吐带宽提升 3~5 倍且不占用网关中转资源。

## 接口概览与调用链路

```text
1. 创建素材组          ➔  2. 录入人像素材         ➔  3. 提交火山视频任务 ★    ➔  4. 原生轮询状态 ★        ➔  5. 官方 CDN 直连拉取 ★
Action=CreateAssetGroup    Action=CreateAsset         POST /api/v3/.../tasks     GET /api/v3/.../tasks/{id}    GET {video_url}
(AK/SK 增)                 获 asset:// 句柄 (增)      注入 asset:// (Bearer 增)  获取 video_url (查)           免 Header 极速高速下载
```

| 业务场景 | 推荐等级 | 请求方式 | 接口路径 | 鉴权方式 | 核心特点与优势 |
| --- | --- | --- | --- | --- | --- |
| 提交视频生成任务 | ★ 首选推荐 | POST | `/api/v3/contents/generations/tasks` | API Key (Bearer) | 支持首尾帧、素材句柄、多图参考、音效同步 |
| 查询单个任务状态 | ★ 首选推荐 | GET | `/api/v3/contents/generations/tasks/{id}` | API Key (Bearer) | 提取官方 TOS 专属极速直链与 Token 用量 |
| 分页查询任务列表 | ★ 首选推荐 | GET | `/api/v3/contents/generations/tasks` | API Key (Bearer) | 分页查询当前账号所有任务，支持多维过滤 |
| 取消/终止视频任务 | ★ 首选推荐 | DELETE | `/api/v3/contents/generations/tasks/{id}` | API Key (Bearer) | 及时取消正在排队或渲染的任务并释放配额 |
| 视频文件极速下载 | ★ 首选推荐 | GET | `{video_url}` (火山 TOS 直链) | 免鉴权 Header | BGP 骨干带宽直连，支持流式断点续传 |
| 网关兼容视频生成 | 兼容通道（不推荐） | POST | `/v1/video/generations` | API Key (Bearer) | 扁平化参数，仅用于存量系统对接 |
| 网关兼容任务轮询 | 兼容通道（不推荐） | GET | `/v1/video/generations/{task_id}` | API Key (Bearer) | 附带百分比进度（`progress: "100%"`） |

## 一、火山原生视频生成任务全生命周期规范（官方首选）

### 1. 提交视频生成任务 (CreateTask) · 增

采用火山方舟官方原生 v3 标准 REST 协议规范，全面支持豆包 Seedance 2.0 / 2.5 系列模型。使用 `content` 结构化输入，支持首帧控制、尾帧衔接、素材库句柄引用、多图参考、Base64 直传与音频同步生成。

- **接口路径**：`POST /api/v3/contents/generations/tasks`
- **请求头**：
  - `Content-Type: application/json`
  - `Authorization: Bearer YOUR_API_KEY`（在控制台「令牌」页面创建并获取）

#### 请求参数说明

| 参数名 | 类型 | 必选 | 默认值 | 完整说明与业务建议 |
| --- | --- | --- | --- | --- |
| `model` | string | 是 | — | 模型标识：`doubao-seedance-2-0`、`doubao-seedance-2-0-fast-260128` 等 |
| `content` | array | 是 | — | 结构化内容列表，由文本提示词与图片对象数组构成（官方标准规范，无平铺限制） |
| `content[].type` | string | 是 | — | 内容类型：`"text"`（文本描述）或 `"image_url"`（图像来源） |
| `content[].text` | string | 条件 | — | 文本提示词，描述画面主体、动作动态、环境运镜、质感细节等（中英文均可） |
| `content[].image_url.url` | string | 条件 | — | 支持三种格式：<br>1. **素材库句柄 (强烈推荐)**：`asset://{asset_id}`（100% 避免真人拦截）<br>2. **公网直链**：`https://...`（HTTP/HTTPS 直连直链）<br>3. **Base64 编码**：`data:image/jpeg;base64,{data}`（单图 < 30MB） |
| `content[].role` | string | 否 | `first_frame` | 图片角色定位：<br>• `"first_frame"`：首帧图（从该图开始动态演化）<br>• `"last_frame"`：尾帧图（向该图演化收尾）<br>• `"reference_image"`：人像/风格特征参考图（保持多图一致性） |
| `resolution` | string | 否 | `720p` | 输出物理分辨率：`480p`、`720p`（默认标清）、`1080p`（高清）、`4k` |
| `ratio` | string | 否 | `16:9` | 画面宽高比：`16:9`、`9:16`、`1:1`、`4:3`、`3:4`、21:9、`adaptive`（自适应首图） |
| `duration` | integer | 否 | 5 | 视频时长（秒），支持 `5` 或 `10`（生成更加从容丰富的连续动作） |
| `generate_audio` | boolean | 否 | true | 是否同步生成与画面动态匹配的高保真音效/环境声/音乐（默认开启） |
| `watermark` | boolean | 否 | false | 右下角是否保留官方“AI生成”水印，默认 false（无水印纯净版） |

#### (1) 官方首选方案：素材库句柄调用示例 (多图人像一致性参考 · 杜绝真人拦截)

```bash
curl --fail-with-body --request POST 'https://gateway.ai.shilijia.xyz/api/v3/contents/generations/tasks' \
  --header 'Authorization: Bearer YOUR_API_KEY' \
  --header 'Content-Type: application/json' \
  --data-raw '{
  "model": "doubao-seedance-2-0",
  "resolution": "720p",
  "ratio": "16:9",
  "duration": 5,
  "generate_audio": true,
  "watermark": false,
  "content": [
    {
      "type": "text",
      "text": "严格参考输入图片中的人物形象生成视频，保持人物外貌、脸型、发型和神态高度一致，自然微笑，动作流畅，在科技办公室中专注工作，电影级质感。"
    },
    {
      "type": "image_url",
      "role": "reference_image",
      "image_url": {
        "url": "asset://YOUR_ASSET_ID_1"
      }
    },
    {
      "type": "image_url",
      "role": "reference_image",
      "image_url": {
        "url": "asset://YOUR_ASSET_ID_2"
      }
    }
  ]
}'
```

提交成功响应 (HTTP 200)：

```json
{
  "id": "cgt-20260924081530-ab123",
  "model": "doubao-seedance-2-0",
  "status": "queued",
  "created_at": 1790237730
}
```

保存返回的 `id`，用于后续查询渲染状态。

#### (2) 公网直链调用示例

适合已有稳定公网对象存储直链的场景：

```json
{
  "model": "doubao-seedance-2-0",
  "resolution": "720p",
  "ratio": "16:9",
  "duration": 5,
  "generate_audio": true,
  "content": [
    {
      "type": "text",
      "text": "古风人物在庭院中优雅挥袖，落叶飘落，高清画质。"
    },
    {
      "type": "image_url",
      "role": "first_frame",
      "image_url": {
        "url": "https://tos-cn-beijing.volces.com/assets/scene.jpg"
      }
    }
  ]
}
```

#### (3) 本地 Base64 直传调用示例

适合客户端本地图片直接提交（单图限制小于 30MB）：

```json
{
  "model": "doubao-seedance-2-0",
  "resolution": "720p",
  "ratio": "16:9",
  "duration": 5,
  "content": [
    {
      "type": "text",
      "text": "高科技发布会演讲，动作自然，写实风格。"
    },
    {
      "type": "image_url",
      "role": "first_frame",
      "image_url": {
        "url": "data:image/jpeg;base64,/9j/4AAQSkZJRg..."
      }
    }
  ]
}
```

---

### 2. 查询单个任务状态与渲染结果 (GetTask) · 查

- **接口路径**：`GET /api/v3/contents/generations/tasks/{id}`
- **请求头**：`Authorization: Bearer YOUR_API_KEY`

```bash
curl --fail-with-body --request GET 'https://gateway.ai.shilijia.xyz/api/v3/contents/generations/tasks/cgt-20260924081530-ab123' \
  --header 'Authorization: Bearer YOUR_API_KEY'
```

#### 成功响应结构 (HTTP 200 · status == "succeeded" 即渲染完成)

```json
{
  "id": "cgt-20260924081530-ab123",
  "model": "doubao-seedance-2-0",
  "status": "succeeded",
  "content": {
    "video_url": "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/doubao-seedance-2-0/video_xxx.mp4?X-Tos-Algorithm=...",
    "cover_url": "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/doubao-seedance-2-0/cover_xxx.jpg?X-Tos-Algorithm=..."
  },
  "usage": {
    "completion_tokens": 125,
    "total_tokens": 125
  },
  "created_at": 1790237730,
  "updated_at": 1790237765
}
```

#### 任务状态流转说明

| 状态值 (`status`) | 说明 | 业务下一步建议 |
| --- | --- | --- |
| `queued` | 排队中 | 建议间隔 3~5 秒继续轮询 |
| `running` | 渲染处理中 | 建议间隔 3~5 秒继续轮询 |
| `succeeded` | 渲染成功 | 提取 `content.video_url`，立即下载或流式转存 |
| `failed` | 任务失败 | 检查 `error` 字段说明，停止轮询 |

---

### 3. 分页查询视频任务列表 (ListTasks) · 查

- **接口路径**：`GET /api/v3/contents/generations/tasks`
- **请求参数 (Query)**：
  - `page_num`：页码，从 1 开始，最大支持 500（默认 1）
  - `page_size`：每页条数，默认 10，最大支持 100
  - `filter.model`：按模型标识精确筛选（如 `doubao-seedance-2-0`）
  - `filter.status`：按状态筛选（`queued` / `running` / `succeeded` / `failed`）

```bash
curl --fail-with-body --request GET 'https://gateway.ai.shilijia.xyz/api/v3/contents/generations/tasks?page_num=1&page_size=10&filter.status=succeeded' \
  --header 'Authorization: Bearer YOUR_API_KEY'
```

响应示例：

```json
{
  "items": [
    {
      "id": "cgt-20260924081530-ab123",
      "model": "doubao-seedance-2-0",
      "status": "succeeded",
      "content": {
        "video_url": "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/doubao-seedance-2-0/video_xxx.mp4?X-Tos-..."
      },
      "created_at": 1790237730
    }
  ],
  "total": 1
}
```

---

### 4. 取消/终止视频任务 (CancelTask) · 删

用于在任务排队或渲染过程中及时取消生成。取消成功后将释放扣减的配额，并返回任务当前状态快照：

- **接口路径**：`DELETE /api/v3/contents/generations/tasks/{id}`
- **请求头**：`Authorization: Bearer YOUR_API_KEY`

```bash
curl --fail-with-body --request DELETE 'https://gateway.ai.shilijia.xyz/api/v3/contents/generations/tasks/cgt-20260924081530-ab123' \
  --header 'Authorization: Bearer YOUR_API_KEY'
```

响应示例 (HTTP 200)：

```json
{
  "id": "cgt-20260924081530-ab123",
  "model": "doubao-seedance-2-0",
  "status": "failed",
  "error": {
    "code": "cancelled",
    "message": "task was cancelled by user"
  }
}
```

---

## 二、火山 TOS CDN 极速下载与转存最佳实践

1. **直连官方高速骨干 CDN**：
   响应中的 `video_url` 是火山官方专属对象存储经过全球多线 BGP CDN 加速的直签名直链，吞吐带宽大、稳定无二次代理衰减。
2. **免 Header 鉴权拉取**：
   该直链为已签名的安全预认证 URL，**下载时严禁携带 Authorization 请求头**。
3. **支持流式断点续传**：
   大文件下载推荐使用断点续传命令直接保存：
   ```bash
   curl -L -C - -o "video.mp4" "YOUR_VIDEO_URL"
   ```
4. **有效期提示**：
   官方直签名有效访问期为 **24 小时**（`X-Tos-Expires=86400`），请在生成后及时流式转存至业务自有对象存储。

---

## 三、网关兼容模式接口（备选兼容通道 · 不推荐）

> [!WARNING]
> **兼容通道声明（不推荐作为新系统接入方式）**：
> 为兼顾已采用 OpenAI 视频风格接入或需要轻量级扁平参数调用的存量客户端，网关额外提供了兼容模式接口。两套协议完全共用同一个素材库与任务底层。但兼容模式在高级生成特性控制、首尾帧灵活演化及吞吐优化上存在局限，**仅作为存量兼容过渡，强烈建议新系统优先采用上方的原生 v3 接口**。

### 1. 网关兼容视频生成接口 (POST /v1/video/generations)

支持将素材库 `asset://` 句柄置于 `metadata.content` 列表中传入：

```bash
curl --fail-with-body --request POST 'https://gateway.ai.shilijia.xyz/v1/video/generations' \
  --header 'Authorization: Bearer YOUR_API_KEY' \
  --header 'Content-Type: application/json' \
  --data-raw '{
  "model": "doubao-seedance-2-0",
  "prompt": "商务男士在明亮办公室内演讲，动作自然生动，电影级画质",
  "metadata": {
    "duration": 5,
    "ratio": "16:9",
    "resolution": "720p",
    "generate_audio": false,
    "watermark": false,
    "content": [
      {
        "type": "text",
        "text": "商务男士在明亮办公室内演讲，动作自然生动，电影级画质"
      },
      {
        "type": "image_url",
        "role": "reference_image",
        "image_url": {
          "url": "asset://YOUR_ASSET_ID"
        }
      }
    ]
  }
}'
```

提交成功响应：

```json
{
  "id": "task_TjyIFnCBCqj4UgdIkpP7mHFnZDbqZkx4",
  "task_id": "task_TjyIFnCBCqj4UgdIkpP7mHFnZDbqZkx4",
  "object": "video",
  "model": "doubao-seedance-2-0",
  "status": "queued",
  "progress": 0
}
```

#### 阿里百炼 Wan3.0 请求参数

以下兼容适用于百炼渠道的 `wan3.0-video`、`wan3.0-video-prime`，包括映射到这些模型的别名。不同百炼渠道均适用；其他渠道类型和百炼旧模型继续使用原有规范。

现有请求无需调整。接口仍为 `POST /v1/video/generations`（也支持 `/v1/videos`），请求头使用 `Content-Type: application/json` 和 `Authorization: Bearer YOUR_API_KEY`。

```json
{
  "model": "wan3.0-video",
  "prompt": "金毛小狗在阳光明媚的草地上奔跑，电影级画面",
  "image": "https://example.com/sample.png",
  "audio": false,
  "resolution": "720P",
  "ratio": "16:9",
  "duration": 5,
  "prompt_extend": true,
  "watermark": false,
  "seed": 0
}
```

将图片地址替换为实际地址；文生视频可省略 `image`。官方 `input/parameters` 和已有的 `metadata.input/metadata.parameters` 写法同样支持，无需迁移参数位置。响应和任务查询继续使用网关视频格式。

| 参数 | 支持范围 |
| --- | --- |
| `audio` | 布尔值；兼容字符串 `"true"` / `"false"`，`false` 请求关闭音轨 |
| `resolution` | `480P`、`720P`、`1080P`，兼容小写；网关默认 `720P` |
| `ratio` | `adaptive`、`21:9`、`16:9`、`4:3`、`1:1`、`3:4`、`9:16` |
| `size` | 原有分辨率或预设像素尺寸，如 `720P`、`1280*720`、`1280x720`，服务端转换为官方字段 |
| `duration` | 2～30 秒，默认 5 秒。按秒计费时支持 `-1` 智能时长。参考视频与输出合计不超过 30 秒 |
| `prompt_extend` / `watermark` | 布尔值，兼容字符串布尔值；智能改写默认开启 |
| `seed` | `-1` 或 `0`～`2147483647`；不指定时由上游随机生成 |

明确传入的 `false`、`0` 会保留。重复参数按 `metadata.parameters > parameters > 顶层字段` 逐字段合并；显式 `resolution/ratio` 优先于从 `size` 推导的值。`metadata.input` 的同名字段优先于顶层 `input`；明确给出的 `input.media` 优先于从旧图片字段生成的媒体列表。建议同一参数只写一次。

Wan3 渠道的参数覆盖在请求格式转换和参数校验前执行。条件可用 `original_model` 匹配用户提交的模型名，例如精确匹配 `wan3.0-video-480p` 后设置顶层 `size` 为 `480p`，随后转换为上游 `parameters.resolution: "480P"`。模型映射独立负责把公开模型名替换成上游模型名，模型后缀不会自动决定分辨率。`mode: "full"` 要求名称完全一致。

参数覆盖针对用户请求结构执行，仍遵循上述字段优先级：覆盖顶层 `size` 不会压过请求中显式的 `resolution`；需要强制覆盖时，应覆盖实际使用的 `parameters.resolution` 或 `metadata.parameters.resolution`。覆盖后的时长会重新校验，并用于计费估算和上游请求。原始请求快照保留用户提交的内容。

百炼旧模型（例如 Wan2.5）关闭音频仍使用 `metadata.parameters.audio: false`，类型及支持范围保持原有适配器行为。媒体类型和素材限制见[Wan3.0 官方文档](https://help.aliyun.com/zh/model-studio/wan3-video-generation-api-reference)。

#### 百炼 Wan3.0 与 HappyWan 的素材转存

| 请求素材 | Wan3.0 | HappyWan |
| --- | --- | --- |
| 首帧、尾帧、参考图片 | 可传 Base64 或 URL | 可传 Base64 或 URL |
| 参考视频 | Base64 由网关转存为 HTTPS URL | Base64 由网关转存为 HTTPS URL |
| 参考音频 | Base64 由网关转存为 HTTPS URL | 可传 Base64 或 URL |

Base64 以 `data:<MIME>;base64,<数据>` 放在 `input.media[].url`，或放在兼容的 `metadata.input.media[].url`。已有的外部 HTTPS URL 可直接传入。百炼上传接口返回的 `oss://dashscope-instant/...` 也可以直接传入。平台自己的私有 OSS 对象使用网关签发的 HTTPS URL。Wan3.0 的文档和网页素材使用 URL。

管理员在「系统设置 → 存储 → 对象存储」保存并测试阿里云 OSS 配置，再到「中转媒体临时存储」绑定该配置并启用。使用百炼可访问的公网 OSS Endpoint，Bucket 可以保持私有。签名有效期应覆盖上游排队和读取素材的时间，保留时间至少等于签名有效期。请求大小还受网关策略和模型素材限制约束。临时存储未启用时，需要转存的请求会返回明确错误。

[Wan3.0 素材格式](https://help.aliyun.com/zh/model-studio/wan3-video-generation-api-reference) · [HappyWan 素材格式](https://help.aliyun.com/zh/model-studio/happywan-video-generation-api-reference)

#### Wan3.0 分档模型（`wan3.0-video-480p` / `wan3.0-video-720p` / `wan3.0-video-1080p`）

如需按分辨率分档调用 Wan3.0 视频生成，可直接使用以下三档公开模型：

- `wan3.0-video-480p`（对应 `480P`）
- `wan3.0-video-720p`（对应 `720P`）
- `wan3.0-video-1080p`（对应 `1080P`）

请求仍走现有接口 `POST /v1/videos` 或 `POST /v1/video/generations`（`Content-Type: application/json`，`Authorization: Bearer YOUR_API_KEY`），兼容万相官方 `input` / `parameters` 结构及已有扁平/`metadata` 写法。

**能力与边界说明：**

| 维度 | 当前支持 | 暂不支持（明确报错，不降级成文生） |
| --- | --- | --- |
| 模型 | `wan3.0-video-480p`、`wan3.0-video-720p`、`wan3.0-video-1080p` | `wan3.0-video-prime` 系列 |
| 生成模式 | 文生视频、首帧或首尾帧图生视频、参考图／参考音频／参考视频生视频、参考文件或网页 | 视频重绘、首尾帧与参考素材混用 |
| 素材格式 | 公网 HTTP(S) 图片、音频、参考视频、文件和网页 URL；启用临时存储后，图片、音频和参考视频的合法 Base64 会转为限时签名 HTTPS URL | `multipart/form-data`、文件或网页 Base64、`oss://`、`asset://` |
| 兼容入参别名 | 除 `input.media` 及 `image` / `images` / `input.first_frame_url` / `input.last_frame_url` / `input.img_url` / `input.audio_url` 外，支持顶层 `first_frame_image`（首帧）与 `last_frame_image`（尾帧）；`input.audio_url` 在未提供显式 `input.media` 时回退为 `reference_audio`（公网 HTTP(S) 音频 URL）；提示词以 `input.prompt` / 顶层 `prompt` 为准，不解析顶层 `messages` | 非法字段类型/空值、`first_frame_image` / `last_frame_image` 与其他同槽位旧图片字段混用冲突、仅传尾帧无首帧、首尾帧与 `input.audio_url` / `reference_audio` 混用 |
| 时长与数量 | 固定 `2`～`30` 秒整数（默认 `5` 秒），单次固定生成 `1` 条；参考音频时长等媒体约束由上游校验 | 自动时长（`-1`）、批量生成（`n > 1` / `copies > 1`） |
| 分辨率与比例 | `parameters.resolution` 需与所选模型档位一致（缺省时按模型档位补齐）；`ratio` 支持 `adaptive`、`21:9`、`16:9`、`4:3`、`1:1`、`3:4`、`9:16` | 模型档位与 `resolution` / `size` 冲突 |
| 其它参数 | `audio`（布尔值，仅控制输出视频音轨，不等同于输入参考音频）、`seed`（`-1` 或 `0`～`2147483647`）；文件或网页模式允许省略 `prompt_extend` 或传 `true` | 独立控制 `prompt_extend`、`watermark`、`negative_prompt`、`template` |

> [!NOTE]
> - 显式非空 `input.media` 优先于所有兼容图片/音频别名（包括 `first_frame_image` / `last_frame_image` / `image` / `images` / `input.audio_url`），不会重复叠加素材；未传显式 `input.media` 时，同一帧槽位不得同时通过多个别名传入。
> - 公网媒体和网页链接按原地址发给上游。图片、参考音频和参考视频以 Base64 传入时，网关使用「中转媒体临时存储」上传并签名。需要暂存时，策略禁用、输入非法或上传失败会返回错误，相关预扣按任务失败流程退还。上游请求快照会隐藏敏感签名。
> - 启用视频按秒计费且输入视频单价大于零时，网关在提交前读取可信视频时长，并把输入费用计入预扣。公开视频链接仍保持原样。任务最终失败时平台退还预扣额度。

文档或网页通过 `input.media` 传入对象。例如 `{"type":"file","url":"https://example.com/guide.pdf"}` 或 `{"type":"link","url":"https://example.com/article"}`。文档可用 PDF、PPTX 等上游支持的格式，网页需无需登录即可读取。网关使用公开 URL 透传给上游处理，并按生成视频的时长计费。

##### (1) 文生视频示例（官方 `input` / `parameters` 写法）

```bash
curl --fail-with-body --request POST 'https://gateway.ai.shilijia.xyz/v1/videos' \
  --header 'Authorization: Bearer YOUR_API_KEY' \
  --header 'Content-Type: application/json' \
  --data-raw '{
  "model": "wan3.0-video-720p",
  "parameters": {
    "resolution": "720P",
    "duration": 15,
    "ratio": "9:16"
  },
  "input": {
    "prompt": "阳光洒在海面上，海浪轻拍金色沙滩，航拍镜头缓慢推进，电影级质感"
  }
}'
```

##### (2) 首尾帧生视频示例

```json
{
  "model": "wan3.0-video-720p",
  "parameters": {
    "resolution": "720P",
    "duration": 5,
    "ratio": "16:9",
    "audio": true
  },
  "input": {
    "prompt": "镜头从清晨庭院平滑过渡到暮色灯火，微风吹动树叶",
    "media": [
      { "type": "first_frame", "url": "https://example.com/start.png" },
      { "type": "last_frame", "url": "https://example.com/end.png" }
    ]
  }
}
```

##### (3) 多参考图生视频示例

```json
{
  "model": "wan3.0-video-1080p",
  "parameters": {
    "resolution": "1080P",
    "duration": 6,
    "ratio": "16:9"
  },
  "input": {
    "prompt": "参考人物在咖啡馆窗边自然交流，画面柔和电影感",
    "media": [
      { "type": "reference_image", "url": "https://example.com/ref-1.png" },
      { "type": "reference_image", "url": "https://example.com/ref-2.png" }
    ]
  }
}
```

##### (4) 查询状态与获取成片

提交成功后，可通过以下两套现有查询接口获取状态与成片：

- **OpenAI 视频接口**：`GET /v1/videos/{task_id}`
  - 完成后返回 `status: "completed"`，成片地址位于 `metadata.url`（也可通过 `GET /v1/videos/{task_id}/content` 下载视频流，或通过 `GET /v1/videos/{task_id}/content-info` 查询下发模式）。
- **网关兼容接口**：`GET /v1/video/generations/{task_id}`
  - 返回统一状态 `data.status`（`queued` / `processing` / `succeeded` / `failed`），完成后同时提供 `data.url` 与 `data.result_url`。

> [!TIP]
> 成片临时链接或代理下载存在有效期限制；任务完成后请及时通过返回的直链或 `GET /v1/videos/{task_id}/content` 下载并转存至自有存储。若链接已过期，下载接口将返回 `410 Gone`。

### 2. 网关兼容视频任务轮询 (GET /v1/video/generations/{task_id})

提供实时百分比进度（`progress`）的扩展状态展示：

```bash
curl --fail-with-body --request GET 'https://gateway.ai.shilijia.xyz/v1/video/generations/task_TjyIFnCBCqj4UgdIkpP7mHFnZDbqZkx4' \
  --header 'Authorization: Bearer YOUR_API_KEY'
```

成功响应 (已完成 · 100%)：

```json
{
  "code": "success",
  "data": {
    "task_id": "task_TjyIFnCBCqj4UgdIkpP7mHFnZDbqZkx4",
    "status": "SUCCESS",
    "progress": "100%",
    "result_url": "https://gateway.ai.shilijia.xyz/output/video/task_xxx.mp4"
  }
}
```

---

## 四、可灵 Kling 4.0 原生接口与计费配置

可灵 `kling-4.0` 复用已有 `Kling`（类型 `50`）渠道，同时支持官方原生接口与 `/v1/videos`（或 `/v1/video/generations`）兼容调用；旧可灵模型（`kling-v1`、`kling-v1-6`、`kling-v2-master`、`kling-v2-5-turbo`、`kling-v2-6`、`kling-v3`）继续走原有 `/kling/v1/videos/*` 与 `/v1/videos` 路径，行为不变。

### 1. 渠道与计费配置

- **渠道类型**：`Kling`（`50`）
- **Base URL**：可灵官方地址（如 `https://api-beijing.klingai.com` 或 `https://api-singapore.klingai.com`，默认 `https://api.klingai.com`）或上游网关地址
- **密钥格式**：官方直连填 `accessKey|secretKey`（多 Key 按行分隔，轮询自动复用提交时的同一凭据）；中转网关填 `sk-...`
- **模型列表**：填入 `kling-4.0`（支持渠道模型映射，例如将公开别名映射到 `kling-4.0`）
- **推荐计费模式**：在「系统设置 → 模型定价」为 `kling-4.0` 开启 `video_per_second`（按秒计费），按站点自身 USD/秒单价配置 `720P` 与 `1080P` 的 `output_price_per_second` / `input_video_price_per_second`：
  - 提交时按请求清晰度（默认 `1080P`）、请求时长（`3`–`30` 秒整数；省略时长时按 `30` 秒保守预留）及参考视频输入（`feature_video`/`base_video` 探测时长，`element` 按 `30` 秒保守预留）预扣；
  - 任务成功后按可灵返回的实际成片时长（`outputs[].duration`）与输入视频时长（`usage.input_duration`）按站点单价差额结算；任务失败自动退还预扣。

- 使用普通固定价格时，按每次请求的站点价格计费。

### 2. 原生接口路径与请求示例

原生路径同时提供厂商根路径与 `/kling` 前缀路径：

- 文生视频：`POST /text-to-video/kling-4.0`（或 `/kling/text-to-video/kling-4.0`）
- 图生视频：`POST /image-to-video/kling-4.0`（或 `/kling/image-to-video/kling-4.0`）
- 全能参考 / 参考视频：`POST /omni-video/kling-4.0`（或 `/kling/omni-video/kling-4.0`）
- 任务查询：`GET /tasks?task_ids={task_id}`（或 `/kling/tasks?task_ids={task_id}`）

查询时将网关返回的任务 ID 传给 `task_ids`。网关校验任务归属，未开放按 `external_task_ids` 查询。官方字段可对照[文生视频](https://klingai.com/document-api/api/video/4-0/text-to-video)、[图生视频](https://klingai.com/document-api/api/video/4-0/image-to-video)、[全能参考](https://klingai.com/document-api/api/video/4-0/video-omni)和 [Flash 全能参考](https://klingai.com/document-api/api/video/4-0-flash/video-omni)。

上述创建路径也可使用 `kling-4.0-flash`。原生请求从路径识别公开模型名，校验通过后保留原始 JSON，模型映射作用于发往上游的路径。旧版 `/kling/v1/videos/text2video` 和 `/kling/v1/videos/image2video` 保留厂商字段以及显式的 `0`、`false`。同时传入 `model` 与 `model_name` 时两者须一致。

使用 `/v1/videos` 或 `/v1/video/generations` 时，在可灵请求体顶层增加 `model` 即可。可直接传入 `contents`、`settings`、`options`，也可以沿用 `metadata` 中的写法。同一个对象只放在一处。显式 `contents` 不与 `image`、`images`、`input_reference` 混用。通用入口按素材选择文生、图生或全能参考接口，仍通过已配置的 Kling 渠道派发。

> [!NOTE]
> 标准版支持 720p、1080p、4k，HDR 仅限 1080p 和 4k。Flash 支持 720p、3–20 秒。全能参考的 `settings.audio=original` 需要 `feature_video` 或 `base_video`，不能同时引用音色。水印使用 `options.watermark_info.enabled`。启用多媒体计费后，网关暂不接收 `element`，因为无法据此核验素材是图片还是视频。
>
> 标准版 `settings.duration` 仅支持 `3`–`30` 秒整数（可省略，由上游决定时长）；`options.callback_url` 与 `options.external_task_id` 由网关拒绝（返回 400），请通过任务查询接口轮询。`/v1/videos` 传入 `size`（`WIDTHxHEIGHT`）时自动映射 `720p`/`1080p`/`4k`，文生/全能参考自动取最接近的官方比例（`16:9`、`9:16`、`1:1`、`21:9`、`4:3`、`3:4`），图生视频不下发 `aspect_ratio`。

```bash
# 1. 原生全能参考视频提交（omni-video）
curl --fail-with-body --request POST 'https://gateway.ai.shilijia.xyz/omni-video/kling-4.0' \
  --header 'Authorization: Bearer YOUR_API_KEY' \
  --header 'Content-Type: application/json' \
  --data-raw '{
  "contents": [
    { "type": "prompt", "text": "保持 @video_1 的运镜风格，将主体放在雨夜霓虹街头" },
    { "type": "feature_video", "url": "https://example.com/ref.mp4", "id": "video_1" }
  ],
  "settings": {
    "resolution": "1080p",
    "aspect_ratio": "4:3",
    "duration": 10
  }
}'

# 2. 原生任务状态查询
curl --fail-with-body --request GET 'https://gateway.ai.shilijia.xyz/tasks?task_ids=task_xxxx' \
  --header 'Authorization: Bearer YOUR_API_KEY'
```

## 五、Kling 4.5 Preview

在「模型价格」选择视频按秒、按输出时长，分别设置 480P 样片与 1080P 正片单价。每次提交独立计费。下表列出上游模型名，使用公开别名时需在渠道设置模型映射。样片和转正请使用相同的公开模型名。

| 渠道 | 上游模型 | 提交与查询 |
| --- | --- | --- |
| 可灵 | `kling-4.5-preview` | `POST /text-to-video/{model}`、`/image-to-video/{model}`、`/draft-to-video/{model}`，可加 `/kling` 前缀。查询 `GET /tasks?task_ids={id}` |
| 百炼 | `kling/kling-v4.5-preview-video-generation` | `POST /api/v1/services/aigc/video-generation/video-synthesis`，带 `X-DashScope-Async: enable`。查询 `GET /api/v1/tasks/{id}` |

两个渠道均支持文生、首帧及首尾帧生成，时长 3～45 秒，SDR、有声。未传时长时，提示词也能决定时长，因此按 45 秒预扣。可灵以 `usage.output_duration` 结算，文件时长仅供展示。百炼使用 `usage.output_video_duration` 核对 `usage.duration`。可灵原生还可在图生视频接口使用最多 9 个带独立 `id` 的 `refer_image`，不能混用首尾帧。详见[可灵图生视频](https://kling.ai/document-api/api/video/4-5-preview/image-to-video)和[百炼可灵](https://help.aliyun.com/zh/model-studio/kling-video-generation-api-reference/)。

| 操作 | 可灵请求体 | 百炼请求体 |
| --- | --- | --- |
| 生成样片 | `{"prompt":"海浪","settings":{"resolution":"480p","duration":10}}` | `{"model":"kling/kling-v4.5-preview-video-generation","input":{"prompt":"海浪"},"parameters":{"resolution":"480p","duration":10}}` |
| 转正片 | `{"draft_id":"task_xxx","settings":{"resolution":"1080p"}}` | `{"model":"kling/kling-v4.5-preview-video-generation","input":{"draft_id":"task_xxx"}}` |

查询样片成功后，取可灵的 `data[0].outputs[0].id` 或百炼的 `output.id` 作为 `draft_id`。通用 `/v1/videos` 入口可在请求体顶层指定 `model`，查询时读取 `metadata.draft_id`。网关使用平台任务 ID 关联已结算样片，校验用户、模型、渠道、密钥与有效期。转正沿用样片时长，不能修改素材、提示词或比例。有效期通常为 14 天，按[可灵返回的到期时间](https://kling.ai/document-api/api/video/4-5-preview/draft-to-video)优先判断。直接生成 1080P 可省略分辨率，无需先生成样片。
