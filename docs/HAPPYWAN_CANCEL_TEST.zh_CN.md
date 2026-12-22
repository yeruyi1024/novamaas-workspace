# HappyWan 取消任务联调说明

适用于 HappyWan 和 HappyWan Prime。**三种提交方式共用一个取消接口，查询仍走各自的接口。** 请在已部署取消功能的测试网关上操作，使用创建任务时的 API Key。

## 1. 取提交响应里的任务 ID

| 提交方式 | 提交路径（POST） | 取值字段 | 查询路径（GET） |
|---|---|---|---|
| 百炼原生 | `/api/v1/services/aigc/video-generation/video-synthesis` | `output.task_id` | `/api/v1/tasks/{task_id}` |
| 通用视频 | `/v1/video/generations` | `id` | `/v1/video/generations/{task_id}` |
| OpenAI 兼容 | `/v1/videos` | `id` | `/v1/videos/{task_id}` |

只使用网关提交响应中的任务 ID，例如 `task_example`。请勿填入 `request_id`、查询结果里的数字主键或供应商作业号。

## 2. 趁任务排队时立即取消

`POST /api/v1/tasks/{task_id}/cancel`

**提交回执中的 `PENDING` 或 `queued` 不保证仍能取消。** 供应商可能已经开始处理，查询状态会有延迟。请拿到 ID 后立即发起取消，无需先查状态。若返回 HTTP 400（`UnsupportedOperation`），任务可能继续生成并计费。

仅需 `Authorization: Bearer <API_KEY>`，无需请求体或 `X-DashScope-Async`。请将环境变量 `BASE_URL` 设为测试网关根地址，去掉末尾的 `/`，不要附带 `/v1`。将 `API_KEY` 设为测试密钥，`TASK_ID` 设为上一步取得的任务 ID。

```bash
curl -sS -i -X POST "${BASE_URL}/api/v1/tasks/${TASK_ID}/cancel" \
  -H "Authorization: Bearer ${API_KEY}"
```

**成功示例 · HTTP 200**

```json
{"request_id":"req_cancel_example"}
```

保存这次取消的 `request_id`。HTTP 200 表示取消请求已受理或任务已确认取消。最终状态和额度退回可能稍后更新。

## 3. 用原接口查询并验收

从下面三条命令里选择与提交方式对应的一条。若仍在排队，间隔 5–10 秒再查询。不要重新提交视频。

```bash
# 百炼原生
curl -sS "${BASE_URL}/api/v1/tasks/${TASK_ID}" -H "Authorization: Bearer ${API_KEY}"

# 通用视频
curl -sS "${BASE_URL}/v1/video/generations/${TASK_ID}" -H "Authorization: Bearer ${API_KEY}"

# OpenAI 兼容
curl -sS "${BASE_URL}/v1/videos/${TASK_ID}" -H "Authorization: Bearer ${API_KEY}"
```

| 提交方式 | 取消后的查询结果 |
|---|---|
| 百炼原生 | `output.task_status` 为 `CANCELED` |
| 通用视频 | `data.status` 为 `failed`，部分渠道在后台结算后返回 `FAILURE` |
| OpenAI 兼容 | `status` 为 `failed` |

通用视频和 OpenAI 兼容接口也用失败状态表示普通生成失败。**仅凭失败状态无法确认取消成功。** 请同时核对取消回执、可用的错误详情和退款记录。若仍无法区分，请提供任务 ID 和取消请求的 `request_id` 供平台核对。

- **排队取消**　提交一条可取消的测试任务，拿到 ID 后立即取消。后台确认取消后，预扣额度应全额退回一次。
- **重复取消**　确认已取消后，再用同一 ID 取消一次。预期 HTTP 200，额度不再增加。
- **生成中取消**　选取已在生成中的测试任务。预期 HTTP 400，错误码为 `UnsupportedOperation`，原任务继续执行，可能正常计费。若首次测试就收到此错误，可能已错过排队窗口。

## 4. 异常处理与反馈

| HTTP 状态 | 处理方式 |
|---|---|
| 401 / 403 | 检查密钥和访问权限。 |
| 404 | 核对测试环境、任务 ID、所属账号和模型权限。 |
| 429 | 降低频率，稍后查询原任务。 |
| 502 / 503 或请求超时 | 取消结果未确认。先查原任务并核对额度，避免重复提交视频。 |

反馈时请附上测试时间和时区、提交方式、模型、任务 ID、取消请求的 HTTP 状态与响应、最终查询状态和退款情况。请隐藏 API Key 和素材地址。
