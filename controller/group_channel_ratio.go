package controller

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func salePriceError(c *gin.Context, status int, code string) {
	c.JSON(status, gin.H{"success": false, "code": code, "message": i18n.T(c, "channel_price."+code)})
}

func salePriceStoreError(c *gin.Context, err error) {
	logger.LogError(c, "group channel pricing: "+err.Error())
	salePriceError(c, 500, "pricing_store_error")
}

func validPriceGroup(c *gin.Context, group string) bool {
	if group == "" || group != model.NormalizeChannelGroupFilter(group) || strings.EqualFold(group, "auto") || strings.ContainsAny(group, ",\x00") {
		salePriceError(c, 400, "invalid_group")
		return false
	}
	if !ratio_setting.ContainsGroupRatio(group) {
		salePriceError(c, 404, "group_not_found")
		return false
	}
	return true
}

func channelPriceWriteEnabled() bool {
	return common.GetEnvOrDefaultBool("GROUP_CHANNEL_RATIO_WRITE_ENABLED", true)
}

func GetChannelGroupRatios(c *gin.Context) {
	group := c.Query("group")
	if !validPriceGroup(c, group) {
		return
	}
	page := common.GetPageQuery(c)
	if page.PageSize <= 0 || page.Page < 1 || page.Page > math.MaxInt/page.PageSize {
		salePriceError(c, 400, "invalid_page")
		return
	}
	items, err := model.ListChannelSalePrices(group, page)
	if err != nil {
		salePriceStoreError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"group": group, "group_default": ratio_setting.GetGroupRatio(group), "page": page.Page, "page_size": page.PageSize, "total": page.Total, "items": items, "write_enabled": channelPriceWriteEnabled()})
}

func PutChannelGroupRatio(c *gin.Context) {
	if !channelPriceWriteEnabled() {
		salePriceError(c, 403, "pricing_read_only")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		salePriceError(c, 404, "channel_not_found")
		return
	}
	var body struct {
		Group   string          `json:"group"`
		Ratio   json.RawMessage `json:"ratio"`
		Version json.RawMessage `json:"version"`
	}
	payload, err := io.ReadAll(io.LimitReader(c.Request.Body, 4097))
	if err != nil || len(payload) > 4096 || common.Unmarshal(payload, &body) != nil {
		salePriceError(c, 400, "invalid_ratio")
		return
	}
	if !validPriceGroup(c, body.Group) {
		return
	}
	version, err := strconv.ParseInt(string(body.Version), 10, 64)
	if err != nil || version < 0 || version == math.MaxInt64 {
		salePriceError(c, 400, "invalid_version")
		return
	}
	var raw *string
	if string(body.Ratio) != "null" {
		value := string(body.Ratio)
		raw = &value
	}
	actor := c.GetInt("id")
	p, old, err := model.SetChannelSalePrice(body.Group, id, raw, version, actor)
	switch {
	case errors.Is(err, model.ErrRatioConflict), errors.Is(err, model.ErrRatioMembership):
		salePriceError(c, 409, err.Error())
	case errors.Is(err, model.ErrRatioChannel), errors.Is(err, model.ErrRatioGroup):
		salePriceError(c, 404, err.Error())
	case errors.Is(err, model.ErrInvalidSaleRatio):
		salePriceError(c, 400, err.Error())
	case err != nil:
		salePriceStoreError(c, err)
	default:
		markAuditLogged(c)
		model.RecordOperationAuditLog(actor, "更新分组渠道销售倍率", c.ClientIP(), "channel.group_ratio", nil, map[string]any{
			"group": body.Group, "channel_id": id, "old_ratio": old, "ratio": p.Ratio, "version": p.Version, "request_id": c.GetString(common.RequestIdKey), "actor_id": actor,
		}, nil)
		common.ApiSuccess(c, gin.H{"group": body.Group, "channel_id": id, "ratio": p.Ratio, "source": p.Source, "version": p.Version})
	}
}
