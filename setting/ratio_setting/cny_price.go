package ratio_setting

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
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

func (price CNYPrice) valid() bool {
	if (price.PerRequest == nil) == (price.InputPerMillion == nil) {
		return false
	}
	amount := price.InputPerMillion
	if amount == nil {
		amount = price.PerRequest
	}
	return *amount >= 0 && *amount <= common.MaxQuota
}

// Valid checks persisted task quotes without consulting today's price or FX.
func (quote *CNYQuote) Valid() bool {
	return quote != nil && quote.CNYPrice.valid() && operation_setting.ValidModelExchangeRate(quote.CNYPerUSD)
}

func ParseCNYPrices(value string) (map[string]CNYPrice, error) {
	var prices map[string]CNYPrice
	if err := common.UnmarshalJsonStr(value, &prices); err != nil {
		return nil, err
	}
	if prices == nil {
		return nil, fmt.Errorf("expected a CNY price map")
	}
	for model, price := range prices {
		if strings.TrimSpace(model) == "" || !price.valid() {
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

// One token ratio unit represents USD 2 per million input tokens.
func (quote *CNYQuote) amount(units decimal.Decimal) decimal.Decimal {
	if quote.PerRequest != nil {
		return units.Mul(decimal.NewFromFloat(*quote.PerRequest))
	}
	return units.Mul(decimal.NewFromFloat(*quote.InputPerMillion)).Mul(decimal.New(5, -1))
}

// Round only after applying the group ratio and wallet-denominated surcharges.
func (quote *CNYQuote) RoundedQuota(units, group, extras decimal.Decimal) decimal.Decimal {
	fx := decimal.NewFromFloat(quote.CNYPerUSD)
	return quote.amount(units).Mul(group).Add(extras.Mul(fx)).DivRound(fx, 0)
}

// WholeQuota truncates only after all factors, without rounding a repeating
// exchange-rate quotient up across the next wallet unit.
func (quote *CNYQuote) WholeQuota(units decimal.Decimal, group float64) decimal.Decimal {
	amount := quote.amount(units).Mul(decimal.NewFromFloat(group))
	whole, _ := amount.QuoRem(decimal.NewFromFloat(quote.CNYPerUSD), 0)
	return whole
}

// Task reservations use half the model ratio for token-priced tasks.
func (quote *CNYQuote) TaskUnits() decimal.Decimal {
	units := decimal.NewFromFloat(common.QuotaPerUnit)
	if quote.InputPerMillion != nil {
		return units.Mul(decimal.New(5, -1))
	}
	return units
}

func (quote *CNYQuote) ModelRatio() float64 {
	// A ratio of 1 denotes USD 2 per million input tokens.
	return *quote.InputPerMillion / quote.CNYPerUSD / 2
}

func (quote *CNYQuote) ModelPrice() float64 {
	return *quote.PerRequest / quote.CNYPerUSD
}
