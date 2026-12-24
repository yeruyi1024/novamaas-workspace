package model

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/schedule"
)

const AgentChannelIDs = "agent_authorized_channels"

type AgentModelRoute struct {
	AbilityWithChannel
	Availability *schedule.Weekly `gorm:"type:text;serializer:json"`
	OutputType   string
	Endpoints    []constant.EndpointType `gorm:"-"`
}

// Preserve all owners until output type and protocol have been checked.
func GetAgentModelRoutes(names, groups []string, forRelay bool) (map[string][]AgentModelRoute, error) {
	routes := make(map[string][]AgentModelRoute)
	if len(groups) == 0 || len(names) == 0 {
		return routes, nil
	}
	var rows []AgentModelRoute
	err := DB.Table("abilities").Select("abilities.*, channels.type as channel_type, channels.output_type, channels.availability").
		Joins("JOIN channels ON channels.id = abilities.channel_id").
		Where("abilities.model IN ? AND abilities."+commonGroupCol+" IN ? AND abilities.enabled = ? AND channels.status = ?", names, groups, true, common.ChannelStatusEnabled).
		Order("COALESCE(abilities.priority,0) DESC, abilities.weight DESC, abilities.channel_id ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	abilities := make([]AbilityWithChannel, 0, len(rows))
	for _, r := range rows {
		abilities = append(abilities, r.AbilityWithChannel)
	}
	configs := loadPricingAdvancedCustomConfigs(abilities)
	now := time.Now()
	var closed []AgentModelRoute
	for _, r := range rows {
		r.Endpoints = getPricingEndpointTypesForAbility(r.AbilityWithChannel, configs)
		if r.Availability.Available(now) {
			routes[r.Model] = append(routes[r.Model], r)
		} else if forRelay {
			closed = append(closed, r)
		}
	}
	// Only live routes drive discovery and preferred transport. Keep the
	// remaining authorized IDs for retries that cross a time boundary.
	for _, r := range closed {
		routes[r.Model] = append(routes[r.Model], r)
	}
	return routes, nil
}
