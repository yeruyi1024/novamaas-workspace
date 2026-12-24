package ali

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/samber/hot"
	"github.com/tidwall/sjson"
	"golang.org/x/sync/singleflight"
)

var errUnknownTask = errors.New("upstream video task not yet visible")

var taskIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func ValidTaskID(id string) bool { return taskIDPattern.MatchString(id) }

type taskReply struct {
	status int
	body   []byte
}

var dashScopeReplies = hot.NewHotCache[string, taskReply](hot.LRU, 1024).WithTTL(3 * time.Second).Build()
var dashScopeQueries singleflight.Group

func queryCacheKey(uri, key, proxy string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(uri+"\x00"+key+"\x00"+proxy)))
}

// Drop the pending snapshot so the next poll can confirm cancellation and refund.
func InvalidateDashScopeTask(base, key, id, proxy string) {
	uri := strings.TrimRight(base, "/") + constant.DashScopeTasksPath + id
	dashScopeReplies.Delete(queryCacheKey(uri, key, proxy))
}

// FetchDashScopeTask coalesces dashboard, API and worker lookups. Each caller
// gets an independent body. Never cache HTTP errors or unidentified results.
func FetchDashScopeTask(base, key, id, proxy string, realtime bool) (*http.Response, error) {
	if !ValidTaskID(id) {
		return nil, fmt.Errorf("invalid DashScope task ID")
	}
	uri := strings.TrimRight(base, "/") + constant.DashScopeTasksPath + id
	cacheKey := queryCacheKey(uri, key, proxy)
	value, err, _ := dashScopeQueries.Do(cacheKey, func() (any, error) {
		if hit, ok, _ := dashScopeReplies.Get(cacheKey); ok {
			return hit, nil
		}
		client, err := service.GetHttpClientWithProxy(proxy)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept", "application/json")
		budget := budgetFor(base, key)
		if err := budget.acquire(ctx, realtime); err != nil {
			return nil, err
		}
		defer budget.release()
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			budget.pause(resp.Header.Get("Retry-After"))
		}
		const limit = 4 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(body) > limit {
			return nil, fmt.Errorf("cannot read DashScope status response")
		}
		reply := taskReply{resp.StatusCode, body}
		if resp.StatusCode == http.StatusOK {
			var data AliVideoResponse
			if common.Unmarshal(body, &data) != nil || data.Output.TaskID != id || data.Output.TaskStatus == "" {
				return nil, fmt.Errorf("invalid or mismatched DashScope task response")
			}
			// UNKNOWN can be transient before the job becomes visible.
			// Treat it as a lookup failure, never a generation failure.
			switch data.Output.TaskStatus {
			case "UNKNOWN":
				return nil, errUnknownTask
			case "PENDING", "RUNNING", "FAILED", "CANCELED":
			case "SUCCEEDED":
				if strings.TrimSpace(data.Output.VideoURL) == "" {
					return nil, fmt.Errorf("missing DashScope video URL")
				}
				reply.body = fillMissingVideoMetadata(body, &data, proxy)
			default:
				return nil, fmt.Errorf("unrecognized DashScope task status")
			}
			if len(reply.body) <= 32<<10 {
				switch data.Output.TaskStatus {
				case "PENDING":
					dashScopeReplies.SetWithTTL(cacheKey, reply, 15*time.Second)
				case "RUNNING":
					dashScopeReplies.Set(cacheKey, reply)
				default:
					// Keep a client-observed final result until the worker can settle it.
					dashScopeReplies.SetWithTTL(cacheKey, reply, time.Minute)
				}
			}
		}
		return reply, nil
	})
	if err != nil {
		return nil, err
	}
	r := value.(taskReply)
	return &http.Response{StatusCode: r.status, Body: io.NopCloser(bytes.NewReader(r.body)), ContentLength: int64(len(r.body))}, nil
}

// Fill missing media facts once per shared response without changing billable
// duration. If the file cannot be probed, keep the successful upstream reply.
func fillMissingVideoMetadata(body []byte, data *AliVideoResponse, proxy string) []byte {
	usage := PublicVideoUsage(data)
	if usage == nil || (usage.FPS != nil && usage.Ratio != nil) {
		return body
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	v, err := service.ProbeVideoURL(ctx, data.Output.VideoURL, service.VideoProbeOptions{Proxy: proxy})
	if err != nil {
		return body
	}
	if usage.FPS == nil && v.FPS > 0 && v.FPS <= 240 {
		if updated, err := sjson.SetBytes(body, "usage.fps", v.FPS); err == nil {
			body = updated
		}
	}
	if ratio := v.AspectRatio(); usage.Ratio == nil && ratio != "" {
		if updated, err := sjson.SetBytes(body, "usage.ratio", ratio); err == nil {
			body = updated
		}
	}
	return body
}
