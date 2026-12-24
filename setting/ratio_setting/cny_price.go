package ratio_setting

import (
	"fmt"
	"math"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// ModelCNYPrice stores only the currency-bearing base. Completion, cache,
// image and audio entries remain dimensionless ratios shared with USD models.
const ModelCNYPriceOption = "ModelCNYPrice"

type CNYPrice struct {
	InputPerMillion *float64 `json:"input_per_million,omitempty"`
	PerRequest      *float64 `json:"per_request,omitempty"`
}

type CNYQuote struct {
	CNYPerUSD float64 `json:"cny_per_usd"`
	CNYPrice
}

var cnyPrices atomic.Pointer[map[string]CNYPrice]

func ParseCNYPrices(value string) (map[string]CNYPrice, error) {
	var prices map[string]CNYPrice
	if err := common.UnmarshalJsonStr(value, &prices); err != nil {
		return nil, err
	}
	if prices == nil {
		return nil, fmt.Errorf("expected a CNY price map")
	}
	for model, price := range prices {
		if strings.TrimSpace(model) == "" || (price.PerRequest == nil) == (price.InputPerMillion == nil) {
			return nil, fmt.Errorf("ModelCNYPrice[%s] requires exactly one of input_per_million or per_request", model)
		}
		amount := price.InputPerMillion
		if amount == nil {
			amount = price.PerRequest
		}
		if *amount < 0 || *amount > common.MaxQuota || math.IsNaN(*amount) {
			return nil, fmt.Errorf("invalid CNY price for %s", model)
		}
	}
	return prices, nil
}

func UpdateCNYPrices(value string) error {
	prices, err := ParseCNYPrices(value)
	if err != nil {
		return err
	}
	cnyPrices.Store(&prices)
	InvalidateExposedDataCache()
	return nil
}

func configuredCNYPrices() map[string]CNYPrice {
	if m := cnyPrices.Load(); m != nil {
		return *m
	}
	return nil
}

func QuoteCNY(model string) (*CNYQuote, error) {
	price, ok := configuredCNYPrices()[FormatMatchingModelName(model)]
	if !ok {
		return nil, nil
	}
	fx := operation_setting.ModelExchangeRate()
	if !operation_setting.ValidModelExchangeRate(fx) {
		return nil, fmt.Errorf("invalid CNY exchange rate for %s", model)
	}
	return &CNYQuote{CNYPrice: price, CNYPerUSD: fx}, nil
}

func (quote *CNYQuote) ModelRatio() float64 {
	// A ratio of 1 denotes USD 2 per million input tokens.
	return *quote.InputPerMillion / quote.CNYPerUSD / 2
}

func (quote *CNYQuote) ModelPrice() float64 {
	return *quote.PerRequest / quote.CNYPerUSD
}
