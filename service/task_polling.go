package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
)

// TaskPollingAdaptor 定义轮询所需的最小适配器接口，避免 service -> relay 的循环依赖
type TaskPollingAdaptor interface {
	Init(info *relaycommon.RelayInfo)
	FetchTask(baseURL string, key string, body map[string]any, proxy string) (*http.Response, error)
	ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error)
	// AdjustBillingOnComplete 在任务到达终态（成功/失败）时由轮询循环调用。
	// 返回正数触发差额结算（补扣/退还），返回 0 保持预扣费金额不变。
	AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int
}

type taskDataSanitizer interface {
	SanitizeTaskData(publicTaskID string, respBody []byte) []byte
}

type taskResultWithIDParser interface {
	ParseTaskResultForTask(upstreamTaskID string, respBody []byte) (*relaycommon.TaskInfo, error)
}

// GetTaskAdaptorFunc 由 main 包注入，用于获取指定平台的任务适配器。
// 打破 service -> relay -> relay/channel -> service 的循环依赖。
var GetTaskAdaptorFunc func(platform constant.TaskPlatform) TaskPollingAdaptor

// sweepTimedOutTasks 在主轮询之前独立清理超时任务。
// 每次最多处理 100 条，剩余的下个周期继续处理。
// 使用 per-task CAS (UpdateWithStatus) 防止覆盖被正常轮询已推进的任务。
func sweepTimedOutTasks(ctx context.Context) {
	if constant.TaskTimeoutMinutes <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	tasks := model.GetTimedOutUnfinishedTasks(cutoff, 100)
	if len(tasks) == 0 {
		return
	}

	reason := fmt.Sprintf("任务超时（%d分钟）", constant.TaskTimeoutMinutes)
	legacyReason := "任务超时（旧系统遗留任务，不进行退款，请联系管理员）"
	now := time.Now().Unix()
	timedOutCount := 0

	for _, task := range tasks {
		isLegacy := task.SubmitTime > 0 && task.SubmitTime < model.TaskRefundLegacyCutoff

		oldStatus := task.Status
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
			task.Status = model.TaskStatusUnknown
			task.FailReason = "media task timeout, reservation retained for reconciliation"
			bc.MediaBilling.Status = "review"
		} else if isLegacy {
			task.FailReason = legacyReason
			// 旧系统任务明确不退款，随终态 CAS 一并清掉 quota，
			// 避免留下可再次退款的计费状态。
			task.Quota = 0
		} else {
			task.FailReason = reason
		}

		won, err := task.UpdateWithStatus(oldStatus)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("sweepTimedOutTasks CAS update error for task %s: %v", task.TaskID, err))
			continue
		}
		if !won {
			logger.LogInfo(ctx, fmt.Sprintf("sweepTimedOutTasks: task %s already transitioned, skip", task.TaskID))
			continue
		}
		timedOutCount++
		if !isLegacy && task.Status == model.TaskStatusFailure && task.Quota != 0 {
			RefundTaskQuota(ctx, task, reason)
		}
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("sweepTimedOutTasks: timed out %d tasks", timedOutCount))
	}
}

// TaskPollSummary is the result recorded on an async_task_poll system task row,
// summarizing one polling pass.
type TaskPollSummary struct {
	UnfinishedTasks  int `json:"unfinished_tasks"`
	PlatformsScanned int `json:"platforms_scanned"`
	NullTasksFailed  int `json:"null_tasks_failed"`
}

// RunTaskPollingOnce performs one async-task (Suno/video) polling pass
// synchronously. It honors ctx cancellation (the system-task runner cancels it
// when the lease is lost) and, when report is non-nil, reports progress as
// (processedPlatforms, totalPlatforms). It returns immediately if the task
// adaptor factory has not been wired yet, to avoid a nil call during startup.
func RunTaskPollingOnce(ctx context.Context, report func(processed, total int)) TaskPollSummary {
	summary := TaskPollSummary{}
	if GetTaskAdaptorFunc == nil {
		return summary
	}
	if ctx == nil {
		ctx = context.Background()
	}

	common.SysLog("任务进度轮询开始")
	sweepTimedOutTasks(ctx)
	allTasks := model.GetAllUnFinishSyncTasks(constant.TaskQueryLimit)
	summary.UnfinishedTasks = len(allTasks)
	platformTask := make(map[constant.TaskPlatform][]*model.Task)
	for _, t := range allTasks {
		platformTask[t.Platform] = append(platformTask[t.Platform], t)
	}

	totalPlatforms := len(platformTask)
	processedPlatforms := 0
	for platform, tasks := range platformTask {
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(processedPlatforms, totalPlatforms)
		}
		processedPlatforms++
		if len(tasks) == 0 {
			continue
		}
		summary.PlatformsScanned++
		taskChannelM := make(map[int][]string)
		taskM := make(map[string]*model.Task)
		nullTaskIds := make([]int64, 0)
		for _, task := range tasks {
			upstreamID := task.GetUpstreamTaskID()
			if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
				// An intent is persisted before POST. Never poll its placeholder as
				// though it were a provider task ID.
				if task.Status == model.TaskStatusNotStart && upstreamID == task.TaskID {
					continue
				}
			}
			if upstreamID == "" {
				// 统计失败的未完成任务
				nullTaskIds = append(nullTaskIds, task.ID)
				continue
			}
			taskM[upstreamID] = task
			taskChannelM[task.ChannelId] = append(taskChannelM[task.ChannelId], upstreamID)
		}
		if len(nullTaskIds) > 0 {
			summary.NullTasksFailed += len(nullTaskIds)
			err := model.TaskBulkUpdateByID(nullTaskIds, map[string]any{
				"status":   "FAILURE",
				"progress": "100%",
			})
			if err != nil {
				logger.LogError(ctx, fmt.Sprintf("Fix null task_id task error: %v", err))
			} else {
				logger.LogInfo(ctx, fmt.Sprintf("Fix null task_id task success: %v", nullTaskIds))
			}
		}
		if len(taskChannelM) == 0 {
			continue
		}

		DispatchPlatformUpdate(ctx, platform, taskChannelM, taskM)
	}
	if report != nil && ctx.Err() == nil {
		report(totalPlatforms, totalPlatforms)
	}
	common.SysLog("任务进度轮询完成")
	return summary
}

// DispatchPlatformUpdate 按平台分发轮询更新
func DispatchPlatformUpdate(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch platform {
	case constant.TaskPlatformMidjourney:
		// MJ 轮询由其自身处理，这里预留入口
	case constant.TaskPlatformSuno:
		_ = UpdateSunoTasks(ctx, taskChannelM, taskM)
	default:
		if err := UpdateVideoTasks(ctx, platform, taskChannelM, taskM); err != nil {
			common.SysLog(fmt.Sprintf("UpdateVideoTasks fail: %s", err))
		}
	}
}

// UpdateSunoTasks 按渠道更新所有 Suno 任务
func UpdateSunoTasks(ctx context.Context, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelId, taskIds := range taskChannelM {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := updateSunoTasks(ctx, channelId, taskIds, taskM)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("渠道 #%d 更新异步任务失败: %s", channelId, err.Error()))
		}
	}
	return nil
}

func updateSunoTasks(ctx context.Context, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, fmt.Sprintf("渠道 #%d 未完成的任务有: %d", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(channelId)
	if err != nil {
		common.SysLog(fmt.Sprintf("CacheGetChannel: %v", err))
		// Collect DB primary key IDs for bulk update (taskIds are upstream IDs, not task_id column values)
		var failedIDs []int64
		for _, upstreamID := range taskIds {
			if t, ok := taskM[upstreamID]; ok {
				if bc := t.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
					continue
				}
				failedIDs = append(failedIDs, t.ID)
			}
		}
		err = model.TaskBulkUpdateByID(failedIDs, map[string]any{
			"fail_reason": fmt.Sprintf("获取渠道信息失败，请联系管理员，渠道ID：%d", channelId),
			"status":      "FAILURE",
			"progress":    "100%",
		})
		if err != nil {
			common.SysLog(fmt.Sprintf("UpdateSunoTask error: %v", err))
		}
		return err
	}
	adaptor := GetTaskAdaptorFunc(constant.TaskPlatformSuno)
	if adaptor == nil {
		return errors.New("adaptor not found")
	}
	proxy := ch.GetSetting().Proxy
	resp, err := adaptor.FetchTask(*ch.BaseURL, ch.Key, map[string]any{
		"ids": taskIds,
	}, proxy)
	if err != nil {
		common.SysLog(fmt.Sprintf("Get Task Do req error: %v", err))
		return err
	}
	if resp.StatusCode != http.StatusOK {
		logger.LogError(ctx, fmt.Sprintf("Get Task status code: %d", resp.StatusCode))
		return fmt.Errorf("Get Task status code: %d", resp.StatusCode)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		common.SysLog(fmt.Sprintf("Get Suno Task parse body error: %v", err))
		return err
	}
	var responseItems taskdto.TaskResponse[[]taskdto.SunoDataResponse]
	err = common.Unmarshal(responseBody, &responseItems)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Get Suno Task parse body error2: %v, body: %s", err, string(responseBody)))
		return err
	}
	if !responseItems.IsSuccess() {
		common.SysLog(fmt.Sprintf("渠道 #%d 未完成的任务有: %d, 成功获取到任务数: %s", channelId, len(taskIds), string(responseBody)))
		return err
	}

	for _, responseItem := range responseItems.Data {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task := taskM[responseItem.TaskID]
		if task == nil {
			logger.LogWarn(ctx, fmt.Sprintf("Suno task response ignored: unknown task_id=%s", responseItem.TaskID))
			continue
		}
		if !taskNeedsUpdate(task, responseItem) {
			continue
		}

		prevStatus := task.Status
		task.Status = lo.If(model.TaskStatus(responseItem.Status) != "", model.TaskStatus(responseItem.Status)).Else(task.Status)
		task.FailReason = lo.If(responseItem.FailReason != "", responseItem.FailReason).Else(task.FailReason)
		task.SubmitTime = lo.If(responseItem.SubmitTime != 0, responseItem.SubmitTime).Else(task.SubmitTime)
		task.StartTime = lo.If(responseItem.StartTime != 0, responseItem.StartTime).Else(task.StartTime)
		task.FinishTime = lo.If(responseItem.FinishTime != 0, responseItem.FinishTime).Else(task.FinishTime)
		isFailure := responseItem.FailReason != "" || task.Status == model.TaskStatusFailure
		if isFailure {
			logger.LogInfo(ctx, task.TaskID+" 构建失败，"+task.FailReason)
			task.Status = model.TaskStatusFailure
			task.Progress = "100%"
		}
		if responseItem.Status == model.TaskStatusSuccess {
			task.Progress = "100%"
		}
		task.Data = responseItem.Data

		// 持久化走 CAS，防止重叠轮询/sweep/多实例/持久化失败重试导致重复退款或覆盖终态。
		won, err := task.UpdateWithStatus(prevStatus)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("UpdateSunoTask task %s error: %v", task.TaskID, err))
		} else if !won {
			logger.LogWarn(ctx, fmt.Sprintf("Task %s CAS lost or no-op update, skip billing", task.TaskID))
		} else if isFailure && prevStatus != model.TaskStatusFailure && task.Quota != 0 {
			RefundTaskQuota(ctx, task, task.FailReason)
		}
	}
	return nil
}

// taskNeedsUpdate 检查 Suno 任务是否需要更新
func taskNeedsUpdate(oldTask *model.Task, newTask taskdto.SunoDataResponse) bool {
	if oldTask.SubmitTime != newTask.SubmitTime {
		return true
	}
	if oldTask.StartTime != newTask.StartTime {
		return true
	}
	if oldTask.FinishTime != newTask.FinishTime {
		return true
	}
	if string(oldTask.Status) != newTask.Status {
		return true
	}
	if oldTask.FailReason != newTask.FailReason {
		return true
	}

	if (oldTask.Status == model.TaskStatusFailure || oldTask.Status == model.TaskStatusSuccess) && oldTask.Progress != "100%" {
		return true
	}

	oldData, _ := common.Marshal(oldTask.Data)
	newData, _ := common.Marshal(newTask.Data)

	sort.Slice(oldData, func(i, j int) bool {
		return oldData[i] < oldData[j]
	})
	sort.Slice(newData, func(i, j int) bool {
		return newData[i] < newData[j]
	})

	if string(oldData) != string(newData) {
		return true
	}
	return false
}

// UpdateVideoTasks 按渠道更新所有视频任务
func UpdateVideoTasks(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	channelIDs := make([]int, 0, len(taskChannelM))
	for channelID := range taskChannelM {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	var wg sync.WaitGroup
	for _, channelId := range channelIDs {
		taskIds := taskChannelM[channelId]
		if len(taskIds) == 0 {
			continue
		}
		taskIds = append([]string(nil), taskIds...)

		wg.Add(1)
		gopool.Go(func() {
			defer wg.Done()
			if err := updateVideoTasks(ctx, platform, channelId, taskIds, taskM); err != nil {
				logger.LogError(ctx, fmt.Sprintf("Channel #%d failed to update video async tasks: %s", channelId, err.Error()))
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func updateVideoTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, fmt.Sprintf("Channel #%d pending video tasks: %d", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	cacheGetChannel, err := model.CacheGetChannel(channelId)
	if err != nil {
		// Collect DB primary key IDs for bulk update (taskIds are upstream IDs, not task_id column values)
		var failedIDs []int64
		for _, upstreamID := range taskIds {
			if t, ok := taskM[upstreamID]; ok {
				failedIDs = append(failedIDs, t.ID)
			}
		}
		errUpdate := model.TaskBulkUpdateByID(failedIDs, map[string]any{
			"fail_reason": fmt.Sprintf("Failed to get channel info, channel ID: %d", channelId),
			"status":      "FAILURE",
			"progress":    "100%",
		})
		if errUpdate != nil {
			common.SysLog(fmt.Sprintf("UpdateVideoTask error: %v", errUpdate))
		}
		return fmt.Errorf("CacheGetChannel failed: %w", err)
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if adaptor == nil {
		return fmt.Errorf("video adaptor not found")
	}
	info := &relaycommon.RelayInfo{}
	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelBaseUrl: cacheGetChannel.GetBaseURL(),
	}
	info.ApiKey = cacheGetChannel.Key
	adaptor.Init(info)
	disablePollingSleep := cacheGetChannel.GetOtherSettings().DisableTaskPollingSleep
	// Bound DashScope and HappyWan lookups per channel, preserving the
	// configured serial pacing of other providers and legacy models.
	if cacheGetChannel.Type == constant.ChannelTypeAli || cacheGetChannel.Type == constant.ChannelTypeBGWHCM {
		var pending []string
		seen := make(map[string]bool)
		var workers sync.WaitGroup
		defer workers.Wait()
		slots := make(chan struct{}, constant.DashScopeQueryConcurrency)
		for _, id := range taskIds {
			// A worker may already be updating the task's billing snapshot.
			if seen[id] {
				continue
			}
			t := taskM[id]
			if t == nil || !t.UsesDashScopeVideo() {
				pending = append(pending, id)
				continue
			}
			seen[id] = true
			select {
			case <-ctx.Done():
				return ctx.Err()
			case slots <- struct{}{}:
			}
			workers.Add(1)
			gopool.Go(func() {
				defer workers.Done()
				defer func() { <-slots }()
				if err := updateVideoSingleTask(ctx, adaptor, cacheGetChannel, id, taskM); err != nil {
					logger.LogError(ctx, fmt.Sprintf("Failed to update video task %s: %s", id, err.Error()))
				}
			})
		}
		taskIds = pending
	}
	for i, taskId := range taskIds {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := updateVideoSingleTask(ctx, adaptor, cacheGetChannel, taskId, taskM); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Failed to update video task %s: %s", taskId, err.Error()))
		}
		if disablePollingSleep || i == len(taskIds)-1 {
			continue
		}

		// sleep 1 second between tasks for this channel only.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	return nil
}

func updateVideoSingleTask(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, taskId string, taskM map[string]*model.Task) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	baseURL := constant.ChannelBaseURLs[ch.Type]
	if ch.GetBaseURL() != "" {
		baseURL = ch.GetBaseURL()
	}
	proxy := ch.GetSetting().Proxy

	task := taskM[taskId]
	if task == nil {
		logger.LogError(ctx, fmt.Sprintf("Task %s not found in taskM", taskId))
		return fmt.Errorf("task %s not found", taskId)
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil && task.ChannelId != ch.Id {
		return fmt.Errorf("unverified media task channel")
	}
	if ch.Type == constant.ChannelTypeBGWHCM && task.Status == model.TaskStatusNotStart &&
		task.SubmitTime > 0 && time.Now().Unix()-task.SubmitTime < 30 {
		// Pre-submit intent row for an in-flight POST /api/portal/jobs: wait for
		// the 30s grace window before polling so normal submissions do not race
		// with the poller or log premature 404s, while crashed submissions still recover.
		return nil
	}
	var pollStatus string
	var pollHTTPStatus int
	var pollError string
	var pollBody []byte
	defer func() {
		historyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
		defer cancel()
		if err := model.RecordTaskPollHistory(historyCtx, task.TaskID, pollStatus, pollHTTPStatus, pollError, pollBody); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("task %s poll history write failed: %v", task.TaskID, err))
		}
	}()
	key := ch.Key
	// New Volc Native, Ali, BGWHCM, and Kling tasks retain the exact key used at
	// submission. The selector is a fallback for tasks created before that
	// snapshot existed.
	if (ch.Type == constant.ChannelTypeVolcNative || ch.Type == constant.ChannelTypeAli || ch.Type == constant.ChannelTypeBGWHCM || ch.Type == constant.ChannelTypeKling) && task.PrivateData.Key == "" {
		selectedKey, _, keyErr := ch.GetNextEnabledKey()
		if keyErr != nil {
			pollError = keyErr.Error()
			return fmt.Errorf("select key for task %s failed: %w", taskId, keyErr)
		}
		key = selectedKey
	}

	privateData := task.PrivateData
	if privateData.Key != "" {
		key = privateData.Key
	}
	dashScope := task.UsesDashScopeVideo()
	resp, err := adaptor.FetchTask(baseURL, key, map[string]any{
		"task_id":        task.GetUpstreamTaskID(),
		"action":         task.Action,
		"model":          task.Properties.OriginModelName,
		"upstream_model": task.Properties.UpstreamModelName,
		"task_data":      []byte(task.Data),
		"dashscope":      dashScope,
	}, proxy)
	if err != nil {
		pollError = err.Error()
		return fmt.Errorf("fetchTask failed for task %s: %w", taskId, err)
	}
	defer resp.Body.Close()
	pollHTTPStatus = resp.StatusCode
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		pollError = err.Error()
		return fmt.Errorf("readAll failed for task %s: %w", taskId, err)
	}
	pollBody = responseBody
	if task.Platform == constant.TaskPlatformDashScope || (ch.Type == constant.ChannelTypeAli && dashScope) {
		// Keep private prompts and signed output URLs out of poll history.
		pollBody = nil
		if resp.StatusCode == http.StatusOK {
			pollBody, _ = common.Marshal(map[string]string{"task_status": gjson.GetBytes(responseBody, "output.task_status").String()})
		}
	} else if ch.Type == constant.ChannelTypeBGWHCM {
		pollBody = nil
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if sanitizer, ok := adaptor.(taskDataSanitizer); ok {
				pollBody = sanitizeBGWHCMPollHistoryBody(sanitizer.SanitizeTaskData(task.TaskID, responseBody))
			}
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		pollError = fmt.Sprintf("upstream HTTP %d", resp.StatusCode)
		if task.Platform == constant.TaskPlatformDashScope || ch.Type == constant.ChannelTypeBGWHCM || (ch.Type == constant.ChannelTypeAli && dashScope) {
			return fmt.Errorf("fetchTask upstream HTTP %d for task %s", resp.StatusCode, taskId)
		}
		var upstreamError dto.GeneralErrorResponse
		if common.Unmarshal(responseBody, &upstreamError) == nil {
			if message := upstreamError.ToMessage(); message != "" {
				pollError += ": " + message
			}
		}
	}

	if !dashScope {
		logger.LogDebug(ctx, "updateVideoSingleTask response: %s", responseBody)
	}

	snap := task.Snapshot()

	taskResult := &relaycommon.TaskInfo{}
	// try parse as New API response format
	var responseItems taskdto.TaskResponse[model.Task]
	if err = common.Unmarshal(responseBody, &responseItems); err == nil && responseItems.IsSuccess() {
		logger.LogDebug(ctx, "updateVideoSingleTask parsed as new api response format: %+v", responseItems)
		t := responseItems.Data
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		taskResult.Progress = t.Progress
		taskResult.Reason = t.FailReason
		task.Data = t.Data
	} else {
		if parser, ok := adaptor.(taskResultWithIDParser); ok {
			taskResult, err = parser.ParseTaskResultForTask(task.GetUpstreamTaskID(), responseBody)
		} else {
			taskResult, err = adaptor.ParseTaskResult(responseBody)
		}
		if err != nil {
			if pollError != "" {
				pollError += "; " + err.Error()
			} else {
				pollError = err.Error()
			}
			return fmt.Errorf("parseTaskResult failed for task %s: %w", taskId, err)
		}
	}
	if taskResult == nil {
		pollError = "upstream response parser returned no task result"
		return fmt.Errorf("parseTaskResult failed for task %s: %s", taskId, pollError)
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
		if taskResult.TaskID == "" || taskResult.TaskID != task.GetUpstreamTaskID() || taskResult.Status == "" {
			return fmt.Errorf("unverified media task response for %s", task.TaskID)
		}
	}
	if ch.Type == constant.ChannelTypeBGWHCM && taskResult.TaskID != "" && taskResult.TaskID != task.GetUpstreamTaskID() {
		pollError = fmt.Sprintf("mismatched upstream task id: got %s", taskResult.TaskID)
		return fmt.Errorf("parseTaskResult failed for task %s: %s", taskId, pollError)
	}
	pollStatus = taskResult.Status
	if taskResult.Reason != "" {
		if pollError != "" {
			pollError += "; " + taskResult.Reason
		} else {
			pollError = taskResult.Reason
		}
	}

	if sanitizer, ok := adaptor.(taskDataSanitizer); ok {
		task.Data = sanitizer.SanitizeTaskData(task.TaskID, responseBody)
	} else {
		task.Data = redactVideoResponseBody(responseBody, task.TaskID, taskResult.VideoUsage)
	}

	if !dashScope {
		logger.LogDebug(ctx, "updateVideoSingleTask taskResult: %+v", taskResult)
	}

	now := time.Now().Unix()
	if taskResult.Status == "" {
		//taskResult = relaycommon.FailTaskInfo("upstream returned empty status")
		errorResult := &dto.GeneralErrorResponse{}
		if err = common.Unmarshal(responseBody, &errorResult); err == nil {
			openaiError := errorResult.TryToOpenAIError()
			if openaiError != nil {
				// 返回规范的 OpenAI 错误格式，提取错误信息，判断错误是否为任务失败
				if openaiError.Code == "429" {
					// 429 错误通常表示请求过多或速率限制，暂时不认为是任务失败，保持原状态等待下一轮轮询
					pollError = "upstream rate limited (429): " + openaiError.Message
					return nil
				}

				// 其他错误认为是任务失败，记录错误信息并更新任务状态
				taskResult = relaycommon.FailTaskInfo("upstream returned error")
				pollError = openaiError.Message
			} else {
				// unknown error format, log original response
				logger.LogError(ctx, fmt.Sprintf("Task %s returned empty status with unrecognized error format, response: %s", taskId, string(responseBody)))
				taskResult = relaycommon.FailTaskInfo("upstream returned unrecognized message")
				pollError = "upstream returned unrecognized message"
			}
		}
	}
	pollStatus = taskResult.Status

	shouldRefund := false
	shouldSettle := false
	quota := task.Quota

	task.Status = model.TaskStatus(taskResult.Status)
	switch taskResult.Status {
	case model.TaskStatusSubmitted:
		task.Progress = taskcommon.ProgressSubmitted
	case model.TaskStatusQueued:
		task.Progress = taskcommon.ProgressQueued
	case model.TaskStatusInProgress:
		if ch.Type != constant.ChannelTypeBGWHCM || task.Progress == "" || task.Progress == "0%" || task.Progress == taskcommon.ProgressSubmitted || task.Progress == taskcommon.ProgressQueued {
			task.Progress = taskcommon.ProgressInProgress
		}
		if task.StartTime == 0 {
			task.StartTime = now
		}
	case model.TaskStatusSuccess:
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		if strings.HasPrefix(taskResult.Url, "data:") {
			// data: URI (e.g. Vertex base64 encoded video) — keep in Data, not in ResultURL
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		} else if taskResult.Url != "" {
			// Direct upstream URL (e.g. Kling, Ali, Doubao, etc.)
			task.PrivateData.ResultURL = taskResult.Url
		} else {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
		// Publish measured metadata together with success, before the first
		// client fetch. Reuse this same probe for per-second billing.
		if task.Platform != constant.TaskPlatformDashScope && ch.Type == constant.ChannelTypeBGWHCM && task.IsHappyWanVideo() && taskResult.VideoUsage != nil &&
			(!strings.HasPrefix(task.GetUpstreamTaskID(), model.BGWHCMDashScopePrefix) || !taskResult.VideoUsage.HasOutputDuration) {
			probe, err := probeDeliveredTaskVideo(ctx, ch, task, taskResult)
			taskResult.VideoUsage.OutputProbe, taskResult.VideoUsage.OutputProbeErr = &probe, err
			if err == nil {
				task.PrivateData.OutputFPS = probe.FPS
				task.PrivateData.OutputRatio = probe.AspectRatio()
			}
		}
		shouldSettle = true
	case model.TaskStatusFailure:
		if !dashScope {
			logger.LogJson(ctx, fmt.Sprintf("Task %s failed", taskId), task)
		}
		task.Status = model.TaskStatusFailure
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		task.FailReason = taskResult.Reason
		logger.LogInfo(ctx, fmt.Sprintf("Task %s failed: %s", task.TaskID, task.FailReason))
		taskResult.Progress = taskcommon.ProgressComplete
		if quota != 0 {
			shouldRefund = true
		}
	default:
		pollError = fmt.Sprintf("unknown task status %s", taskResult.Status)
		return fmt.Errorf("unknown task status %s for task %s", taskResult.Status, task.TaskID)
	}
	if taskResult.Progress != "" {
		task.Progress = taskResult.Progress
	}

	isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	terminalStatePersisted := isDone
	if isDone && snap.Status != task.Status {
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("UpdateWithStatus failed for task %s: %s", task.TaskID, err.Error()))
			terminalStatePersisted = false
			shouldRefund = false
			shouldSettle = false
		} else if !won {
			logger.LogWarn(ctx, fmt.Sprintf("Task %s CAS lost or no-op update, skip billing", task.TaskID))
			shouldRefund = false
			shouldSettle = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		if _, err := task.UpdateWithStatus(snap.Status); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Failed to update task %s: %s", task.TaskID, err.Error()))
		}
	} else {
		// No changes, skip update
		logger.LogDebug(ctx, "No update needed for task %s", task.TaskID)
	}

	if shouldSettle {
		settleTaskBillingOnCompleteWithChannel(ctx, ch, adaptor, task, taskResult)
	}
	if shouldRefund {
		refunded := RefundTaskQuota(ctx, task, task.FailReason)
		if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
			bc.MediaBilling.Status = "review"
			if refunded {
				bc.MediaBilling.Status = "refunded"
			}
			persistTaskPrivateData(ctx, task)
		}
	}
	if terminalStatePersisted {
		storageService.ScheduleTaskCleanup(task.TaskID, common.GetTimestamp())
	}

	return nil
}

func sanitizeBGWHCMPollHistoryBody(sanitized []byte) []byte {
	var data map[string]any
	if err := common.Unmarshal(sanitized, &data); err != nil {
		return nil
	}
	for _, key := range []string{"video_url", "last_frame_url"} {
		if rawURL, ok := data[key].(string); ok && rawURL != "" {
			data[key] = relaycommon.SanitizeURLForLog(rawURL)
		}
	}
	out, err := common.Marshal(data)
	if err != nil {
		return nil
	}
	return out
}

func redactVideoResponseBody(body []byte, publicID string, usage *relaycommon.TaskVideoUsage) []byte {
	var m map[string]any
	if err := common.Unmarshal(body, &m); err != nil {
		return body
	}
	if usage != nil && usage.Draft != nil {
		// The raw vendor handle is kept in private_data only. Native and
		// compatible clients use the same public task ID for conversion.
		if output, ok := m["output"].(map[string]any); ok && output["id"] == usage.Draft.ID {
			output["id"] = publicID
		}
		entries, ok := m["data"].([]any)
		if !ok {
			entries = []any{m["data"]}
		}
		for _, item := range entries {
			entry, _ := item.(map[string]any)
			outputs, _ := entry["outputs"].([]any)
			for _, output := range outputs {
				if video, ok := output.(map[string]any); ok && video["id"] == usage.Draft.ID {
					video["id"] = publicID
				}
			}
		}
	}
	resp, _ := m["response"].(map[string]any)
	if resp != nil {
		delete(resp, "bytesBase64Encoded")
		if v, ok := resp["video"].(string); ok {
			resp["video"] = truncateBase64(v)
		}
		if vs, ok := resp["videos"].([]any); ok {
			for i := range vs {
				if vm, ok := vs[i].(map[string]any); ok {
					delete(vm, "bytesBase64Encoded")
				}
			}
		}
	}
	b, err := common.Marshal(m)
	if err != nil {
		return body
	}
	return b
}

func truncateBase64(s string) string {
	const maxKeep = 256
	if len(s) <= maxKeep {
		return s
	}
	return s[:maxKeep] + "..."
}

// settleTaskBillingOnComplete 任务完成时的统一计费调整。
// 优先级：
//  0. video_per_second 模式任务 → 按实际输出+输入视频秒数与分辨率差额结算
//  1. 按次计费的任务 → 跳过差额结算
//  2. adaptor.AdjustBillingOnComplete 返回正数 → 使用 adaptor 计算的额度
//  3. taskResult.TotalTokens > 0 → 按 token 重算
//  4. 都不满足 → 保持预扣额度不变
func settleTaskBillingOnComplete(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) {
	settleTaskBillingOnCompleteWithChannel(ctx, nil, adaptor, task, taskResult)
}

func settleTaskBillingOnCompleteWithChannel(ctx context.Context, ch *model.Channel, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) {
	if !verifyTaskSaleSnapshot(ctx, task) {
		return
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
		settleMediaTask(ctx, ch, task, taskResult)
		return
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.VideoBilling != nil {
		settleVideoPerSecondTask(ctx, ch, task, taskResult)
		return
	}
	// 0. 按次计费的任务不做差额结算
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		logger.LogInfo(ctx, fmt.Sprintf("任务 %s 按次计费，跳过差额结算", task.TaskID))
		return
	}
	// 1. 优先让 adaptor 决定最终额度
	if actualQuota := adaptor.AdjustBillingOnComplete(task, taskResult); actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, "adaptor计费调整")
		return
	}
	// 2. 回退到 token 重算
	if taskResult.TotalTokens > 0 {
		RecalculateTaskQuotaByTokens(ctx, task, taskResult.TotalTokens)
		return
	}
	// 3. 无调整，保持预扣额度
}

func settleVideoPerSecondTask(ctx context.Context, ch *model.Channel, task *model.Task, taskResult *relaycommon.TaskInfo) {
	if task == nil || task.PrivateData.BillingContext == nil || task.PrivateData.BillingContext.VideoBilling == nil {
		return
	}
	bc := task.PrivateData.BillingContext
	vb := bc.VideoBilling
	if vb.SettlementStatus == "settled" {
		return
	}

	var vu *relaycommon.TaskVideoUsage
	if taskResult != nil {
		vu = taskResult.VideoUsage
	}

	var (
		actualOutputSeconds float64
		outputSource        string
		actualResolution    string
	)

	isBGWHCM := ch != nil && ch.Type == constant.ChannelTypeBGWHCM
	if isBGWHCM && task.Platform != constant.TaskPlatformDashScope && !strings.HasPrefix(task.GetUpstreamTaskID(), model.BGWHCMDashScopePrefix) {
		// Third-party BGWHCM: verify actual delivered video artifact first, then fall back to tasks[0].seconds (never gen_seconds).
		if probeInfo, probeErr := probeDeliveredTaskVideo(ctx, ch, task, taskResult); probeErr == nil {
			actualOutputSeconds = probeInfo.DurationSeconds
			outputSource = "probed_output_media"
			if res, ok := billing_setting.ResolutionFromDimensions(probeInfo.Width, probeInfo.Height); ok {
				actualResolution = res
			}
		} else if vu != nil && vu.HasOutputDuration && vu.OutputVideoSeconds > 0 {
			actualOutputSeconds = vu.OutputVideoSeconds
			outputSource = "upstream_usage"
		} else {
			failVideoPerSecondSettlement(ctx, task, vb, fmt.Sprintf("missing trusted BGWHCM output video duration: probe failed (%v) and upstream tasks[0].seconds unavailable", probeErr))
			return
		}
		if actualResolution == "" && vu != nil && vu.Resolution != "" {
			actualResolution = vu.Resolution
		}
	} else {
		// Bailian / Ali & standard providers: prefer upstream usage, then fall back to delivered video probe.
		if vu != nil && vu.HasOutputDuration && vu.OutputVideoSeconds > 0 {
			actualOutputSeconds = vu.OutputVideoSeconds
			outputSource = "upstream_usage"
			actualResolution = vu.Resolution
		} else if probeInfo, probeErr := probeDeliveredTaskVideo(ctx, ch, task, taskResult); probeErr == nil {
			actualOutputSeconds = probeInfo.DurationSeconds
			outputSource = "probed_output_media"
			if res, ok := billing_setting.ResolutionFromDimensions(probeInfo.Width, probeInfo.Height); ok {
				actualResolution = res
			}
		} else {
			failVideoPerSecondSettlement(ctx, task, vb, fmt.Sprintf("missing trusted output video duration: upstream usage unavailable and output video probe failed (%v)", probeErr))
			return
		}
	}

	if actualResolution == "" {
		actualResolution = vb.SentResolution
	}
	normResolution, resOK := billing_setting.NormalizeVideoResolution(actualResolution)
	if !resOK {
		failVideoPerSecondSettlement(ctx, task, vb, fmt.Sprintf("invalid actual output video resolution %q", actualResolution))
		return
	}
	if actualOutputSeconds <= 0 || actualOutputSeconds > float64(relaycommon.MaxTaskDurationSeconds) {
		failVideoPerSecondSettlement(ctx, task, vb, fmt.Sprintf("actual output video duration %.3fs out of valid bounds", actualOutputSeconds))
		return
	}

	// BGWHCM bills HappyWan clips at whole seconds when the container
	// includes one trailing 24 fps frame (42 ms at millisecond precision).
	if isBGWHCM && outputSource == "probed_output_media" && task.IsHappyWanVideo() {
		whole := math.Floor(actualOutputSeconds)
		if whole > 0 && actualOutputSeconds <= whole+0.042 {
			actualOutputSeconds = whole
		}
	}

	snapshot := vb.Snapshot(taskModelName(task))
	// SR=2160 identifies both SDR and HDR. Use the delivered range when
	// available, otherwise retain the range reserved at submission.
	if normResolution == "4K" || normResolution == "4K HDR" {
		delivered := gjson.GetBytes(task.Data, "usage.dynamic_range").String()
		if delivered == "" {
			delivered = gjson.GetBytes(task.Data, "dynamic_range").String()
		}
		if delivered == "sdr" {
			normResolution = "4K"
		} else if vb.SentResolution == "4K HDR" {
			normResolution = "4K HDR"
		}
	}
	rate, rateOK := snapshot.RateForResolution(normResolution)
	if !rateOK {
		failVideoPerSecondSettlement(ctx, task, vb, fmt.Sprintf("frozen video_per_second pricing has no rate for actual resolution %s", normResolution))
		return
	}

	var (
		actualInputSeconds float64
		inputSource        string
	)
	if !vb.HasInputVideo {
		actualInputSeconds = 0
		inputSource = "none"
	} else if vu != nil && vu.HasInputDuration && vu.InputVideoSeconds > 0 {
		actualInputSeconds = vu.InputVideoSeconds
		inputSource = "upstream_usage"
	} else if vb.InputDurationSource == "probed_input_media" && vb.ProbedInputVideoSeconds > 0 {
		// Supplier did not return positive input video usage (e.g. supplier does not charge input video),
		// so settle using the verified probed duration captured at submit time.
		actualInputSeconds = vb.ProbedInputVideoSeconds
		inputSource = "probed_input_media"
	} else if rate.InputVideoPricePerSecond == 0 {
		actualInputSeconds = 0
		inputSource = "input_price_zero"
	} else {
		failVideoPerSecondSettlement(ctx, task, vb, "input reference video has positive price but no trusted input video duration is available at completion")
		return
	}
	if actualInputSeconds < 0 || actualInputSeconds > float64(relaycommon.MaxTaskDurationSeconds) {
		failVideoPerSecondSettlement(ctx, task, vb, fmt.Sprintf("actual input video duration %.3fs out of valid bounds", actualInputSeconds))
		return
	}

	actualQuota, clamp, err := billing_setting.CalculateVideoPerSecondQuota(
		actualOutputSeconds,
		actualInputSeconds,
		vb.HasInputVideo,
		rate,
		bc.GroupRatio,
	)
	if err != nil {
		failVideoPerSecondSettlement(ctx, task, vb, "calculate actual video_per_second quota failed: "+err.Error())
		return
	}

	vb.ActualResolution = normResolution
	vb.ActualOutputSeconds = actualOutputSeconds
	vb.ActualInputVideoSeconds = actualInputSeconds
	vb.OutputDurationSource = outputSource
	vb.ActualInputSource = inputSource
	vb.ActualQuota = actualQuota

	reason := fmt.Sprintf("video_per_second结算：resolution=%s, output=%.3fs×%s%g/s (%s)",
		normResolution, actualOutputSeconds, rate.Symbol(), rate.OutputPricePerSecond, outputSource)
	if vb.HasInputVideo {
		reason = fmt.Sprintf("%s, input=%.3fs×%s%g/s (%s)",
			reason, actualInputSeconds, rate.Symbol(), rate.InputVideoPricePerSecond, inputSource)
	}

	if err := recalculateTaskQuota(ctx, task, actualQuota, reason, clamp); err != nil {
		failVideoPerSecondSettlement(ctx, task, vb, "delta settlement failed: "+err.Error())
		return
	}

	vb.SettlementStatus = "settled"
	vb.SettlementError = ""
	vb.SettledAt = common.GetTimestamp()
	persistTaskPrivateData(ctx, task)
}

func probeDeliveredTaskVideo(ctx context.Context, ch *model.Channel, task *model.Task, taskResult *relaycommon.TaskInfo) (common.VideoProbeInfo, error) {
	proxy := ""
	if ch != nil {
		proxy = strings.TrimSpace(ch.GetSetting().Proxy)
	}

	type probeCandidate struct {
		url        string
		authHeader string
	}
	var candidates []probeCandidate
	addCandidate := func(u, auth string) {
		u = strings.TrimSpace(u)
		if u == "" || (!strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://")) {
			return
		}
		for _, existing := range candidates {
			if existing.url == u {
				return
			}
		}
		candidates = append(candidates, probeCandidate{url: u, authHeader: auth})
	}

	var downloadPath string
	if taskResult != nil && taskResult.VideoUsage != nil {
		if vu := taskResult.VideoUsage; vu.OutputProbe != nil {
			return *vu.OutputProbe, vu.OutputProbeErr
		}
		addCandidate(taskResult.VideoUsage.RawOutputURL, "")
		downloadPath = strings.TrimSpace(taskResult.VideoUsage.DownloadPath)
	}
	if taskResult != nil {
		addCandidate(taskResult.Url, "")
	}
	if downloadPath == "" && len(task.Data) > 0 {
		var sanitized struct {
			VideoURL     string `json:"video_url"`
			DownloadPath string `json:"download_path"`
		}
		if common.Unmarshal(task.Data, &sanitized) == nil {
			addCandidate(sanitized.VideoURL, "")
			downloadPath = strings.TrimSpace(sanitized.DownloadPath)
		}
	}
	if downloadPath != "" && strings.HasPrefix(downloadPath, "/") {
		baseURL := ""
		if ch != nil {
			baseURL = strings.TrimRight(strings.TrimSpace(ch.GetBaseURL()), "/")
		}
		if baseURL == "" && ch != nil && ch.Type == constant.ChannelTypeBGWHCM {
			baseURL = constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM]
		}
		if baseURL != "" {
			key := strings.TrimSpace(task.PrivateData.Key)
			if key == "" && ch != nil {
				key = strings.TrimSpace(ch.Key)
			}
			auth := ""
			if key != "" {
				auth = "Bearer " + key
			}
			addCandidate(baseURL+downloadPath, auth)
		}
	}

	if len(candidates) == 0 {
		return common.VideoProbeInfo{}, errors.New("no deliverable output video URL available to probe")
	}
	var lastErr error
	for _, cand := range candidates {
		info, err := ProbeVideoURL(ctx, cand.url, VideoProbeOptions{
			Proxy:      proxy,
			AuthHeader: cand.authHeader,
		})
		if err == nil {
			return info, nil
		}
		lastErr = err
	}
	return common.VideoProbeInfo{}, lastErr
}

func failVideoPerSecondSettlement(ctx context.Context, task *model.Task, vb *model.VideoPerSecondBillingContext, errMsg string) {
	vb.SettlementStatus = "failed"
	vb.SettlementError = errMsg
	logger.LogError(ctx, fmt.Sprintf("video_per_second settlement failed for task %s (pre-consume quota %d retained): %s", task.TaskID, task.Quota, errMsg))
	persistTaskPrivateData(ctx, task)
}

func persistTaskPrivateData(ctx context.Context, task *model.Task) {
	if task == nil || task.ID == 0 || model.DB == nil {
		return
	}
	if err := model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("private_data", task.PrivateData).Error; err != nil {
		logger.LogError(ctx, fmt.Sprintf("persist video_per_second billing state failed for task %s: %s", task.TaskID, err.Error()))
	}
}
