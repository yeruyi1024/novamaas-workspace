package router

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type hyTransport func(*http.Request) (*http.Response, error)

func (f hyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHyImageRelayAndRecovery(t *testing.T) {
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.HyImageOrder{}, &model.Task{}, &model.AgentSubmission{}, &model.AgentRequest{}, &model.AgentSession{}, &model.UserSession{}, &model.Channel{}, &model.Model{}, &model.Vendor{}, &model.Log{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	oldFX, oldEnabled, oldBatch := operation_setting.ModelExchangeRate(), common.LogConsumeEnabled, common.BatchUpdateEnabled
	oldPass := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	oldTransport := service.PublicImageClient.Transport
	service.InitHttpClient()
	oldGen := service.GetHttpClient().Transport
	t.Cleanup(func() {
		service.PublicImageClient.Transport = oldTransport
		service.GetHttpClient().Transport = oldGen
		common.LogConsumeEnabled, common.BatchUpdateEnabled = oldEnabled, oldBatch
		model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldPass
		operation_setting.SetModelExchangeRate(oldFX)
		require.NoError(t, ratio_setting.UpdateCNYPrices("{}"))
		model.InvalidatePricingCache()
	})
	common.LogConsumeEnabled, common.BatchUpdateEnabled = true, false
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = true
	operation_setting.SetModelExchangeRate(7)
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"hy-image-v3.5":{"input_per_million":10}}`))
	user := model.User{Username: "hy-user", Group: "default", Status: common.UserStatusEnabled, Quota: 500000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "hyordinary", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 500000}
	require.NoError(t, db.Create(&token).Error)
	channel := model.Channel{Name: "Tencent image", Models: common.HyImageModel, Type: constant.ChannelTypeTencent, Key: "provider", Group: "default", Status: common.ChannelStatusEnabled, OutputType: "image", CostDiscount: "0.60"}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Enabled: true, Model: common.HyImageModel}).Error)
	model.InvalidatePricingCache()
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	var img bytes.Buffer
	require.NoError(t, png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 256, 256))))
	generations, downloads := 0, 0
	scenario := "success"
	var cancelRequest context.CancelFunc
	expectedReserve := 21429
	service.GetHttpClient().Transport = hyTransport(func(r *http.Request) (*http.Response, error) {
		generations++
		deadline, bounded := r.Context().Deadline()
		require.True(t, bounded, "a stalled provider must not exhaust the image queue")
		assert.LessOrEqual(t, time.Until(deadline), 15*time.Minute)
		assert.Equal(t, "https://tokenhub.tencentmaas.com/v1/wand/hunyuan-image/generation", r.URL.String())
		assert.Equal(t, "Bearer provider", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		data, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"model":"hy-image-v3.5","task_type":"text2image","messages":[{"role":"user","content":"apple"}],"size":"1536x1024","allow_auto_multi":false}`, string(data))
		var order model.HyImageOrder
		require.NoError(t, db.Where("stage = ?", "dispatched").First(&order).Error)
		assert.Equal(t, expectedReserve, order.Reserved)
		if order.Funding == "subscription" {
			var reserved model.UserSubscription
			require.NoError(t, db.First(&reserved, order.SubscriptionID).Error)
			assert.Equal(t, int64(expectedReserve), reserved.AmountUsed)
		} else {
			var reserved model.BillingOperation
			require.NoError(t, db.Where("id = ?", order.OperationID).First(&reserved).Error)
			assert.Equal(t, int64(expectedReserve), reserved.Reserved)
			assert.Equal(t, "reserved", reserved.State)
		}
		status := 200
		response := `{"status":"succeeded","request_id":"tx-123","usage":{"prompt_tokens":21,"total_tokens":21},"tokenhub_usage":{"total_tokens":20000},"assembled_history":["do-not-leak"],"choices":[{"delta":{"image":{"url":"http://aigc-output-image-file-1326893053.cos.ap-guangzhou.myqcloud.com/image.png?signature=secret"}}}]}`
		switch scenario {
		case "success":
			operation_setting.SetModelExchangeRate(9)
		case "partial":
			response = strings.Replace(response, "succeeded", "partial", 1)
		case "invalid":
			response = strings.Replace(response, "20000", "30001", 1)
		case "cancel":
			cancelRequest()
			require.ErrorIs(t, r.Context().Err(), context.Canceled)
			return nil, r.Context().Err()
		case "timeout":
			return nil, errors.New("upstream timeout")
		case "reject":
			status = 401
			response = `{"error":{"message":"secret"}}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	service.PublicImageClient.Transport = hyTransport(func(r *http.Request) (*http.Response, error) {
		downloads++
		assert.Equal(t, "https", r.URL.Scheme)
		assert.Empty(t, r.Header.Get("Authorization"))
		if scenario == "download" {
			return nil, errors.New("download failed")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(img.Bytes()))}, nil
	})
	const prompt = `{"model":"hy-image-v3.5","prompt":"apple","size":"1536x1024","stream":false,"quality":"auto","n":1}`
	const path = "/v1/images/generations"
	call := func(method, path, auth, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if scenario == "cancel" {
			ctx, cancel := context.WithCancel(req.Context())
			defer cancel()
			cancelRequest = cancel
			req = req.WithContext(ctx)
		}
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "hy-test")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		assert.NotContains(t, w.Body.String(), "secret")
		assert.NotContains(t, w.Body.String(), "do-not-leak")
		return w
	}
	getOrder := func(id string) model.HyImageOrder {
		var order model.HyImageOrder
		require.NoError(t, db.Where("request_id = ?", id).First(&order).Error)
		assert.NotContains(t, order.Evidence, "signature")
		return order
	}
	balance := func(want int) {
		var u model.User
		var tok model.Token
		require.NoError(t, db.First(&u, user.Id).Error)
		require.NoError(t, db.First(&tok, token.Id).Error)
		assert.Equal(t, want, u.Quota)
		assert.Equal(t, want, tok.RemainQuota)
		assert.Equal(t, 500000-want, tok.UsedQuota)
	}
	assert.Contains(t, call("GET", "/v1/models", token.Key, "", 200).Body.String(), common.HyImageModel)
	call("POST", path, token.Key, strings.Replace(prompt, `"n":1`, `"n":0`, 1), 400)
	call("POST", "/v1/chat/completions", token.Key, `{"model":"hy-image-v3.5","messages":[{"role":"user","content":"apple"}]}`, 400)
	require.NoError(t, db.Model(&user).Update("quota", 21428).Error)
	call("POST", path, token.Key, prompt, 403)
	require.NoError(t, db.Model(&user).Update("quota", 500000).Error)
	require.NoError(t, db.Model(&token).Update("remain_quota", 21428).Error)
	call("POST", path, token.Key, prompt, 403)
	require.NoError(t, db.Model(&token).Update("remain_quota", 500000).Error)
	require.Zero(t, generations)
	w := call("POST", path, token.Key, prompt, 200)
	assert.Contains(t, w.Body.String(), base64.StdEncoding.EncodeToString(img.Bytes()))
	operation_setting.SetModelExchangeRate(7)
	order := getOrder(w.Header().Get(common.RequestIdKey))
	assert.Equal(t, "complete", order.Stage)
	assert.Equal(t, "delivered", order.Delivery)
	balance(485714)
	var log model.Log
	require.NoError(t, db.Where("request_id = ? AND type = ?", order.RequestID, model.LogTypeConsume).First(&log).Error)
	assert.Equal(t, "tx-123", log.UpstreamRequestId)
	assert.Equal(t, 21, log.PromptTokens)
	assert.Zero(t, log.CompletionTokens)
	assert.Equal(t, 14286, log.Quota)
	assert.Contains(t, log.Other, `"billing_tokens":20000`)
	assert.Contains(t, log.Other, "tokenhub_usage.total_tokens")
	var cost model.CostAccountingSnapshot
	require.NoError(t, db.Where("request_id = ?", order.RequestID).First(&cost).Error)
	assert.Equal(t, int64(8572), cost.CostQuota)
	assert.Error(t, order.Release(1))
	for _, tc := range []struct {
		mode, stage string
		code        int
	}{
		{"invalid", "invalid_usage", 502}, {"partial", "partial", 502}, {"timeout", "transport_failed", 502}, {"cancel", "transport_failed", 502}, {"download", "download_failed", 502}, {"reject", "released", 400},
	} {
		scenario = tc.mode
		before := generations
		w = call("POST", path, token.Key, prompt, tc.code)
		order = getOrder(w.Header().Get(common.RequestIdKey))
		require.Equal(t, tc.stage, order.Stage)
		assert.Equal(t, before+1, generations)
		if scenario != "reject" {
			balance(464285)
			require.NoError(t, order.Release(1))
		}
		require.NoError(t, order.Release(1))
		balance(485714)
	}
	assert.Equal(t, 3, downloads)
	fail := ""
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:hy-accounting", func(tx *gorm.DB) {
		if fail != "" && tx.Statement.Table == fail {
			tx.AddError(fmt.Errorf("forced failure"))
		}
	}))
	scenario = "recovery"
	for i, table := range []string{"logs", "cost_accounting_snapshots", "billing_entries"} {
		fail = table
		w = call("POST", path, token.Key, prompt, 502)
		fail = ""
		order = getOrder(w.Header().Get(common.RequestIdKey))
		require.Equal(t, []string{"log_failed", "cost_failed", "settlement_failed"}[i], order.Stage)
		if table == "billing_entries" {
			balance(485714 - i*14286 - 21429)
			require.NoError(t, order.Settle(1))
			assert.Error(t, order.Settle(1))
		}
		require.NoError(t, order.WriteEvidence(1))
		assert.Error(t, order.WriteEvidence(1))
		balance(485714 - (i+1)*14286)
	}
	// A real Agent task must use the selected channel price for both the
	// maximum hold and final charge, then retain the exact quote for audit.
	rate := "0.7"
	rule := model.GroupChannelRatio{GroupName: "default", ChannelID: channel.Id, Version: 3, Ratio: &rate}
	require.NoError(t, db.Create(&rule).Error)
	expectedReserve = 15000
	session, err := service.CreateLoginSession(user.Id, service.AgentLoginMethod, "127.0.0.1", "desktop")
	require.NoError(t, err)
	_, err = model.GetOrCreateAgentToken(user.Id)
	require.NoError(t, err)
	catalog := call("GET", "/api/agent/v1/models?type=image", session.AccessToken, "", 200).Body.String()
	assert.Contains(t, catalog, common.HyImageModel)
	assert.NotContains(t, catalog, "unitPriceYuan")
	w = call("POST", "/api/agent"+path, session.AccessToken, prompt, 202)
	var task struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &task))
	require.NotEmpty(t, task.ID)
	before := generations
	controller.RunAgentImage(task.ID)
	controller.RunAgentImage(task.ID)
	query := "/api/agent/v1/images/tasks/" + task.ID
	assert.Contains(t, call("GET", query, session.AccessToken, "", 200).Body.String(), `"status":"completed"`)
	assert.Equal(t, img.Bytes(), call("GET", query+"/content", session.AccessToken, "", 200).Body.Bytes())
	call("GET", query+"/content", session.AccessToken, "", 200)
	assert.Equal(t, before+1, generations)
	finished, err := model.AgentMediaTask(user.Id, task.ID, "image")
	require.NoError(t, err)
	assert.Equal(t, 10000, finished.Quota)
	assert.Equal(t, channel.Id, finished.ChannelId)
	assert.Equal(t, "default", finished.Group)
	snapshot := finished.PrivateData.BillingContext
	require.NotNil(t, snapshot)
	assert.Equal(t, "channel", snapshot.SaleRatioSource)
	assert.Equal(t, int64(3), snapshot.SaleRuleVersion)
	assert.Equal(t, 0.7, snapshot.GroupRatio)
	require.NotNil(t, snapshot.CNYQuote)
	var agentOrder model.HyImageOrder
	require.NoError(t, db.Where("user_id = ? AND token_id = ?", user.Id, finished.PrivateData.TokenId).First(&agentOrder).Error)
	assert.Equal(t, "delivered", agentOrder.Delivery)
	assert.Equal(t, finished.Quota, agentOrder.Actual)
	assert.Equal(t, channel.Id, agentOrder.ChannelID)
	require.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.GroupChannelRatio{}).Error)
	expectedReserve = 21429
	other := model.User{Username: "hy-other", AffCode: "second", Group: "default", Status: common.UserStatusEnabled, Quota: 100000}
	require.NoError(t, db.Create(&other).Error)
	another, err := service.CreateLoginSession(other.Id, service.AgentLoginMethod, "127.0.0.1", "desktop")
	require.NoError(t, err)
	call("GET", query+"/content", another.AccessToken, "", 404)
	var count int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.Equal(t, int64(5), count)

	plan := model.SubscriptionPlan{Title: "Hy subscription", TotalAmount: 100000}
	require.NoError(t, db.Create(&plan).Error)
	sub := model.UserSubscription{UserId: user.Id, PlanId: plan.Id, Status: "active", AmountTotal: 21428, EndTime: common.GetTimestamp() + 3600}
	require.NoError(t, db.Create(&sub).Error)
	before = generations
	call("POST", path, token.Key, prompt, 403)
	assert.Equal(t, before, generations)
	require.NoError(t, db.Model(&sub).Update("amount_total", 100000).Error)
	scenario = "reject"
	call("POST", path, token.Key, prompt, 400)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	scenario = "subscription"
	call("POST", path, token.Key, prompt, 200)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.Equal(t, int64(14286), sub.AmountUsed)
}
