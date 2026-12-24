package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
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
