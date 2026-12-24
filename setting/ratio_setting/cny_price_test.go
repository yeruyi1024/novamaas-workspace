package ratio_setting

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCNYPriceRejectsAmbiguousOrInvalidAmounts(t *testing.T) {
	for _, raw := range []string{
		`null`, `{"x":{}}`, `{"x":{"per_request":-1}}`, `{"x":{"per_request":1e50}}`,
		`{"x":{"input_per_million":1,"per_request":1}}`, `{"":{"per_request":1}}`,
	} {
		_, err := ParseCNYPrices(raw)
		require.Error(t, err, raw)
	}
}
