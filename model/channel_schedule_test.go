package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/schedule"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelAvailabilityBeforePriority(t *testing.T) {
	setupChannelStatusTest(t)
	oldCache := common.MemoryCacheEnabled
	oldChannels, oldGroups, oldConfigs := channelsIDM, group2model2channels, channel2advancedCustomConfig
	t.Cleanup(func() {
		common.MemoryCacheEnabled = oldCache
		channelsIDM, group2model2channels, channel2advancedCustomConfig = oldChannels, oldGroups, oldConfigs
	})
	closedDay := (time.Now().UTC().Weekday() + 2) % 7
	closed := &schedule.Weekly{Enabled: true, Timezone: "UTC", Rules: []schedule.Rule{{Weekdays: []time.Weekday{closedDay}, Start: "00:00", End: "24:00"}}}
	for i := int64(1); i <= 3; i++ {
		ch := Channel{Name: "scheduled", Key: "test", Group: "default", Models: "kimi", Status: common.ChannelStatusEnabled, Priority: common.GetPointer(i)}
		if i == 3 {
			ch.Availability = closed
		}
		require.NoError(t, DB.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(nil))
	}
	for _, cached := range []bool{false, true} {
		common.MemoryCacheEnabled = cached
		InitChannelCache()
		for retry, want := range []int64{2, 1} {
			ch, err := GetRandomSatisfiedChannel("default", "kimi", retry, "/v1/chat/completions")
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, want, ch.GetPriority())
		}
	}
}
