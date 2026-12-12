package gatewayusage

import (
	"fmt"

	"sigs.k8s.io/yaml"
)

// Price is what LiteLLM charges for one model name, in USD per token, as its
// config states it (model_info).
type Price struct {
	Input       float64 `json:"input"`
	CachedInput float64 `json:"cachedInput"` // equals Input when the config gives no cache price
	Output      float64 `json:"output"`
}

// ParsePrices reads the per-token prices out of a LiteLLM proxy config.yaml,
// keyed by model_name. Models without an input price are left out. Nothing
// else of the config is read.
func ParsePrices(config []byte) (map[string]Price, error) {
	var raw struct {
		ModelList []struct {
			ModelName string `json:"model_name"`
			ModelInfo struct {
				Input     *float64 `json:"input_cost_per_token"`
				CacheRead *float64 `json:"cache_read_input_token_cost"`
				Output    *float64 `json:"output_cost_per_token"`
			} `json:"model_info"`
		} `json:"model_list"`
	}
	if err := yaml.Unmarshal(config, &raw); err != nil {
		return nil, fmt.Errorf("gatewayusage: parsing the LiteLLM config: %w", err)
	}
	out := map[string]Price{}
	for _, m := range raw.ModelList {
		if m.ModelName == "" || m.ModelInfo.Input == nil {
			continue
		}
		if _, dup := out[m.ModelName]; dup {
			continue // several deployments of one name: the first one's price
		}
		p := Price{Input: *m.ModelInfo.Input, CachedInput: *m.ModelInfo.Input}
		if m.ModelInfo.CacheRead != nil {
			p.CachedInput = *m.ModelInfo.CacheRead
		}
		if m.ModelInfo.Output != nil {
			p.Output = *m.ModelInfo.Output
		}
		out[m.ModelName] = p
	}
	return out, nil
}

// ApplyPrices fills SpendNoCache on each delta: its spend plus what its cached
// input tokens would have cost at the full input price. A model without a
// known price, or without a cheaper cache price, gets its spend unchanged.
func ApplyPrices(deltas []Delta, prices map[string]Price) {
	for i := range deltas {
		d := &deltas[i]
		d.SpendNoCache = d.Spend
		if p, ok := prices[d.Model]; ok && p.Input > p.CachedInput {
			d.SpendNoCache += d.Cached * (p.Input - p.CachedInput)
		}
	}
}
