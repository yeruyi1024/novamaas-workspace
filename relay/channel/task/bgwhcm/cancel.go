package bgwhcm

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/tidwall/gjson"
)

// PendingJobID resolves a DashScope child to its portal job. The portal's
// external id (ds-...) is distinct from its job_id and the child's task_id.
// Never construct a cancellation URL by truncating a child ID.
func PendingJobID(ctx context.Context, client *http.Client, base, key, taskID string) (string, int) {
	cursor := ""
	seen := make(map[string]bool)
	for !seen[cursor] {
		seen[cursor] = true
		path := base + "/api/portal/jobs?status=active&limit=100"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			return "", http.StatusServiceUnavailable
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return "", http.StatusBadGateway
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			return "", http.StatusTooManyRequests
		}
		if err != nil || resp.StatusCode != http.StatusOK || len(raw) > MaxResponseBodyBytes || !gjson.ValidBytes(raw) {
			return "", http.StatusBadGateway
		}
		data := gjson.ParseBytes(raw)
		jobs := data.Get("data")
		if !jobs.IsArray() {
			return "", http.StatusBadGateway
		}
		for _, job := range jobs.Array() {
			if !matchesSingleJob(job, taskID) {
				continue
			}
			// The portal can already be running while DashScope still reports PENDING.
			switch normalizeStatusLabel(job.Get("status").String()) {
			case "queued":
				if job.Get("counts.running").Int() > 0 {
					return "", http.StatusBadRequest
				}
				return job.Get("id").String(), http.StatusOK
			case "running", "succeeded":
				return "", http.StatusBadRequest
			default:
				return "", http.StatusNotFound
			}
		}
		cursor = data.Get("next").String()
		if cursor == "" {
			return "", http.StatusNotFound
		}
	}
	return "", http.StatusBadGateway
}

func matchesSingleJob(job gjson.Result, taskID string) bool {
	if !ali.ValidTaskID(job.Get("id").String()) {
		return false
	}
	tasks, copies := job.Get("tasks"), job.Get("copies")
	if (tasks.Exists() && !tasks.IsArray()) || (copies.Exists() && copies.Int() != 1) {
		return false
	}
	items := tasks.Array()
	if len(items) > 1 || (len(items) == 0 && copies.Int() != 1) {
		return false
	}

	// Require all available identifiers to agree. A compact listing may
	// contain only the internal job_id and the single-copy count.
	ids := []string{job.Get("task_id").String()}
	if internal := job.Get("job_id").String(); internal != "" {
		ids = append(ids, internal+"-0001")
	}
	if len(items) == 1 {
		item := items[0]
		if state := item.Get("status").String(); state != "" && normalizeStatusLabel(state) != "queued" {
			return false
		}
		ids = append(ids, item.Get("task_id").String(), item.Get("id").String())
	}
	matched := false
	for _, id := range ids {
		if id == "" {
			continue
		}
		if id != taskID {
			return false
		}
		matched = true
	}
	return matched
}
