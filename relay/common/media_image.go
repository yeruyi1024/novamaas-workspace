package common

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/shopspring/decimal"
)

func ImageDimensions(size string) (int, int, error) {
	w, h, ok := strings.Cut(strings.ReplaceAll(size, "*", "x"), "x")
	width, err := strconv.ParseUint(w, 10, 16)
	height, e := strconv.ParseUint(h, 10, 16)
	if !ok || err != nil || e != nil || width == 0 || height == 0 {
		return 0, 0, fmt.Errorf("invalid image dimensions %q", size)
	}
	return int(width), int(height), nil
}

func ImageReferences(raw []byte) ([]string, error) {
	var images []string
	if len(raw) == 0 {
		return nil, nil
	}
	switch common.GetJsonType(raw) {
	case "string":
		var image string
		if err := common.Unmarshal(raw, &image); err != nil {
			return nil, err
		}
		images = []string{image}
	case "array":
		if err := common.Unmarshal(raw, &images); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("expected image URL or array")
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("empty image array")
	}
	for _, image := range images {
		if strings.TrimSpace(image) == "" {
			return nil, fmt.Errorf("empty image reference")
		}
	}
	return images, nil
}

// For automatic sizes reserve the highest configured price among all possible
// output tiers. Missing any possible tier is a pre-dispatch error.
func ImageReservation(p b.MediaPricing, inputs, count int, layer bool, tiers ...string) (MediaUsage, error) {
	if inputs < 0 || inputs > dto.MaxImageN || count < 1 || count > dto.MaxImageN || len(tiers) == 0 {
		return MediaUsage{}, fmt.Errorf("invalid image reservation")
	}
	u := MediaUsage{Inputs: &inputs, Layer: layer}
	selected := tiers[0]
	highest := decimal.Zero
	if len(p.Rates) > 0 {
		for _, tier := range tiers {
			r, err := u.rate(p, tier)
			if err != nil {
				return MediaUsage{}, err
			}
			price, err := decimal.NewFromString(r.Price)
			if err != nil {
				return MediaUsage{}, err
			}
			if price.GreaterThan(highest) {
				highest = price
				selected = tier
			}
		}
	}
	u.Images = make([]string, count)
	for i := range u.Images {
		u.Images[i] = selected
	}
	return u, nil
}
