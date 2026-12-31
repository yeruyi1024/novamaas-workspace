package router

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMediaOptionManagement(t *testing.T) {
	setupSalePricing(t)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetApiRouter(engine)
	key := b.MediaPricingOptionKey
	prev := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		oldSchedule := prev[b.TimePricingOptionKey]
		if oldSchedule == "" {
			oldSchedule = "{}"
		}
		require.NoError(t, model.UpdateOptionsBulk(map[string]string{key: "{}", b.TimePricingOptionKey: oldSchedule}))
		common.OptionMap = prev
	})
	request := func(token, raw string, schedule ...string) *httptest.ResponseRecorder {
		method := "GET"
		if raw != "" {
			method = "PUT"
		}
		payload := gin.H{"key": key, "value": raw}
		if len(schedule) > 0 {
			payload["time_pricing"] = schedule[0]
		}
		body, err := common.Marshal(payload)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/api/option/", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	const raw = `{"A":{"mode":"image","currency":"CNY","rates":[{"price":"0.080"}]},"B":{"mode":"image","currency":"CNY","rates":[{"price":"0.16"}]}}`
	for _, role := range []int{common.RoleAdminUser, common.RoleRootUser} {
		user := model.User{Username: fmt.Sprint("media", role), Role: role, Status: 1, Group: "default", AffCode: fmt.Sprint(role)}
		require.NoError(t, model.DB.Create(&user).Error)
		bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "test")
		require.NoError(t, err)
		token := bundle.AccessToken
		w := request(token, raw)
		if role != common.RoleRootUser {
			require.Equal(t, 403, w.Code, w.Body.String())
			continue
		}
		require.Equal(t, 200, w.Code, w.Body.String())
		require.True(t, gjson.Get(w.Body.String(), "success").Bool(), w.Body.String())
		modified := strings.Replace(raw, "0.080", "0.000007", 1)
		const schedule = `{"A":{"enabled":true,"timezone":"Asia/Shanghai","rules":[{"weekdays":[1,2],"start":"22:00","end":"08:00","multiplier":0.5}]}}`
		require.True(t, gjson.Get(request(token, modified, schedule).Body.String(), "success").Bool())
		require.NotNil(t, b.TimePricingFor("A"))
		assert.False(t, gjson.Get(request(token, raw, strings.Replace(schedule, "0.5", "-1", 1)).Body.String(), "success").Bool())
		assert.Equal(t, "0.000007", b.MediaPricingFor("A").Rates[0].Price)
		assert.False(t, gjson.Get(request(token, "null", "{}").Body.String(), "success").Bool())
		assert.False(t, gjson.Get(request(token, strings.Replace(raw, "0.16", "", 1)).Body.String(), "success").Bool())
		readback := request(token, "")
		assert.JSONEq(t, schedule, gjson.Get(readback.Body.String(), `data.#(key=="billing_setting.time_pricing").value`).String())
		assert.JSONEq(t, modified, gjson.Get(readback.Body.String(), `data.#(key=="billing_setting.media_pricing").value`).String())
		require.NotNil(t, b.MediaPricingFor("B"))
		assert.Equal(t, "0.16", b.MediaPricingFor("B").Rates[0].Price)
		assert.Nil(t, b.MediaPricingFor("B-2k"))
		require.True(t, gjson.Get(request(token, "{}").Body.String(), "success").Bool())
		assert.Nil(t, b.MediaPricingFor("A"))
		assert.NotNil(t, b.TimePricingFor("A"))
	}
}

func TestMediaCatalogVisibility(t *testing.T) {
	setupSalePricing(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Vendor{}))
	original := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		b.PublishMediaPricing(nil)
		model.InvalidatePricingCache()
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(original))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	prices, err := b.ParseMediaPricing(`{"art":{"mode":"image","currency":"CNY","input":"0.050","rates":[{"resolution":"1K","price":"0.08"},{"resolution":"2K","price":"0.16"}]},"private-art":{"mode":"image","currency":"USD","rates":[{"price":"0.02"}]}}`)
	require.NoError(t, err)
	b.PublishMediaPricing(prices)
	for name, group := range map[string]string{"art": "default", "private-art": "seedance"} {
		ch := model.Channel{Type: constant.ChannelTypeAli, Name: name, Group: group, Models: name, Status: common.ChannelStatusEnabled, Key: "private-api-key", CostDiscount: "0.81235", OutputType: "image"}
		require.NoError(t, ch.Insert())
	}
	model.InvalidatePricingCache()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "/api/pricing", nil)
	controller.GetPricing(c)
	require.Equal(t, 200, rec.Code)
	body := rec.Body.String()
	row := gjson.Get(body, `data.#(model_name=="art")`)
	assert.Equal(t, "media", row.Get("billing_mode").String())
	assert.Equal(t, "0.050", row.Get("media_pricing.input").String())
	assert.Equal(t, "2K", row.Get("media_pricing.rates.1.resolution").String())
	assert.NotContains(t, body, "private-art")
	assert.NotContains(t, body, "private-api-key")
	assert.NotContains(t, body, "0.81235")
}
