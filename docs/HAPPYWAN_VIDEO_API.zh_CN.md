# HappyWan 视频生成 API

**服务地址**　`https://gateway.ai.shilijia.xyz`

**鉴权**　所有请求携带 `Authorization: Bearer <API_KEY>`。提交时使用 `Content-Type: application/json`。

三种接口任选一种。提交一次后，使用对应的 GET 接口查询，直到任务成功、失败或取消。示例均为 720P、5 秒、16:9、无音频，开启水印和尾帧。任务 ID 和下载地址为示例值。

| 接口 | 提交后取 ID | 成功状态 | 视频地址 | 尾帧地址 | 帧率与画幅 |
|---|---|---|---|---|---|
| 百炼原生 | `output.task_id` | `SUCCEEDED` | `output.video_url` | `output.last_frame_url` | `usage.fps`、`usage.ratio` |
| 通用视频 | `id` | `succeeded` | `data.url` | `data.last_frame_url` | `data.usage.fps`、`data.usage.ratio` |
| OpenAI 兼容 | `id` | `completed` | `metadata.url` | `metadata.last_frame_url` | `metadata.usage.fps`、`metadata.usage.ratio` |

## 取消排队中的任务（三种接口通用）

[取消任务联调说明与验收用例](./HAPPYWAN_CANCEL_TEST.zh_CN.md)

`POST /api/v1/tasks/{task_id}/cancel`

使用提交时网关返回的 `output.task_id` 或 `id`。只需携带 API Key，无需请求体和 `X-DashScope-Async`。

```bash
curl -X POST "https://gateway.ai.shilijia.xyz/api/v1/tasks/${TASK_ID}/cancel" \
  -H "Authorization: Bearer ${API_KEY}"
```

取消请求成功时返回 HTTP 200 和 `{"request_id":"req_cancel"}`。使用原查询接口确认最终状态。百炼原生返回 `CANCELED`，通用视频的 `data.status` 为 `failed` 或 `FAILURE`，OpenAI 兼容接口的 `status` 为 `failed`。这两种接口需结合取消回执和退款记录核对。网关在后台确认取消后退回预扣额度。

已开始生成或已结束的未取消任务返回 HTTP 400（`UnsupportedOperation`）。重复请求已确认取消的任务不会重复退款。若返回 HTTP 502，取消结果未确认，请先查询原任务状态。

## 1. 百炼原生

### 创建任务

`POST /api/v1/services/aigc/video-generation/video-synthesis`

提交时必须额外携带 `X-DashScope-Async: enable`。

**请求体**

```json
{
  "model": "happywan",
  "input": {
    "prompt": "一艘红色小帆船从左向右缓缓驶过清澈的蓝色湖面，远处是雪山，固定镜头，阳光自然，真实摄影风格。"
  },
  "parameters": {
    "resolution": "720P",
    "duration": 5,
    "ratio": "16:9",
    "audio": false,
    "watermark": true,
    "return_last_frame": true
  }
}
```

**提交成功 · HTTP 200**

```json
{
  "output": {
    "task_id": "task_native_example",
    "task_status": "PENDING"
  },
  "request_id": "req_submit"
}
```

### 查询任务

`GET /api/v1/tasks/{task_id}`

`output.task_status` 取值为 `PENDING`、`RUNNING`、`SUCCEEDED`、`FAILED`、`CANCELED`。若暂时返回 `UNKNOWN`，请使用原任务 ID 稍后查询。

**生成成功 · HTTP 200**

```json
{
  "model": "happywan",
  "output": {
    "end_time": "2026-12-15 23:24:18.721",
    "last_frame_url": "https://cdn.example.com/last-frame.jpg",
    "orig_prompt": "一艘红色小帆船从左向右缓缓驶过清澈的蓝色湖面，远处是雪山，固定镜头，阳光自然，真实摄影风格。",
    "output_format": "mp4",
    "scheduled_time": "2026-12-15 23:17:35.756",
    "submit_time": "2026-12-15 23:17:19.150",
    "task_id": "task_native_example",
    "task_status": "SUCCEEDED",
    "video_url": "https://cdn.example.com/video.mp4"
  },
  "request_id": "req_query",
  "usage": {
    "SR": 720,
    "duration": 5,
    "fps": 24,
    "input_video_duration": 0,
    "output_format": "mp4",
    "output_video_duration": 5,
    "ratio": "16:9",
    "served_model": "happywan",
    "video_count": 1
  }
}
```

## 2. 通用视频

### 创建任务

`POST /v1/video/generations`

**请求体**

```json
{
  "model": "happywan-720p",
  "prompt": "一艘红色小帆船从左向右缓缓驶过清澈的蓝色湖面，远处是雪山，固定镜头，阳光自然，真实摄影风格。",
  "parameters": {
    "resolution": "720P",
    "duration": 5,
    "ratio": "16:9",
    "audio": false,
    "watermark": true,
    "return_last_frame": true
  }
}
```

**提交成功 · HTTP 200**

```json
{
  "id": "task_generic_example",
  "task_id": "task_generic_example",
  "object": "video",
  "model": "happywan-720p",
  "status": "queued",
  "progress": 0,
  "created_at": 1797347839
}
```

### 查询任务

`GET /v1/video/generations/{id}`

`data.status` 取值为 `queued`、`processing`、`succeeded`、`failed`。

**生成成功 · HTTP 200**

```json
{
  "code": "success",
  "message": "",
  "data": {
    "error": null,
    "format": "mp4",
    "last_frame_url": "https://cdn.example.com/last-frame.jpg",
    "metadata": null,
    "model_name": "happywan-720p",
    "progress": "100%",
    "result_url": "https://cdn.example.com/video.mp4",
    "status": "succeeded",
    "task_id": "task_generic_example",
    "url": "https://cdn.example.com/video.mp4",
    "usage": {
      "duration": 5,
      "input_video_duration": 0,
      "output_video_duration": 5,
      "video_count": 1,
      "SR": 720,
      "fps": 24,
      "ratio": "16:9"
    }
  }
}
```

## 3. OpenAI 兼容

### 创建任务

`POST /v1/videos`

**请求体**

```json
{
  "model": "happywan-720p",
  "prompt": "一艘红色小帆船从左向右缓缓驶过清澈的蓝色湖面，远处是雪山，固定镜头，阳光自然，真实摄影风格。",
  "size": "1280x720",
  "seconds": "5",
  "metadata": {
    "parameters": {
      "audio": false,
      "watermark": true,
      "return_last_frame": true
    }
  }
}
```

**提交成功 · HTTP 200**

```json
{
  "id": "task_openai_example",
  "task_id": "task_openai_example",
  "object": "video",
  "model": "happywan-720p",
  "status": "queued",
  "progress": 0,
  "created_at": 1797347839
}
```

### 查询任务

`GET /v1/videos/{id}`

`status` 取值为 `queued`、`in_progress`、`completed`、`failed`。

**生成成功 · HTTP 200**

```json
{
  "id": "task_openai_example",
  "object": "video",
  "model": "happywan-720p",
  "status": "completed",
  "progress": 100,
  "created_at": 1797347839,
  "completed_at": 1797348258,
  "seconds": "5",
  "metadata": {
    "last_frame_url": "https://cdn.example.com/last-frame.jpg",
    "url": "https://cdn.example.com/video.mp4",
    "usage": {
      "duration": 5,
      "input_video_duration": 0,
      "output_video_duration": 5,
      "video_count": 1,
      "SR": 720,
      "fps": 24,
      "ratio": "16:9"
    }
  }
}
```

## 4. 请求参数

| 参数 | 类型 | 说明 |
|---|---|---|
| `model` | string，必填 | 原生接口使用 `happywan` 或 `happywan-prime`。兼容接口填写已开通的模型 ID，例如 `happywan-720p`、`happywan-prime-720p`。分辨率须与模型档位一致。 |
| `prompt` | string | 文本提示词，最多 25,000 字符。原生接口放在 `input.prompt`。提示词和素材至少提供一项。 |
| `input.media` | array | 素材列表，每项提供 `type` 和 `url`，建议使用可公开读取的 HTTPS 地址。 |
| `resolution` | string | `480P`、`720P`、`1080P`。已开通 4K 的 `happywan-prime` 可传 `4K`。原生接口未指定档位时默认 `1080P`。 |
| `dynamic_range` | string | 4K 动态范围，`sdr`（默认）或 `hdr`。4K SDR 和 4K HDR 分别定价。 |
| `duration` | integer | 生成时长，单位秒，取值 2–45。`-1` 为智能时长，需支持按秒计费。原生接口默认 `-1`，两个兼容接口默认 5 秒。 |
| `ratio` | string | `adaptive`、`21:9`、`16:9`、`4:3`、`1:1`、`3:4`、`9:16`。 |
| `audio` | boolean | 是否生成音频，默认 `true`。 |
| `watermark` | boolean | 是否添加可见水印，默认 `false`。 |
| `return_last_frame` | boolean | 是否返回尾帧图片地址，默认 `false`。设为 `true` 后在任务成功时读取 `last_frame_url`。 |
| `output_format` | string | `mp4`（默认）或 `mov`。 |
| `reference_task_type` | string | `auto`（默认）、`reference`（参考生成）、`edit`（编辑）、`extend`（延长）。 |

百炼原生和通用视频将生成参数放在 `parameters`。OpenAI 兼容接口用顶层 `seconds`（字符串）和 `size`（如 `1280x720`）指定时长及尺寸，其余生成参数放在 `metadata.parameters`。同一参数仅填写一次。

### HappyWan Prime 4K HDR 文生视频（需开通）

百炼原生提交示例。4K 使用 MP4，`UHD` 为 3840×2160，`DCI` 为 4096×2160。首尾帧图生视频不支持 4K。

```json
{
  "model": "happywan-prime",
  "input": { "prompt": "雪山日出，湖面泛起金色波纹。" },
  "parameters": {
    "resolution": "4K",
    "dynamic_range": "hdr",
    "ratio": "UHD",
    "duration": 2,
    "output_format": "mp4",
    "audio": false
  }
}
```

通用视频可用已开通的 `happywan-prime-4k`，保留上述 `parameters`。OpenAI 兼容接口可用 `size: "3840x2160"` 或 `"4096x2160"`，将 `dynamic_range` 放入 `metadata.parameters`。查询成功时 `usage.SR` 为 `2160`，`usage.dynamic_range` 按服务端实际返回读取，字段缺失时请勿推断已生成 HDR。

### 素材示例

将以下 `input` 放入请求体，替换文生视频示例中的提示词。首尾帧是输入素材，`return_last_frame` 控制是否返回成片尾帧。

```json
{
  "input": {
    "prompt": "镜头缓慢推进，帆船从湖面驶向远方。",
    "media": [
      { "type": "first_frame", "url": "https://cdn.example.com/start.jpg" },
      { "type": "last_frame", "url": "https://cdn.example.com/end.jpg" }
    ]
  }
}
```

| 素材类型 | 数量与限制 |
|---|---|
| `first_frame`、`last_frame` | 首帧、尾帧各最多 1 张，不与参考素材混用。 |
| `reference_image` | 最多 50 张。 |
| `reference_video` | 最多 10 段，合计不超过 45 秒。 |
| `reference_audio` | 最多 10 段，合计不超过 45 秒。 |

文生视频和首尾帧生成使用 `auto`。编辑和延长均需参考视频且 `ratio` 为 `adaptive`。编辑需设 `duration=-1`，延长仅传 `reference_video`。

## 5. 结果与错误

| 计量字段 | 含义 |
|---|---|
| `fps`、`ratio` | 成片帧率和画幅比例。帧率为返回字段，无需在请求中指定。 |
| `SR`、`video_count` | 分辨率档位和成片数量。例如 `720` 对应 720P。 |
| `input_video_duration`、`output_video_duration` | 参考视频时长和成片时长，单位秒。 |
| `duration` | 计量总时长，单位秒。含参考视频时，读取成片时长请使用 `output_video_duration`。 |

建议每 5–10 秒查询一次。下载地址有时效，请在生成成功后及时保存视频和尾帧。HTTP 200 仅表示请求成功，仍须检查任务状态。

**参数错误示例 · 百炼原生 · HTTP 400**

```json
{
  "request_id": "req_error",
  "code": "InvalidParameter",
  "message": "Resolution conflicts with the model tier."
}
```

HTTP 401 请检查密钥，403 请检查模型权限，429 请降低请求频率。提交超时后如已获得任务 ID，请先查询原任务，避免重复生成。
