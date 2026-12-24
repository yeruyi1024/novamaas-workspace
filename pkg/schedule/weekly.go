// Package schedule matches weekly rules in local wall time. Weekdays refer
// to the start of a window, even when it ends on the following day.
package schedule

import (
	"fmt"
	"slices"
	"sync"
	"time"
	_ "time/tzdata"
)

type Weekly struct {
	Enabled  bool   `json:"enabled"`
	Timezone string `json:"timezone"`
	Rules    []Rule `json:"rules"`
}

type Rule struct {
	Weekdays   []time.Weekday `json:"weekdays"`
	Start      string         `json:"start"`
	End        string         `json:"end"`
	Name       string         `json:"name,omitempty"`
	Multiplier float64        `json:"multiplier,omitempty"`
}

var zones sync.Map

func location(zone string) (*time.Location, error) {
	if zone == "" || zone == "Local" {
		return nil, fmt.Errorf("explicit time zone required")
	}
	if v, ok := zones.Load(zone); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(zone)
	if err == nil {
		zones.Store(zone, loc)
	}
	return loc, err
}

func ValidMultiplier(value float64) bool {
	return value >= 0.000001 && value <= 100
}

func (s *Weekly) Validate(pricing bool) error {
	if s == nil || !s.Enabled && len(s.Rules) == 0 {
		return nil
	}
	if _, err := location(s.Timezone); err != nil {
		return err
	}
	if len(s.Rules) == 0 {
		return fmt.Errorf("at least one time window is required")
	}
	const day = 1440
	var occupied [7 * day]bool
	for i, r := range s.Rules {
		start, err := time.Parse("15:04", r.Start)
		end, endErr := time.Parse("15:04", r.End)
		if len(r.Weekdays) == 0 || len(r.Start) != 5 || len(r.End) != 5 || err != nil || (r.End != "24:00" && endErr != nil) || r.Start == r.End {
			return fmt.Errorf("invalid time window %d", i+1)
		}
		if pricing && !ValidMultiplier(r.Multiplier) {
			return fmt.Errorf("window %d multiplier must be within 0.000001–100", i+1)
		}
		from, to := start.Hour()*60+start.Minute(), end.Hour()*60+end.Minute()
		if to <= from {
			to += day
		}
		for _, d := range r.Weekdays {
			if d < 0 || d > 6 {
				return fmt.Errorf("invalid weekday in window %d", i+1)
			}
			for m := from; m < to; m++ {
				idx := (int(d)*day + m) % len(occupied)
				if occupied[idx] {
					return fmt.Errorf("overlapping time window %d", i+1)
				}
				occupied[idx] = true
			}
		}
	}
	return nil
}

func (s *Weekly) Match(at time.Time) *Rule {
	if s == nil || !s.Enabled {
		return nil
	}
	loc, err := location(s.Timezone)
	if err != nil {
		return nil
	}
	local := at.In(loc)
	clock := local.Format("15:04")
	for i, r := range s.Rules {
		weekday := local.Weekday()
		if r.Start < r.End {
			if clock < r.Start || clock >= r.End {
				continue
			}
		} else if clock < r.End {
			weekday = (weekday + 6) % 7
		} else if clock < r.Start {
			continue
		}
		if slices.Contains(r.Weekdays, weekday) {
			return &s.Rules[i]
		}
	}
	return nil
}

func (s *Weekly) Available(at time.Time) bool {
	return s == nil || !s.Enabled || s.Match(at) != nil
}
