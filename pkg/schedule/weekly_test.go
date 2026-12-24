package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWeekendRollover(t *testing.T) {
	s := Weekly{Enabled: true, Timezone: "Asia/Shanghai", Rules: []Rule{{Weekdays: []time.Weekday{time.Saturday}, Start: "23:30", End: "01:15", Multiplier: 0.5}}}
	require.NoError(t, s.Validate(true))
	for _, tc := range []struct {
		stamp string
		want  bool
	}{{"2026-12-26T15:29:59Z", false}, {"2026-12-26T15:30:00Z", true}, {"2026-12-26T17:14:59Z", true}, {"2026-12-26T17:15:00Z", false}, {"2026-12-27T15:30:00Z", false}} {
		at, err := time.Parse(time.RFC3339, tc.stamp)
		require.NoError(t, err)
		assert.Equal(t, tc.want, s.Available(at), tc.stamp)
	}
	s.Rules = append(s.Rules, Rule{Weekdays: []time.Weekday{0}, Start: "01:14", End: "24:00", Multiplier: 1})
	require.Error(t, s.Validate(true))
	s.Rules[1].Start = "01:15"
	require.NoError(t, s.Validate(true))
	s.Rules[1].Multiplier = 0
	require.Error(t, s.Validate(true))
	s.Timezone = "Bad/Zone"
	require.Error(t, s.Validate(false))
}
