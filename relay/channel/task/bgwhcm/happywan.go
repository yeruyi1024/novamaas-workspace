package bgwhcm

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
)

// Persist the dialect with the private task ID. Old portal jobs keep
// their original IDs and remain queryable after the switch.
const dashScopeTaskPrefix = model.BGWHCMDashScopePrefix

func handleHappyWanSubmit(resp *http.Response, reqErr error, publicID string) (string, []byte, model.TaskStatus, bool, *taskdto.TaskError) {
	// This endpoint cannot reconcile by client ID. Never retry a possibly
	// accepted POST, and never return a public task ID that cannot be polled.
	fail := func(status int, code, msg string) (string, []byte, model.TaskStatus, bool, *taskdto.TaskError) {
		return "", nil, "", false, &taskdto.TaskError{StatusCode: status, Code: code, Message: msg, SkipRetry: true, Error: fmt.Errorf("BGWHCM HappyWan submission: %s", code)}
	}
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if reqErr == nil && resp != nil && resp.Body != nil {
		switch resp.StatusCode {
		case http.StatusOK, http.StatusCreated, http.StatusAccepted:
			var result ali.AliVideoResponse
			raw, e := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
			if e == nil && len(raw) <= MaxResponseBodyBytes && common.Unmarshal(raw, &result) == nil && ali.ValidTaskID(result.Output.TaskID) {
				data, _ := common.Marshal(SanitizedTaskData{ID: publicID, Status: "queued"})
				return dashScopeTaskPrefix + result.Output.TaskID, data, model.TaskStatusQueued, false, nil
			}
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return fail(http.StatusBadRequest, "invalid_request", "upstream rejected HappyWan video parameters")
		case http.StatusTooManyRequests:
			return fail(http.StatusTooManyRequests, "upstream_rate_limited", "upstream rate limit exceeded")
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
			return fail(http.StatusServiceUnavailable, "upstream_unavailable", "upstream provider temporarily unavailable")
		}
	}
	return fail(http.StatusBadGateway, "submit_status_unknown", "HappyWan submission status unknown; do not resubmit automatically")
}

func fetchHappyWanVideo(base, key, id, proxy string, realtime bool) (*http.Response, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM]
	}
	resp, err := ali.FetchDashScopeTask(base, key, id, proxy, realtime)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
	resp.Body.Close()
	var reply ali.AliVideoResponse
	if err != nil || len(raw) > MaxResponseBodyBytes || common.Unmarshal(raw, &reply) != nil || reply.Output.TaskID != id {
		return nil, fmt.Errorf("invalid or mismatched BGWHCM video response")
	}
	out := reply.Output
	if out.Code == "" {
		out.Code = reply.Code
	}
	if out.Message == "" {
		out.Message = reply.Message
	}
	item := JobTask{Status: out.TaskStatus, VideoURL: out.VideoURL, LastFrameURL: out.LastFrameURL, ErrorCode: out.Code, Message: out.Message}
	job := JobResponse{ID: dashScopeTaskPrefix + id, Status: out.TaskStatus, OutputFormat: out.OutputFormat}
	if u := ali.PublicVideoUsage(&reply); u != nil {
		job.DynamicRange = u.DynamicRange
		if u.SR != nil {
			job.Resolution = fmt.Sprintf("%dP", *u.SR)
		}
		if u.Ratio != nil {
			job.Ratio = *u.Ratio
		}
		if u.FPS != nil {
			job.FPS = *u.FPS
		}
		if u.OutputVideoDuration != nil {
			item.Seconds = *u.OutputVideoDuration
		}
		item.InputSeconds = u.InputVideoDuration
	}
	job.Tasks = []JobTask{item}
	data, err := common.Marshal(job)
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return resp, nil
}
