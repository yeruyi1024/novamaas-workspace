package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupSalePricing(t *testing.T) {
	t.Helper()
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	db := model.DB
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.GroupChannelRatio{}, &model.Option{}, &model.Log{}, &model.UserSession{}))
	groups, special := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	unit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() {
		common.QuotaPerUnit = unit
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(special))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"Agent_Path":1,"seedance":0.76,"default":1,"agent_path":0.92,"empty":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"vip":{"Agent_Path":0.76},"free":{"Agent_Path":0}}`))
}

func TestSaleRatioFixedExamples(t *testing.T) {
	setupSalePricing(t)
	for _, id := range []int{12, 13} {
		require.NoError(t, model.DB.Create(&model.Channel{Id: id, Group: "Agent_Path,seedance", Name: "test", Key: "mock"}).Error)
	}
	oldFX := operation_setting.ModelExchangeRate()
	operation_setting.SetModelExchangeRate(10)
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"fixed":{"per_request":10}}`))
	t.Cleanup(func() {
		operation_setting.SetModelExchangeRate(oldFX)
		require.NoError(t, ratio_setting.UpdateCNYPrices("{}"))
	})
	for _, tc := range []struct {
		name, group, user, source string
		channel, want             int
		defaultRatio              float64
		rate                      string
		timed                     bool
	}{
		{"A01", "seedance", "default", "group", 12, 760, 1, "", false},
		{"A02", "Agent_Path", "default", "group", 12, 1000, 1, "", false},
		{"A03", "Agent_Path", "default", "channel", 12, 800, .9, "0.8", false},
		{"A04", "Agent_Path", "vip", "customer", 12, 760, 1, "0.8", false},
		{"A05", "Agent_Path", "vip", "customer", 13, 760, 1, "0.6", false},
		{"A06", "Agent_Path", "default", "channel", 12, 400, .9, "0.8", true},
		{"A07", "Agent_Path", "free", "customer", 13, 0, 1, "0.6", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(fmt.Sprintf(`{"Agent_Path":%g,"seedance":0.76}`, tc.defaultRatio)))
			if tc.rate != "" {
				require.NoError(t, model.DB.Create(&model.GroupChannelRatio{GroupName: "Agent_Path", ChannelID: tc.channel, Version: 3, Ratio: &tc.rate}).Error)
				t.Cleanup(func() {
					require.NoError(t, model.DB.Where("channel_id = ?", tc.channel).Delete(&model.GroupChannelRatio{}).Error)
				})
			}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{OriginModelName: "fixed", UserGroup: tc.user, UsingGroup: tc.group, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: tc.channel}}
			if tc.timed {
				info.PricingTime = time.Now()
				info.TimePrice = &billing_setting.TimePrice{Multiplier: .5}
			}
			price, err := helper.ModelPriceHelperPerCall(ctx, info)
			require.NoError(t, err)
			assert.Equal(t, tc.want, price.Quota)
			assert.Equal(t, tc.source, price.GroupRatioInfo.SaleRatioSource)
			bc := relay.BuildTaskBillingContext(info)
			raw, err := common.Marshal(bc)
			require.NoError(t, err)
			var saved model.TaskBillingContext
			require.NoError(t, common.Unmarshal(raw, &saved))
			assert.Equal(t, 1, saved.SaleSnapshotVersion)
			require.NotNil(t, saved.SaleBaseRatio)
			if tc.timed {
				ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
				other := service.GenerateTextOtherInfo(ctx, info, 0, .4, 0, 0, 0, 1, -1)
				assert.Equal(t, .5, other["time_multiplier"])
				operation_setting.SetModelExchangeRate(5)
				defer operation_setting.SetModelExchangeRate(10)
				info.StartTime = info.PricingTime.Add(24 * time.Hour)
				retry, err := helper.ModelPriceHelperPerCall(ctx, info)
				require.NoError(t, err)
				assert.Equal(t, 400, retry.Quota)
			}
			if tc.want == 0 {
				assert.Zero(t, *saved.SaleBaseRatio)
				assert.Contains(t, string(raw), `"group_ratio":0`)
			}
		})
	}
}

func TestChannelPriceManagement(t *testing.T) {
	setupSalePricing(t)
	db := model.DB
	root := common.RoleRootUser
	tokens := map[int]string{}
	for _, role := range []int{root, common.RoleAdminUser, common.RoleCommonUser} {
		user := model.User{Username: fmt.Sprint("p", role), Role: role, Status: 1, Group: "default", AffCode: fmt.Sprint(role)}
		require.NoError(t, db.Create(&user).Error)
		bundle, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "test")
		require.NoError(t, err)
		tokens[role] = bundle.AccessToken
	}
	engine := gin.New()
	engine.Use(middleware.RequestId())
	registerChannelRoutes(engine.Group("/api"))
	request := func(role int, path, body string, want int) string {
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		req := httptest.NewRequest(method, "/api/channel/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[role])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	ch := model.Channel{Id: 12, Key: "isolated-private", Name: "A", Models: "one,two", Group: "Agent_Path,seedance", Status: 2, CostDiscount: "0.31", Tag: common.GetPointer("special")}
	require.NoError(t, ch.Insert())
	require.NoError(t, db.Create(&model.Channel{Id: 13, Group: "Agent_Path", Key: "private", Name: "B"}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 14, Group: "agent_path,AgentXPatH", Key: "private", Name: "C"}).Error)
	const list = "group-ratios?group=Agent_Path&page_size=1&p=2"
	const put = "12/group-ratio"
	const first = `{"group":"Agent_Path","ratio":0.81234567,"version":0}`
	t.Setenv("GROUP_CHANNEL_RATIO_WRITE_ENABLED", "false")
	assert.Contains(t, request(root, list, "", 200), `"write_enabled":false`)
	request(root, put, first, 403)
	t.Setenv("GROUP_CHANNEL_RATIO_WRITE_ENABLED", "")
	assert.Contains(t, request(root, list, "", 200), `"write_enabled":true`)
	for _, role := range []int{common.RoleAdminUser, common.RoleCommonUser} {
		request(role, list, "", 403)
		request(role, put, first, 403)
	}
	for _, g := range []string{"", "all", "auto", "null"} {
		request(root, "group-ratios?group="+g, "", 400)
	}
	assert.Contains(t, request(root, "group-ratios?group=empty", "", 200), `"items":[]`)
	body := request(root, list, "", 200)
	for _, v := range []string{`"total":2`, `"status":2`, `"channel_id":12`, `"ratio":null`} {
		assert.Contains(t, body, v)
	}
	for _, v := range []string{"private", "0.31", "seedance", "customer"} {
		assert.NotContains(t, body, v)
	}
	for _, v := range []string{"0", "-1", "1e309", "0.123456789012345678901", `"0.8"`, "false"} {
		request(root, put, strings.Replace(first, "0.81234567", v, 1), 400)
	}
	request(root, put, `{"group":"Agent_Path","version":0}`, 400)
	request(root, put, `{"group":"Agent_Path","ratio":0.8}`, 400)
	request(root, "14/group-ratio", first, 409)
	request(root, "19/group-ratio", first, 404)
	request(root, put, first, 200)
	assert.Contains(t, request(root, put, strings.Replace(first, "0.81234567", "0.5", 1), 409), "version_conflict")
	request(root, put, `{"group":"seedance","version":0,"ratio":0.5}`, 200)
	require.NoError(t, ch.UpdateAbilities(nil))
	assert.Contains(t, request(root, list, "", 200), "0.81234567")
	assert.Contains(t, request(root, put, `{"group":"Agent_Path","version":1,"ratio":null}`, 200), `"version":2`)
	assert.Contains(t, request(root, list, "", 200), `"source":"group"`)
	request(root, put, `{"group":"Agent_Path","version":2,"ratio":0.65}`, 200)
	clone := ch
	clone.Id = 0
	require.NoError(t, clone.Insert())
	price, _, err := model.LookupChannelSalePrice("Agent_Path", clone.Id)
	require.NoError(t, err)
	assert.Nil(t, price.Ratio)
	ch.Group = "seedance"
	require.NoError(t, ch.Update())
	_, _, err = model.LookupChannelSalePrice("Agent_Path", 12)
	require.ErrorIs(t, err, model.ErrRatioMembership)
	ch.Group = "Agent_Path,seedance"
	require.NoError(t, ch.Update())
	price, _, err = model.LookupChannelSalePrice("Agent_Path", 12)
	require.NoError(t, err)
	assert.Nil(t, price.Ratio)
	assert.Equal(t, int64(4), price.Version)
	price, _, err = model.LookupChannelSalePrice("seedance", 12)
	require.NoError(t, err)
	require.NotNil(t, price.Ratio)
	assert.Equal(t, .5, *price.Ratio)
	require.NoError(t, model.EditChannelByTag("special", nil, nil, nil, common.GetPointer("Agent_Path"), nil, nil, nil, nil))
	ch.Group = "Agent_Path,seedance"
	require.NoError(t, ch.Update())
	price, _, err = model.LookupChannelSalePrice("seedance", 12)
	require.NoError(t, err)
	assert.Nil(t, price.Ratio)
	request(root, put, `{"group":"Agent_Path","version":4,"ratio":0.8}`, 200)
	original := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = original })
	require.NoError(t, model.UpdateOption("GroupRatio", `{"seedance":0.76}`))
	require.NoError(t, model.UpdateOption("GroupRatio", `{"seedance":0.76,"Agent_Path":1}`))
	price, _, err = model.LookupChannelSalePrice("Agent_Path", 12)
	require.NoError(t, err)
	assert.Nil(t, price.Ratio)
	require.NoError(t, ch.Delete())
	require.NoError(t, db.Migrator().DropTable(&model.GroupChannelRatio{}))
	request(root, list, "", 500)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	_, err = helper.ResolveSaleRatio(ctx, &relaycommon.RelayInfo{UsingGroup: "Agent_Path"}, 13)
	require.Error(t, err)
}

func TestSalePriceRelay(t *testing.T) {
	oldUsable, oldAuto := setting.UserUsableGroups2JSONString(), setting.AutoGroups2JsonString()
	oldRetry, oldFX := common.RetryTimes, operation_setting.ModelExchangeRate()
	oldLog, oldCache, oldBatch := common.LogConsumeEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	common.RetryTimes, common.LogConsumeEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = 1, true, false, false
	operation_setting.SetModelExchangeRate(10)
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"gpt-4o":{"per_request":10}}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"Agent_Path":"Agent","seedance":"video","auto":"auto"}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["Agent_Path"]`))
	t.Cleanup(func() {
		common.RetryTimes, common.LogConsumeEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRetry, oldLog, oldCache, oldBatch
		operation_setting.SetModelExchangeRate(oldFX)
		require.NoError(t, ratio_setting.UpdateCNYPrices("{}"))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(oldAuto))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		model.InvalidatePricingCache()
	})
	service.InitHttpClient()
	for _, tc := range []struct {
		name, mode                 string
		first, wallet, token, want int
		holds                      []int
	}{
		{"A08", "key", 13, 20000, 20000, 800, []int{600, 800}},
		{"A09", "key", 12, 20000, 20000, 600, []int{800, 800}},
		{"A10 wallet", "key", 13, 700, 20000, 0, []int{600}},
		{"A10 token", "key", 13, 20000, 700, 0, []int{600}},
		{"A16 Key", "key", 0, 20000, 20000, 800, []int{800}},
		{"A16 Agent JWT", "agent", 0, 20000, 20000, 800, []int{800}},
		{"A16 Auto", "auto", 0, 20000, 20000, 800, []int{800}},
		{"A16 customer Key", "key", 0, 20000, 20000, 760, []int{760}},
		{"A16 customer Agent JWT", "agent", 0, 20000, 20000, 760, []int{760}},
		{"A16 customer Auto", "auto", 0, 20000, 20000, 760, []int{760}},
		{"A17 inherited first", "inherit", 13, 20000, 20000, 800, []int{1000, 1000}},
		{"A17 Auto trusted to paid", "cross", 13, 20000, 20000, 800, []int{0, 0, 800}},
		{"A10 Auto free to paid", "free", 13, 20000, 20000, 800, []int{0, 0, 800}},
		{"A17 trusted legacy", "legacy", 0, 20000, 20000, 1000, []int{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSalePricing(t)
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.AgentRequest{}, &model.AgentSession{}, &model.Model{}, &model.Vendor{}, &model.UserSubscription{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
			user := model.User{Username: "buyer", Group: "default", Status: 1, Quota: tc.wallet}
			if tc.want == 760 {
				user.Group = "vip"
			}
			require.NoError(t, db.Create(&user).Error)
			token := &model.Token{UserId: user.Id, Key: "isolated", Group: "Agent_Path", Status: 1, RemainQuota: tc.token, ExpiredTime: -1}
			auth, path := "sk-isolated", "/v1/chat/completions"
			cross := tc.mode == "cross" || tc.mode == "free"
			if cross {
				token.CrossGroupRetry = true
				token.AutoGroups = `["seedance","Agent_Path"]`
				if tc.mode == "free" {
					require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"default":{"seedance":0}}`))
				}
			}
			if tc.mode == "auto" || cross {
				token.Group = "auto"
			}
			if tc.mode == "agent" {
				session, err := service.CreateLoginSession(user.Id, service.AgentLoginMethod, "127.0.0.1", "desktop")
				require.NoError(t, err)
				auth, path = session.AccessToken, "/api/agent/v1/chat/completions"
				token, err = model.GetOrCreateAgentToken(user.Id)
				require.NoError(t, err)
				require.NoError(t, db.Model(token).Updates(map[string]any{"group": "Agent_Path", "remain_quota": tc.token, "unlimited_quota": false}).Error)
			} else {
				require.NoError(t, db.Create(token).Error)
			}
			type attempt struct{ id, wallet, token int }
			attempts := make(chan attempt, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var id int
				_, err := fmt.Sscanf(r.Header.Get("Authorization"), "Bearer mock%d", &id)
				assert.NoError(t, err)
				var u model.User
				var k model.Token
				assert.NoError(t, db.First(&u, user.Id).Error)
				assert.NoError(t, db.First(&k, token.Id).Error)
				attempts <- attempt{id, tc.wallet - u.Quota, tc.token - k.RemainQuota}
				w.Header().Set("Content-Type", "application/json")
				if id == tc.first {
					w.WriteHeader(503)
					_, _ = w.Write([]byte(`{"error":{"message":"rejected","type":"server_error"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":"mock","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`))
			}))
			defer server.Close()
			for _, id := range []int{12, 13} {
				if tc.first == 0 && id == 13 {
					continue
				}
				priority := int64(1)
				if id == tc.first {
					priority = 2
				}
				ch := model.Channel{Id: id, Name: "mock", Type: constant.ChannelTypeOpenAI, Models: "gpt-4o", Group: "Agent_Path", Key: fmt.Sprint("mock", id), Status: 1, Priority: &priority, BaseURL: &server.URL, CostDiscount: "0.5", OutputType: "text"}
				if cross && id == 13 {
					ch.Group = "seedance"
				}
				require.NoError(t, ch.Insert())
				if tc.mode != "legacy" && ch.Group == "Agent_Path" && !(tc.mode == "inherit" && id == 13) {
					rate := "0.8"
					if id == 13 {
						rate = "0.6"
					}
					_, _, err := model.SetChannelSalePrice("Agent_Path", id, &rate, 0, 1)
					require.NoError(t, err)
				}
			}
			model.InvalidatePricingCache()
			engine := gin.New()
			engine.Use(middleware.RequestId())
			SetRelayRouter(engine)
			req := httptest.NewRequest("POST", path, strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"max_tokens":20}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+auth)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if tc.want == 0 {
				require.Equal(t, 403, w.Code, w.Body.String())
			} else {
				require.Equal(t, 200, w.Code, w.Body.String())
			}
			require.Len(t, attempts, len(tc.holds))
			var final int
			for i, held := range tc.holds {
				a := <-attempts
				final = a.id
				if i == 0 && tc.first > 0 {
					assert.Equal(t, tc.first, a.id)
				}
				assert.Equal(t, held, a.wallet)
				assert.Equal(t, held, a.token)
			}
			require.Eventually(t, func() bool {
				var u model.User
				var k model.Token
				return db.First(&u, user.Id).Error == nil && db.First(&k, token.Id).Error == nil && u.Quota == tc.wallet-tc.want && k.RemainQuota == tc.token-tc.want
			}, 2*time.Second, 10*time.Millisecond)
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			var entries []model.BillingEntry
			require.NoError(t, db.Find(&entries).Error)
			if tc.want == 0 {
				assert.Empty(t, logs)
				assert.Empty(t, entries)
				return
			}
			require.Len(t, entries, 1)
			assert.Equal(t, int64(tc.want), entries[0].Quota)
			require.Len(t, logs, 1)
			assert.Equal(t, "Agent_Path", logs[0].Group)
			assert.Equal(t, final, logs[0].ChannelId)
			assert.Equal(t, tc.want, logs[0].Quota)
			if tc.want == 760 {
				assert.Contains(t, logs[0].Other, `"sale_ratio_source":"customer"`)
				assert.Contains(t, logs[0].Other, `"user_group_ratio":0.76`)
			} else if tc.mode != "legacy" {
				assert.Contains(t, logs[0].Other, `"sale_ratio_source":"channel"`)
			}
			var cost model.CostAccountingSnapshot
			require.NoError(t, db.First(&cost).Error)
			assert.Equal(t, int64(500), cost.CostQuota)
			assert.Equal(t, final, cost.ChannelID)
		})
	}
}

func TestAcceptedTaskKeepsChannelPriceAfterEdit(t *testing.T) {
	setupSalePricing(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingAccount{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	original := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(original)) })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"async-usd":1}`))
	user := model.User{Username: "async", Group: "default", Quota: 10000, UsedQuota: 700}
	require.NoError(t, db.Create(&user).Error)
	ch := model.Channel{Id: 12, Group: "Agent_Path", Name: "test", Models: "async-usd", Key: "isolated", Status: 1}
	require.NoError(t, ch.Insert())
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	tasks := make([]model.Task, 2)
	for i, raw := range []string{"0.8", "0.6"} {
		_, _, err := model.SetChannelSalePrice("Agent_Path", ch.Id, &raw, int64(i), 1)
		require.NoError(t, err)
		info := &relaycommon.RelayInfo{OriginModelName: "async-usd", UsingGroup: ch.Group, UserGroup: user.Group, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: ch.Id}}
		quote, err := helper.ModelPriceHelperPerCall(ctx, info)
		require.NoError(t, err)
		assert.Equal(t, []int{400, 300}[i], quote.Quota)
		task := model.Task{TaskID: fmt.Sprint("usd", i), ChannelId: ch.Id, Group: ch.Group, UserId: user.Id, Quota: quote.Quota}
		task.Properties.RequestID = fmt.Sprint("request", i)
		task.PrivateData.BillingSource = service.BillingSourceWallet
		task.PrivateData.BillingContext = relay.BuildTaskBillingContext(info)
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, db.First(&tasks[i], task.ID).Error)
	}
	for i := range tasks {
		stale := tasks[i]
		service.RecalculateTaskQuotaByTokens(t.Context(), &tasks[i], 1000)
		service.RecalculateTaskQuotaByTokens(t.Context(), &stale, 1000)
		assert.Equal(t, []int{800, 600}[i], tasks[i].Quota)
	}
	var entries []model.BillingEntry
	require.NoError(t, db.Order("id").Find(&entries).Error)
	require.Len(t, entries, 2)
	assert.Equal(t, int64(400), entries[0].Quota)
	assert.Equal(t, int64(300), entries[1].Quota)
	var log model.Log
	require.NoError(t, db.First(&log).Error)
	assert.Contains(t, log.Other, `"submission_request_id":"request0"`)
}

func TestConcurrentFirstChannelPrice(t *testing.T) {
	setupSalePricing(t)
	require.NoError(t, model.DB.Create(&model.Channel{Id: 12, Group: "Agent_Path", Name: "test", Key: "isolated"}).Error)
	start := make(chan struct{})
	results := make(chan error, 2)
	for i, raw := range []string{"0.8", "0.6"} {
		go func() {
			<-start
			_, _, err := model.SetChannelSalePrice("Agent_Path", 12, &raw, 0, i+1)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, model.ErrRatioConflict)
}
