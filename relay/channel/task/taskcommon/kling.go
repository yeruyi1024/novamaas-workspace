package taskcommon

import (
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// ResolveKlingDraft binds conversion to the owner's settled 480p task and
// its provider account. Never accept a client-provided vendor ID or duration.
func ResolveKlingDraft(c *gin.Context, info *relaycommon.RelayInfo, upstream, id string) (string, float64, error) {
	invalid := errors.New("draft unavailable, expired or not settled")
	task, exists, err := model.GetByTaskId(info.UserId, id)
	if err != nil || !exists || task.Status != model.TaskStatusSuccess || task.ChannelId != info.ChannelId ||
		task.Properties.UpstreamModelName != upstream || task.Properties.OriginModelName != info.OriginModelName {
		return "", 0, invalid
	}
	draft, bc := task.PrivateData.Draft, task.PrivateData.BillingContext
	if draft == nil || draft.ID == "" || draft.ExpiresAt <= time.Now().UnixMilli() || bc == nil || bc.MediaBilling == nil || bc.MediaBilling.Status != "settled" {
		return "", 0, invalid
	}
	u := bc.MediaBilling.Actual
	if u == nil || u.Resolution != "480P" || !(u.OutputSeconds >= 3 && u.OutputSeconds <= constant.Kling45MaxSeconds) {
		return "", 0, invalid
	}
	key := task.PrivateData.Key
	if key == "" {
		return "", 0, invalid
	}
	if key != info.ApiKey {
		if !info.ChannelIsMultiKey {
			return "", 0, invalid
		}
		ch, err := model.GetChannelById(info.ChannelId, true)
		if err != nil || ch == nil {
			return "", 0, invalid
		}
		index := slices.Index(ch.GetKeys(), key)
		if status, set := ch.ChannelInfo.MultiKeyStatusList[index]; index < 0 || set && status != common.ChannelStatusEnabled {
			return "", 0, invalid
		}
		info.ApiKey, info.ChannelMultiKeyIndex = key, index
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	}
	return draft.ID, u.OutputSeconds, nil
}
