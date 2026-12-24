package controller

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/schedule"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExpiredChannelRetryStartsAtHighestLivePriority(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	const name = "schedule-test"
	for _, id := range []int{10, 5, 1} {
		ch := model.Channel{
			Id: id, Name: "test", Key: "test", Models: name,
			Type: constant.ChannelTypeOpenAI, Group: "default",
			Priority: common.GetPointer(int64(id)), Status: common.ChannelStatusEnabled,
		}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	// Reproduce the context left by an attempt whose channel window has since ended.
	closedDay := (time.Now().UTC().Weekday() + 2) % 7
	expired := &model.Channel{
		Id: 20, Type: constant.ChannelTypeOpenAI, Key: "test",
		Availability: &schedule.Weekly{
			Enabled: true, Timezone: "UTC",
			Rules: []schedule.Rule{{Weekdays: []time.Weekday{closedDay}, Start: "00:00", End: "24:00"}},
		},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, expired, name))
	info := &relaycommon.RelayInfo{
		OriginModelName: name, UsingGroup: "default", UserGroup: "default",
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 20},
	}
	param := &service.RetryParam{
		Ctx: c, ModelName: name, TokenGroup: "default",
		RequestPath: c.Request.URL.Path, Retry: common.GetPointer(1),
	}
	for i, want := range []int{10, 5} {
		ch, err := getChannel(c, info, param)
		require.Nil(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, want, ch.Id)
		assert.Equal(t, i+1, param.GetRetry(), "changing windows must not grant extra attempts")
		param.IncreaseRetry()
	}
}
