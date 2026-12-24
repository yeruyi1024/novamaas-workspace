package operation_setting

import (
	"math"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

// Model pricing is also read while the pricing cache lock is held. Keep FX
// reads independent of the options lock, which invalidates that cache.
var exchangeRateMu sync.RWMutex

func ValidModelExchangeRate(rate float64) bool {
	return rate > 0 && !math.IsInf(rate, 0) && !math.IsInf(common.MaxQuota/rate, 0)
}

func ModelExchangeRate() float64 {
	exchangeRateMu.RLock()
	defer exchangeRateMu.RUnlock()
	return USDExchangeRate
}

func SetModelExchangeRate(rate float64) {
	exchangeRateMu.Lock()
	defer exchangeRateMu.Unlock()
	USDExchangeRate = rate
}
