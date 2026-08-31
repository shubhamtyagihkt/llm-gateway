package accounting

import (
	"testing"

	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
)

func TestCost(t *testing.T) {
	price := config.ModelPrice{Input: 2.50, Output: 10.00}
	usage := providers.Usage{InputTokens: 1_000_000, OutputTokens: 500_000}

	got := Cost(price, usage)
	want := 2.50 + 5.00 // 1M input tokens at $2.50/M, 0.5M output tokens at $10/M

	if got != want {
		t.Errorf("Cost() = %v, want %v", got, want)
	}
}

func TestCost_Zero(t *testing.T) {
	price := config.ModelPrice{Input: 0, Output: 0}
	usage := providers.Usage{InputTokens: 1000, OutputTokens: 1000}

	if got := Cost(price, usage); got != 0 {
		t.Errorf("Cost() = %v, want 0", got)
	}
}
