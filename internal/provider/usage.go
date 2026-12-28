package provider

import (
	"encoding/json"
	"strings"
)

// UsageMetrics captures token consumption and USD cost parsed from CLI output.
type UsageMetrics struct {
	TotalTokens int
	CostUSD     float64
}

// ExtractUsage parses token and cost fields from single-JSON or NDJSON provider output.
func ExtractUsage(providerID, stdout string) UsageMetrics {
	var out UsageMetrics
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return out
	}

	type rawUsage struct {
		TotalTokens  int `json:"total_tokens"`
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
		CacheRead    int `json:"cache_read_input_tokens"`
		CacheCreate  int `json:"cache_creation_input_tokens"`
	}
	type rawEnv struct {
		TotalCostUSD float64  `json:"total_cost_usd"`
		CostUSD      float64  `json:"cost_usd"`
		Usage        rawUsage `json:"usage"`
	}

	apply := func(e rawEnv) {
		if e.TotalCostUSD > 0 {
			out.CostUSD = e.TotalCostUSD
		} else if e.CostUSD > 0 {
			out.CostUSD = e.CostUSD
		}
		tok := e.Usage.TotalTokens
		if tok == 0 {
			tok = e.Usage.InputTokens + e.Usage.OutputTokens + e.Usage.CacheRead + e.Usage.CacheCreate
		}
		if tok > out.TotalTokens {
			out.TotalTokens = tok
		}
	}

	var single rawEnv
	if err := json.Unmarshal([]byte(trimmed), &single); err == nil {
		apply(single)
		if out.TotalTokens > 0 || out.CostUSD > 0 {
			return out
		}
	}

	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var evt rawEnv
		if err := json.Unmarshal([]byte(line), &evt); err == nil {
			apply(evt)
		}
	}
	return out
}
