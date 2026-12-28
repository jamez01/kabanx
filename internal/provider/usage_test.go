package provider

import "testing"

func TestExtractUsage(t *testing.T) {
	claudeOut := `{"result":"ok","total_cost_usd":0.042,"usage":{"input_tokens":1000,"output_tokens":250,"cache_read_input_tokens":500}}`
	u := ExtractUsage(IDClaude, claudeOut)
	if u.TotalTokens != 1750 {
		t.Fatalf("expected 1750 tokens, got %d", u.TotalTokens)
	}
	if u.CostUSD != 0.042 {
		t.Fatalf("expected cost 0.042, got %v", u.CostUSD)
	}

	ndjson := "{\"type\":\"step\"}\n{\"cost_usd\":0.015,\"usage\":{\"total_tokens\":900}}\n"
	u2 := ExtractUsage(IDOpenCode, ndjson)
	if u2.TotalTokens != 900 || u2.CostUSD != 0.015 {
		t.Fatalf("unexpected ndjson usage: %+v", u2)
	}
}
