package model

import "github.com/QuantumNous/new-api/constant"

// FindAgentCatalogToken is read-only. A owns the system_type migration and
// token lifecycle. Never fall back to a name match, ordinary token or creation.
func FindAgentCatalogToken(userID int) (*Token, error) {
	var token Token
	err := DB.Omit("key").Where("user_id = ? AND system_type = ?", userID, "agnet").First(&token).Error
	if err != nil {
		return nil, err
	}
	return &token, nil
}

type AgentModelRoute struct {
	ChannelType int
	Endpoints   []constant.EndpointType
}

// Price metadata combines all groups. Derive transport from the eligible
// channel instead, including its per-model advanced custom configuration.
func GetAgentModelRoutes(names, groups []string) (map[string]AgentModelRoute, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	owners, err := preferredModelOwners(names, groups)
	if err != nil {
		return nil, err
	}
	abilities := make([]AbilityWithChannel, 0, len(owners))
	for _, owner := range owners {
		abilities = append(abilities, owner)
	}
	configs := loadPricingAdvancedCustomConfigs(abilities)
	routes := make(map[string]AgentModelRoute, len(owners))
	for name, owner := range owners {
		routes[name] = AgentModelRoute{ChannelType: owner.ChannelType, Endpoints: getPricingEndpointTypesForAbility(owner, configs)}
	}
	return routes, nil
}
