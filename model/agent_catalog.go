package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

const AgentChannelIDs = "agent_authorized_channels"

type AgentModelRoute struct {
	AbilityWithChannel
	OutputType string
	Endpoints  []constant.EndpointType `gorm:"-"`
}

// Preserve all owners until output type and protocol have been checked.
func GetAgentModelRoutes(names, groups []string) (map[string][]AgentModelRoute, error) {
	routes := make(map[string][]AgentModelRoute)
	if len(groups) == 0 || len(names) == 0 {
		return routes, nil
	}
	var rows []AgentModelRoute
	err := DB.Table("abilities").Select("abilities.*, channels.type as channel_type, channels.output_type").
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
	for _, r := range rows {
		r.Endpoints = getPricingEndpointTypesForAbility(r.AbilityWithChannel, configs)
		routes[r.Model] = append(routes[r.Model], r)
	}
	return routes, nil
}
