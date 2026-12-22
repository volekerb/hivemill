package tokens

import "testing"

// TestPrices56: the 5.6 rows carry the figures of the pricing page read 2026-12-22, and Opus 5.6 bills fast mode at 2x.
func TestPrices56(t *testing.T) {
	want := map[string]PriceRow{
		"claude-opus-5-6":   {Input: 4, CacheWrite5m: 5, CacheWrite1h: 8, CacheRead: 0.20, Output: 20},
		"claude-sonnet-5-6": {Input: 2, CacheWrite5m: 2.50, CacheWrite1h: 4, CacheRead: 0.10, Output: 10},
	}
	for model, w := range want {
		if got, ok := Prices[model]; !ok || got != w {
			t.Errorf("Prices[%s] = %+v, %v; want %+v", model, got, ok, w)
		}
		if c, ok := Cost(model, Usage{Input: 1_000_000}, ""); !ok || c != w.Input {
			t.Errorf("Cost(%s, 1M input) = %v, %v; want %v", model, c, ok, w.Input)
		}
	}
	if m := FastMultiplier["claude-opus-5-6"]; m != 2.0 {
		t.Errorf("FastMultiplier[claude-opus-5-6] = %v, want 2", m)
	}
	if c, _ := Cost("claude-opus-5-6", Usage{Input: 1_000_000, Output: 1_000_000}, "fast"); c != 48 {
		t.Errorf("fast Opus 5.6 cost = %v, want 48", c)
	}
	if _, has := FastMultiplier["claude-sonnet-5-6"]; has {
		t.Error("Sonnet 5.6 has no fast mode")
	}
	for _, old := range []string{"claude-opus-5-5", "claude-sonnet-5-5"} {
		if _, ok := Prices[old]; !ok {
			t.Errorf("the %s row is gone", old)
		}
	}
	if PricesAsOf != "2026-12-22" {
		t.Errorf("PricesAsOf = %s", PricesAsOf)
	}
}
