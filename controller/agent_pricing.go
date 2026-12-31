package controller

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type agentPrice struct {
	ModelID        string   `json:"modelId"`
	ModelName      string   `json:"modelName"`
	Provider       string   `json:"provider,omitempty"`
	Description    string   `json:"description,omitempty"`
	CostMultiplier *float64 `json:"costMultiplier,omitempty"`
	MediaType      string   `json:"mediaType,omitempty"`
	BillingUnit    string   `json:"billingUnit,omitempty"`
	UnitPriceYuan  *float64 `json:"unitPriceYuan,omitempty"`
}

type agentPrices struct {
	Text  []agentPrice `json:"textModels"`
	Image []agentPrice `json:"imageModels"`
	Video []agentPrice `json:"videoModels"`
}

func AgentPricingCatalog(c *gin.Context) {
	// Always use anonymous visibility, even if the caller sends credentials.
	if !middleware.IsPricingPublic() {
		agentSuccess(c, agentPrices{Text: []agentPrice{}, Image: []agentPrice{}, Video: []agentPrice{}})
		return
	}
	usable := service.GetUserUsableGroups("")
	public := filterPricingByUsableGroups(model.GetPricing(), usable)
	groups := make([]string, 0, len(usable))
	for g := range usable {
		groups = append(groups, g)
	}
	dynamic, err := model.ChannelPricedModels(groups)
	if err != nil {
		agentFailure(c, 500, 50000, "读取模型价格失败")
		return
	}
	agentSuccess(c, buildAgentPrices(public, agentVendors(), dynamic))
}

func buildAgentPrices(public []model.Pricing, vendors map[int]string, dynamic map[string]bool) agentPrices {
	result := agentPrices{Text: []agentPrice{}, Image: []agentPrice{}, Video: []agentPrice{}}
	ratios := ratio_setting.GetModelRatioCopy()
	prices := slices.Clone(public)
	slices.SortFunc(prices, func(a, b model.Pricing) int { return strings.Compare(a.ModelName, b.ModelName) })
	for _, p := range prices {
		row := agentPrice{ModelID: p.ModelName, ModelName: p.ModelName, Provider: vendors[p.VendorID], Description: p.Description}
		kind := agentModelKind(p)
		switch kind {
		case "text":
			if p.QuotaType == 0 && p.BillingMode == "" && billing_setting.TimePricingFor(p.ModelName) == nil {
				if _, ok := ratios[ratio_setting.FormatMatchingModelName(p.ModelName)]; ok {
					row.CostMultiplier = &p.ModelRatio
				}
			}
			result.Text = append(result.Text, row)
		case "image", "video":
			row.MediaType = kind
			price := agentMediaPrice(p)
			row.BillingUnit = price.BillingUnit
			if !dynamic[p.ModelName] {
				row.UnitPriceYuan = price.UnitPriceYuan
			}
			if kind == "image" {
				result.Image = append(result.Image, row)
			} else {
				result.Video = append(result.Video, row)
			}
		}
	}
	return result
}

func agentMediaPrice(p model.Pricing) agentPrice {
	var row agentPrice
	if p.MediaPricing != nil {
		row.BillingUnit = p.MediaPricing.Mode
		return row
	}
	// Only advertise a single unit price when one rate describes the call.
	var usd *float64
	if v := p.VideoPricing; v != nil {
		if len(v.Resolutions) == 0 && v.OutputPricePerSecond != nil && v.InputVideoPricePerSecond != nil && *v.InputVideoPricePerSecond == 0 {
			usd = v.OutputPricePerSecond
			row.BillingUnit = "second"
		}
	} else if p.QuotaType == 1 && p.BillingMode == "" {
		usd = &p.ModelPrice
		row.BillingUnit = "call"
	}
	if usd == nil || billing_setting.TimePricingFor(p.ModelName) != nil {
		return row
	}
	if row.BillingUnit == "call" {
		if quote, err := ratio_setting.QuoteCNY(p.ModelName); err == nil && quote != nil {
			row.UnitPriceYuan = quote.PerRequest
			return row
		}
	}
	if rate := operation_setting.ModelExchangeRate(); rate > 0 {
		yuan := *usd * rate
		row.UnitPriceYuan = &yuan
	}
	return row
}
